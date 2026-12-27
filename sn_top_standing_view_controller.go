//go:build !ios_extension && !sidecar_page

// Shares the authenticated Protocol leaderboard standing across a device's
// screens. A single worker owns the read cadence and listener delivery.
package sdk

import (
	"context"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// The visible part of one account's answer. Position 0 means unranked.
type SnTopStanding struct {
	Position int64          `json:"position"`
	Margin   float64        `json:"margin"`
	Label    string         `json:"label"`
	Trend    int64          `json:"trend"`
	Snapshot *SnTopSnapshot `json:"snapshot"`
}

// Fires when the displayed standing changes or is cleared. Read it back from
// the controller. A listener may read the controller or close its subscription.
type SnTopStandingListener interface {
	StandingChanged()
}

// The read cadence, deadline, and request slots. A second slot lets a
// replacement account read while the canceled transport is draining.
type snTopStandingSettings struct {
	snapshotTempo      time.Duration
	readTimeout        time.Duration
	maxConcurrentReads int
}

// The board publishes every 360 blocks, nominally 72 minutes (LEADERTOP §8).
func defaultSnTopStandingSettings() snTopStandingSettings {
	return snTopStandingSettings{
		snapshotTempo:      72 * time.Minute,
		readTimeout:        30 * time.Second,
		maxConcurrentReads: 2,
	}
}

// Identifies the API's current account across routine client token refreshes.
// An explicit API login advances the network credential generation even if it
// installs the same token. Device replacement also changes the auth owner.
type snTopStandingAccount struct {
	networkId       connect.Id
	loginGeneration uint64
	deviceOwner     *deviceAuthPublicationGate
}

// Holds the newest standing for the active account until it changes or the
// controller closes. Attaching listeners starts polling. Refresh obeys the
// same rate limit, and a failed read keeps the last successful standing.
// Methods are safe for concurrent use.
type SnTopStandingViewController struct {
	ctx      context.Context
	cancel   context.CancelFunc
	api      *Api
	settings snTopStandingSettings
	wake     chan struct{}

	stateLock      sync.Mutex
	account        snTopStandingAccount
	standing       *SnTopStanding
	notifyPending  bool
	listeners      *connect.CallbackList[*snTopStandingRegistration]
	paused         bool
	refreshPending bool
	nextReadAt     time.Time
	activeRead     *snTopStandingRead
	// Counts transport work until it returns, including canceled older reads.
	readCount int
}

// Returns the device-owned controller. Its screens share this instance and
// independently close their listener subscriptions when they leave.
func (self *viewControllerManager) OpenSnTopStandingViewController() *SnTopStandingViewController {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil {
		return nil
	}
	for opened := range self.openedViewControllers {
		if controller, ok := opened.(*SnTopStandingViewController); ok {
			if controller.ctx.Err() == nil {
				return controller
			}
			delete(self.openedViewControllers, opened)
		}
	}
	controller := newSnTopStandingViewController(self.ctx, self.device, defaultSnTopStandingSettings())
	self.openedViewControllers[controller] = true
	return controller
}

// Observes credential changes through the API and the owning device. The
// callback re-reads the current credential because notifications can race.
type snTopStandingAuthObserver struct {
	changed func()
}

// An explicit API login publishes a sessions-change hint.
func (self snTopStandingAuthObserver) NetworkSessionsChanged(*NetworkSessionsRevision) {
	self.changed()
}

// The device also publishes explicit client credential replacements here.
func (self snTopStandingAuthObserver) JwtRefreshed(string) {
	self.changed()
}

// The device dropped its credential after the server refused it.
func (self snTopStandingAuthObserver) AuthLogout() {
	self.changed()
}

// Starts the worker and ties its subscriptions to the device and API lifetime.
func newSnTopStandingViewController(ctx context.Context, device Device, settings snTopStandingSettings) *SnTopStandingViewController {
	ctx, cancel := context.WithCancel(ctx)
	controller := &SnTopStandingViewController{
		ctx:       ctx,
		cancel:    cancel,
		api:       device.GetApi(),
		settings:  settings,
		wake:      make(chan struct{}, 1),
		listeners: connect.NewCallbackList[*snTopStandingRegistration](),
	}
	stopApi := context.AfterFunc(controller.api.ctx, cancel)
	observer := snTopStandingAuthObserver{changed: controller.authChanged}
	authSubscriptions := []Sub{
		controller.api.AddNetworkSessionsChangeListener(observer),
		device.AddJwtRefreshListener(observer),
		device.AddAuthLogoutListener(observer),
	}
	go func() {
		defer stopApi()
		defer cancel()
		controller.run()
		for _, subscription := range authSubscriptions {
			subscription.Close()
		}
		controller.stateLock.Lock()
		controller.standing = nil
		listeners := controller.listeners.Get()
		controller.listeners = nil
		controller.stateLock.Unlock()
		for _, listener := range listeners {
			listener.retire()
		}
	}()
	return controller
}

// A copy of the current account's standing, or nil before the first successful
// read or after the account changes. The snapshot belongs to the caller too.
func (self *SnTopStandingViewController) GetStanding() *SnTopStanding {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil {
		return nil
	}
	self.updateAccountWithLock()
	if self.standing == nil {
		return nil
	}
	standing := *self.standing
	if standing.Snapshot != nil {
		snapshot := *standing.Snapshot
		snapshot.ComputedAt = cloneSnTopStandingTime(snapshot.ComputedAt)
		snapshot.ValidatorSummaryAt = cloneSnTopStandingTime(snapshot.ValidatorSummaryAt)
		snapshot.IncentiveAt = cloneSnTopStandingTime(snapshot.IncentiveAt)
		standing.Snapshot = &snapshot
	}
	return &standing
}

// Returns an independently owned timestamp for a returned snapshot.
func cloneSnTopStandingTime(timestamp *Time) *Time {
	if timestamp == nil {
		return nil
	}
	copy := *timestamp
	return &copy
}

// Requests an eligible read, coalesced with polling and other refresh calls.
// With no listeners, this is a one-shot request for the current account.
func (self *SnTopStandingViewController) Refresh() {
	self.stateLock.Lock()
	self.updateAccountWithLock()
	if self.ctx.Err() == nil && !self.paused && self.account.networkId != (connect.Id{}) &&
		self.activeRead == nil && !time.Now().Before(self.nextReadAt) {
		self.refreshPending = true
	}
	self.stateLock.Unlock()
	self.signal()
}

// One listener registration, which a pending dispatch can still hold after removal.
type snTopStandingRegistration struct {
	listener SnTopStandingListener
	retired  atomic.Bool
}

// Stops admission and tells the native callback adapter when it can begin releasing
// its resources. The adapter waits for its own admitted callbacks without joining here.
func (self *snTopStandingRegistration) retire() {
	if self.retired.Swap(true) {
		return
	}
	if owner, ok := self.listener.(interface{ StandingListenerDetached() }); ok {
		connect.HandleError(owner.StandingListenerDetached)
	}
}

// Attaches a reader and enables polling while at least one reader is present.
func (self *SnTopStandingViewController) AddStandingListener(listener SnTopStandingListener) Sub {
	registration := &snTopStandingRegistration{listener: listener}
	self.stateLock.Lock()
	if listener == nil || self.ctx.Err() != nil {
		self.stateLock.Unlock()
		registration.retire()
		return newSub(func() {})
	}
	listenerId := self.listeners.Add(registration)
	self.stateLock.Unlock()
	self.signal()
	return newSub(func() {
		registration.retire()
		self.stateLock.Lock()
		if self.listeners != nil {
			self.listeners.Remove(listenerId)
		}
		self.stateLock.Unlock()
		self.signal()
	})
}

// Resumes polling after Stop, subject to the existing request cadence.
func (self *SnTopStandingViewController) Start() {
	self.stateLock.Lock()
	self.paused = false
	self.stateLock.Unlock()
	self.signal()
}

// Pauses reads and cancels the request in flight. The last answer remains
// available for the current account.
func (self *SnTopStandingViewController) Stop() {
	self.stateLock.Lock()
	self.paused = true
	self.refreshPending = false
	self.cancelReadWithLock()
	self.stateLock.Unlock()
	self.signal()
}

// Retires the shared controller and cancels its work.
func (self *SnTopStandingViewController) Close() {
	self.cancel()
}

// Schedules a state check without blocking an API or app callback.
func (self *SnTopStandingViewController) signal() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Drops the old account immediately, even while a request is in flight.
func (self *SnTopStandingViewController) authChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.updateAccountWithLock()
}

