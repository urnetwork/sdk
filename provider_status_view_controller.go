//go:build !ios_extension && !sidecar_page

// The provider status screen's controller: it polls GET
// /network/provider-status while started and publishes this device's status
// and the network's other provider clients to the app (api.go
// GetProviderStatus).
package sdk

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// How often a started controller reads the provider status. The server's
// histogram buckets are a minute wide and its ranking is cached for about
// five minutes, so a faster poll shows nothing new.
const defaultProviderStatusPollInterval = 60 * time.Second

// The wait after a failed poll with no snapshot to show, times the failures so
// far. The server's handler cache answers a poll it cannot serve yet with a 503
// asking for a retry after 5 s, so the first retry is no sooner than that.
const defaultProviderStatusFailedPollRetryInterval = 5 * time.Second

// How many such retries a Start allows, so a failing server sees at most this
// many extra requests per open screen. The next try is then at the poll interval.
const defaultProviderStatusFailedPollRetryCount = 3

// Fires whenever the published status changes: a poll succeeded or failed,
// or the controller stopped. The app re-reads the getters.
type ProviderStatusListener interface {
	ProviderStatusChanged()
}

// What the demand area under the provider plots shows (ProviderDemandView).
const (
	// before the first poll that succeeded, while none has failed: the
	// loading line in place of the bars
	ProviderDemandAreaLoading = "loading"
	// provider_status_unavailable in place of the bars: no poll has succeeded
	// and the last one failed (a server before the route, say), the poll has
	// no status for this device, or its status has no histogram
	ProviderDemandAreaUnavailable = "unavailable"
	// every minute is 0: the baseline and the axis, with
	// provider_status_histogram_empty
	ProviderDemandAreaEmpty = "empty"
	// the 60 bars and their total
	ProviderDemandAreaBars = "bars"
)

// What the provider statistics show under the provider plots, one rule for
// every app. The area shows whenever the provider plots do, under their
// "provider enabled" gate (owner, 2026-10-04), so the layout does not jump:
// it says loading or unavailable until there are bars to draw, and a poll
// with no status for this device is unavailable, never hidden.
type ProviderDemandView struct {
	// one of the ProviderDemandArea values
	Area string
	// the "Why?" disclosure with the ranking numbers follows the area, and
	// the line under the provide mode row may use the server's reason: there
	// is a status for this device
	ShowsWhy bool
	// the unavailable area offers a retry (Refresh), since asking again can
	// change the answer. Not for a device that is not one of the network's
	// provider clients, which stays so for minutes whatever the app asks.
	OffersRetry bool
}

// The demand view of a controller's readings, or of an app's own read of GET
// /network/provider-status applied as the controller applies a poll: whether a
// poll has succeeded, whether the last one failed, and this device's status
// from the newest that succeeded (nil for none).
func ProviderDemandViewFor(loaded bool, fetchFailed bool, status *ProviderStatus) *ProviderDemandView {
	switch {
	case !loaded && !fetchFailed:
		return &ProviderDemandView{Area: ProviderDemandAreaLoading}
	case !loaded:
		return &ProviderDemandView{Area: ProviderDemandAreaUnavailable, OffersRetry: true}
	case status == nil:
		return &ProviderDemandView{Area: ProviderDemandAreaUnavailable}
	case status.Appearances == nil:
		return &ProviderDemandView{Area: ProviderDemandAreaUnavailable, ShowsWhy: true, OffersRetry: true}
	}
	if status.Appearances.AppearancesPerMinute != nil {
		for _, count := range status.Appearances.AppearancesPerMinute.getAll() {
			if 0 < count {
				return &ProviderDemandView{Area: ProviderDemandAreaBars, ShowsWhy: true}
			}
		}
	}
	return &ProviderDemandView{Area: ProviderDemandAreaEmpty, ShowsWhy: true}
}