// Reads credential and ownership atomically. Clear the display and cancel the
// previous account's read at this boundary. The token itself is never cached.
func (self *SnTopStandingViewController) updateAccountWithLock() (string, uint64) {
	self.api.mutex.Lock()
	byJwt, credentialGeneration := self.api.byJwt, self.api.deviceAuthGeneration
	account := snTopStandingAccount{
		loginGeneration: self.api.networkByJwtGeneration,
		deviceOwner:     self.api.deviceAuthOwner,
	}
	self.api.mutex.Unlock()
	if networkId, ok := credentialNetworkId(byJwt); ok {
		account.networkId = networkId
	} else {
		account = snTopStandingAccount{}
	}
	if account != self.account {
		self.account = account
		self.notifyPending = self.notifyPending || self.standing != nil
		self.standing = nil
		self.refreshPending = false
		self.nextReadAt = time.Time{}
		self.cancelReadWithLock()
		self.signal()
	}
	return byJwt, credentialGeneration
}

// Revokes an active read's right to publish. Its slot remains occupied until
// the transport returns.
func (self *SnTopStandingViewController) cancelReadWithLock() {
	if self.activeRead != nil {
		self.activeRead.cancel()
		self.activeRead = nil
	}
}

// Captures the credential used by one HTTP request. The controller cancels
// this context when its account changes, even if it later changes back.
type snTopStandingRead struct {
	ctx                  context.Context
	cancel               context.CancelFunc
	byJwt                string
	credentialGeneration uint64
	networkGeneration    uint64
}

// Delivers changes independently of transport work. Nil timer channels leave
// the worker dormant when there is neither a listener nor a refresh.
func (self *SnTopStandingViewController) run() {
	for self.ctx.Err() == nil {
		listeners, read, delay := self.step()
		if len(listeners) != 0 {
			for _, listener := range listeners {
				if self.ctx.Err() != nil {
					return
				}
				if !listener.retired.Load() {
					func() {
						defer func() { _ = recover() }()
						listener.listener.StandingChanged()
					}()
				}
			}
			continue
		}
		if read != nil {
			go self.readStanding(read)
			continue
		}
		var due <-chan time.Time
		var timer *time.Timer
		if delay > 0 {
			timer = time.NewTimer(delay)
			due = timer.C
		}
		select {
		case <-self.ctx.Done():
		case <-self.wake:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// Claims a shared read slot or returns its next eligible time. A pending
// visible change is delivered before beginning another request.
func (self *SnTopStandingViewController) step() ([]*snTopStandingRegistration, *snTopStandingRead, time.Duration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	byJwt, credentialGeneration := self.updateAccountWithLock()
	listeners := self.listeners.Get()
	if self.notifyPending {
		self.notifyPending = false
		if len(listeners) != 0 {
			return listeners, nil, 0
		}
	}
	if self.paused || self.account.networkId == (connect.Id{}) || (len(listeners) == 0 && !self.refreshPending) ||
		self.activeRead != nil || self.settings.maxConcurrentReads <= self.readCount {
		return nil, nil, 0
	}
	if delay := time.Until(self.nextReadAt); delay > 0 {
		return nil, nil, delay
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.readTimeout)
	read := &snTopStandingRead{
		ctx:                  ctx,
		cancel:               cancel,
		byJwt:                byJwt,
		credentialGeneration: credentialGeneration,
		networkGeneration:    self.account.loginGeneration,
	}
	self.activeRead = read
	self.readCount++
	return nil, read, 0
}

// Charges the interval at dispatch. If a token rotated after the slot was
// claimed, the worker can try the new token immediately.
func (self *SnTopStandingViewController) dispatchRead(read *snTopStandingRead) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	_, generation := self.updateAccountWithLock()
	if self.activeRead != read || read.ctx.Err() != nil || generation != read.credentialGeneration ||
		(!self.refreshPending && len(self.listeners.Get()) == 0) {
		return false
	}
	self.refreshPending = false
	self.nextReadAt = time.Now().Add(self.settings.snapshotTempo)
	return true
}

// Reads the same endpoint and uses the same authenticated transport as
// Api.SnTopMe, with this request's own deadline and captured credential.
func (self *SnTopStandingViewController) readStanding(read *snTopStandingRead) {
	defer read.cancel()
	defer self.signal()
	var result *SnTopMeResult
	runApiRequest(connect.NewApiCallback(func(value *SnTopMeResult, err error) {
		if err == nil {
			result = value
		}
	}), func(callback connect.ApiCallback[*SnTopMeResult]) {
		httpGet := self.api.getHttpGetRaw(read.networkGeneration)
		if self.dispatchRead(read) {
			connect.HttpGetWithRawFunction(read.ctx, httpGet, self.api.apiUrl+"/sn/top/me", read.byJwt, &SnTopMeResult{}, callback)
		}
	})

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount--
	self.updateAccountWithLock()
	if self.activeRead != read {
		return
	}
	self.activeRead = nil
	if read.ctx.Err() != nil || result == nil || result.Error != nil || result.Me == nil || result.Me.Row == nil {
		return
	}
	row := result.Me.Row
	if row.Position < 0 {
		return
	}
	standing := &SnTopStanding{
		Position: int64(row.Position),
		Margin:   row.Margin,
		Label:    row.Label,
		Trend:    int64(row.Trend),
		Snapshot: result.Snapshot,
	}
	if previous := self.standing; previous != nil && previous.Snapshot != nil &&
		(standing.Snapshot == nil || standing.Snapshot.TempoIndex < previous.Snapshot.TempoIndex) {
		return
	}
	if !reflect.DeepEqual(self.standing, standing) {
		self.standing = standing
		self.notifyPending = true
	}
}