// Reads GET /network/provider-status about once a minute while started and
// publishes this device's provider status: how often the server's provider
// search offered the device per minute over the last hour (60 buckets, oldest
// first), the numbers it was ranked by with what each means, the gates it
// passes, and the first reason holding it back (ProviderStatusReason*). The
// network's other provider clients are in GetProviderStatuses.
//
// Stop pauses polling and keeps the last snapshot, so a screen that comes
// back shows it at once while the next poll runs; Close ends the controller.
// A failed poll keeps the last snapshot, records the error
// (GetLastFetchError) and retries at the next interval, or sooner a bounded
// number of times while there is no snapshot, because the screen then has nothing
// to show until a poll succeeds.
type ProviderStatusViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	// this device's client, whose status the getters publish
	clientId *Id

	wake chan struct{}

	stateLock sync.Mutex

	pollInterval time.Duration
	// see defaultProviderStatusFailedPollRetryInterval and ...RetryCount
	failedPollRetryInterval time.Duration
	failedPollRetryCount    int
	// the retries this Start has made
	failedPollRetries int
	started           bool
	// invalidates in-flight fetches across Stop/Start
	generation    int
	fetchInFlight bool
	// next scheduled poll; the zero time means "due now"
	nextPollAt time.Time
	forcePoll  bool

	loaded    bool
	statuses  *ProviderStatusList
	status    *ProviderStatus
	truncated bool
	// the network's data in the newest settled SN25 epoch, nil for none
	networkProvided *ProviderStatusNetworkProvided
	// the last failed poll's error, "" once a poll succeeds
	lastFetchError string

	listeners *connect.CallbackList[ProviderStatusListener]

	// test seams (unexported; not bound)
	nowFunc   func() time.Time
	fetchFunc func(callback GetProviderStatusCallback)
	// the wait for the next poll, time.After outside tests
	afterFunc func(delay time.Duration) <-chan time.Time
}

// The controller with its polling loop running.
func newProviderStatusViewController(ctx context.Context, device Device) *ProviderStatusViewController {
	vc := newProviderStatusViewControllerWithoutRun(ctx, device.GetApi(), device.GetClientId())
	go connect.HandleError(vc.run)
	return vc
}

// The controller without its polling loop; a test drives step() itself.
func newProviderStatusViewControllerWithoutRun(ctx context.Context, api *Api, clientId *Id) *ProviderStatusViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &ProviderStatusViewController{
		ctx:                     cancelCtx,
		cancel:                  cancel,
		clientId:                clientId,
		wake:                    make(chan struct{}, 1),
		pollInterval:            defaultProviderStatusPollInterval,
		failedPollRetryInterval: defaultProviderStatusFailedPollRetryInterval,
		failedPollRetryCount:    defaultProviderStatusFailedPollRetryCount,
		statuses:                NewProviderStatusList(),
		listeners:               connect.NewCallbackList[ProviderStatusListener](),
		nowFunc:                 time.Now,
		afterFunc:               time.After,
	}
	vc.fetchFunc = func(callback GetProviderStatusCallback) {
		api.GetProviderStatus(callback)
	}
	return vc
}

// Polls at once and then about once a minute.
func (self *ProviderStatusViewController) Start() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.started {
			return
		}
		self.started = true
		self.forcePoll = true
		self.nextPollAt = time.Time{}
		self.failedPollRetries = 0
	}()
	self.scheduleWake()
}

// Pauses polling and drops the poll in flight; the last snapshot stays
// published.
func (self *ProviderStatusViewController) Stop() {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.started {
			return
		}
		self.started = false
		self.generation += 1
		changed = self.fetchInFlight
		self.fetchInFlight = false
	}()
	if changed {
		self.statusChanged()
	}
	self.scheduleWake()
}

// Ends the controller and its polling loop.
func (self *ProviderStatusViewController) Close() {
	self.cancel()
}

// Polls now, if started.
func (self *ProviderStatusViewController) Refresh() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.forcePoll = true
	}()
	self.scheduleWake()
}

// Steps on every wake and when the next poll is due, until Close. Each step
// replaces the wait: none while stopped or while a poll is in flight, whose
// completion wakes the loop.
func (self *ProviderStatusViewController) run() {
	// nil while no poll is scheduled
	var pollDue <-chan time.Time
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-pollDue:
		}
		if delay, arm := self.step(); arm {
			pollDue = self.afterFunc(max(delay, 0))
		} else {
			pollDue = nil
		}
	}
}

// Launches a due poll and returns when the next one is due; arm is false
// while stopped or while a poll is in flight (its completion wakes the loop).
func (self *ProviderStatusViewController) step() (delay time.Duration, arm bool) {
	var launchFetch bool
	var generation int
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.started {
			return
		}
		now := self.nowFunc()
		if (self.forcePoll || !now.Before(self.nextPollAt)) && !self.fetchInFlight {
			self.fetchInFlight = true
			self.forcePoll = false
			self.nextPollAt = now.Add(self.pollInterval)
			generation = self.generation
			launchFetch = true
		}
		if !self.fetchInFlight {
			delay = self.nextPollAt.Sub(now)
			arm = true
		}
	}()

	if launchFetch {
		self.fetchFunc(connect.NewApiCallback[*GetProviderStatusResult](
			func(result *GetProviderStatusResult, err error) {
				self.fetchDone(generation, result, err)
			},
		))
	}
	return
}

// Publishes a poll's answer unless Stop dropped the poll, and wakes the loop
// to schedule the next one.
func (self *ProviderStatusViewController) fetchDone(generation int, result *GetProviderStatusResult, err error) {
	applied := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if generation != self.generation {
			// stopped (and maybe restarted) while this poll was in flight
			return
		}
		self.fetchInFlight = false
		applied = true
		switch {
		case err != nil:
			self.lastFetchError = err.Error()
			self.scheduleFailedPollRetryWithLock()
		case result == nil:
			self.lastFetchError = "no provider status"
			self.scheduleFailedPollRetryWithLock()
		default:
			self.lastFetchError = ""
			self.loaded = true
			self.truncated = result.Truncated
			self.networkProvided = nil
			if result.Provided != nil {
				networkProvided := *result.Provided
				self.networkProvided = &networkProvided
			}
			self.statuses = NewProviderStatusList()
			self.status = nil
			if result.Providers != nil {
				for _, status := range result.Providers.getAll() {
					if status == nil {
						continue
					}
					self.statuses.Add(status)
					if self.status == nil && self.clientId != nil && status.ClientId != nil && status.ClientId.Cmp(self.clientId) == 0 {
						self.status = status
					}
				}
			}
		}
	}()
	if applied {
		self.statusChanged()
		self.scheduleWake()
	}
}

// Brings the next poll forward after a failed one while there is no snapshot to
// show and the budget lasts.
func (self *ProviderStatusViewController) scheduleFailedPollRetryWithLock() {
	if self.loaded || self.failedPollRetryCount <= self.failedPollRetries {
		return
	}
	self.failedPollRetries += 1
	retryAt := self.nowFunc().Add(time.Duration(self.failedPollRetries) * self.failedPollRetryInterval)
	if retryAt.Before(self.nextPollAt) {
		self.nextPollAt = retryAt
	}
}

// Wakes the loop without blocking; a wake already pending covers this one.
func (self *ProviderStatusViewController) scheduleWake() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// True once a poll has succeeded.
func (self *ProviderStatusViewController) GetIsLoaded() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.loaded
}

// True while a poll is in flight.
func (self *ProviderStatusViewController) GetIsLoading() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.fetchInFlight
}

// The last failed poll's error, "" once a poll succeeds.
func (self *ProviderStatusViewController) GetLastFetchError() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.lastFetchError
}

// What the demand area shows, from this controller's state
// (ProviderDemandViewFor). Never nil.
func (self *ProviderStatusViewController) GetDemandView() *ProviderDemandView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return ProviderDemandViewFor(self.loaded, self.lastFetchError != "", self.status)
}

// This device's status, nil when the device is not one of the network's
// provider clients (or nothing has loaded yet).
func (self *ProviderStatusViewController) GetProviderStatus() *ProviderStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.status
}

// Every provider client the last poll covered, this device first.
func (self *ProviderStatusViewController) GetProviderStatuses() *ProviderStatusList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.statuses
}

// The network's data in the newest settled SN25 epoch, over all its devices,
// nil while the server has read no settled epoch. Each device's own share is
// its status's Provided.
func (self *ProviderStatusViewController) GetNetworkProvided() *ProviderStatusNetworkProvided {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.networkProvided == nil {
		return nil
	}
	networkProvided := *self.networkProvided
	return &networkProvided
}

// The unpaid data provided: the network's data in the newest settled SN25
// epoch that SN25 did not pay, because the device had no payout wallet. Data,
// not money owed. 0 without a settled epoch (GetProvidedEpoch 0).
func (self *ProviderStatusViewController) GetUnpaidByteCount() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.networkProvided == nil {
		return 0
	}
	return self.networkProvided.UnpaidByteCount
}

// The epoch GetNetworkProvided and GetUnpaidByteCount are for, 0 for none.
func (self *ProviderStatusViewController) GetProvidedEpoch() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.networkProvided == nil {
		return 0
	}
	return self.networkProvided.Epoch
}

// True when the network has more provider clients than one answer covers.
func (self *ProviderStatusViewController) GetTruncated() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.truncated
}

// This device's reason code (ProviderStatusReason*), "" without a status.
func (self *ProviderStatusViewController) GetReason() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.status == nil {
		return ""
	}
	return self.status.Reason
}

// The server's English text for GetReason.
func (self *ProviderStatusViewController) GetReasonText() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.status == nil {
		return ""
	}
	return self.status.ReasonText
}

// This device's gates, nil without a status.
func (self *ProviderStatusViewController) GetAdmission() *ProviderAdmission {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.status == nil {
		return nil
	}
	return self.status.Admission
}

// This device's ranking numbers in display order, empty without a status.
func (self *ProviderStatusViewController) GetRankingNumbers() *ProviderRankingNumberList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.status == nil || self.status.Ranking == nil {
		return NewProviderRankingNumberList()
	}
	return self.status.Ranking
}

// This device's histogram, nil when there is none (no status, or the server
// could not read it).
func (self *ProviderStatusViewController) GetAppearances() *ProviderAppearanceHistogram {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.status == nil {
		return nil
	}
	return self.status.Appearances
}

// The histogram's 60 counts, oldest first, empty when there is no histogram.
func (self *ProviderStatusViewController) GetAppearancesPerMinute() *Int64List {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.status == nil || self.status.Appearances == nil || self.status.Appearances.AppearancesPerMinute == nil {
		return NewInt64List()
	}
	return self.status.Appearances.AppearancesPerMinute
}

// The sum of the histogram's counts.
func (self *ProviderStatusViewController) GetAppearanceTotal() int64 {
	total := int64(0)
	for _, count := range self.GetAppearancesPerMinute().getAll() {
		total += count
	}
	return total
}

// The largest bucket, for scaling the bars.
func (self *ProviderStatusViewController) GetAppearanceMaxCount() int64 {
	maxCount := int64(0)
	for _, count := range self.GetAppearancesPerMinute().getAll() {
		maxCount = max(maxCount, count)
	}
	return maxCount
}

// Adds a listener for status changes; closing the returned sub removes it.
func (self *ProviderStatusViewController) AddProviderStatusListener(listener ProviderStatusListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Notifies the listeners, each recovered on its own.
func (self *ProviderStatusViewController) statusChanged() {
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.ProviderStatusChanged()
		})
	}
}
