//go:build !ios_extension && !sidecar_page

package sdk

// manage_devices_view_controller.go -- the network's devices, for a user who
// frees a slot of the concurrent client limit so this device can be added
// (client_limit_status.go), and to manage the devices any time.
//
// The list is every client that takes a slot of the limit: the network's
// devices (its top-level clients that are not hosted proxies,
// GET /network/clients) and its hosted proxies (GET /network/proxies, with their
// credentials dropped). Each says whether it is connected, when it last signed
// in, and whether it is this device. Removing one deactivates its client on the
// server (POST /network/remove-client): its credentials are revoked, its
// connection closes, and its slot is free at once. In a Team, another person's
// device goes only with a signature of this one (api_client_removal.go).
//
// Authority: every request carries the network credential, the network's
// sign-in token, never a client token. The apps keep it beside the device's
// client token (api_network_credential.go), and a sign-in in progress passes
// its own. A client token can remove only its own client (server AUTHZ1), and a
// network that hands its client tokens to a third party (Embed) has no network
// credential in those installs. Without a network credential the controller
// sends nothing and reports ManageDevicesErrorSignInRequired, as it does when
// the server refuses the credential: the user signs in again to manage devices.
//
// After a removal frees a slot it adds this device again:
//   - opened from a device (Device OpenManageDevicesViewController): when the
//     platform holds the device off for the client limit, it ends the hold
//     (Device.RetryClientLimit) so the device dials again at once, and when the
//     hold's retry interval has not passed it retries once when it has;
//   - opened for a sign-in the limit refused
//     (NewSignInManageDevicesViewController): it calls the host's
//     ManageDevicesSignInRetry, which runs the sign-in's auth-client again.
//
// Safe for concurrent use. Listeners are called on a goroutine of the
// controller's, never with its lock held.

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// a device: the app on a phone, a computer, a provider
	ManagedDeviceKindDevice = "device"
	// a hosted proxy: a proxy the network runs from ur.io, the extension or
	// the api, which takes a slot while it is connected
	ManagedDeviceKindProxy = "proxy"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	ManageDevicesErrorNone = ""
	// there is no network credential, or the server refused it: the user
	// signs in again to manage devices
	ManageDevicesErrorSignInRequired = "sign_in_required"
	// the list could not be loaded, or is longer than the sdk keeps in one
	// list (ApiErrorKindListTooLong); a list shown before stays as it was, and
	// Refresh tries again
	ManageDevicesErrorLoadFailed = "load_failed"
	// the network has more devices than the sdk keeps in one list
	// (ApiErrorKindListTooLong). A list in pages is never refused so, and the
	// devices page no longer says it
	ManageDevicesErrorListTooLong = "list_too_long"
	// the removal failed and the device is still listed; RemoveDevice may
	// try again
	ManageDevicesErrorRemoveFailed = "remove_failed"
	// the device is another person's of the Team, or nobody's, and this one
	// could not sign its removal: it isn't let in to the Team, its person may
	// not remove others' devices, or they didn't confirm it. It is still listed
	ManageDevicesErrorRemoveUnsigned = "remove_unsigned"
)

// ManagedDevice is one client that takes a slot of the network's concurrent
// client limit.
type ManagedDevice struct {
	ClientId *Id
	// ManagedDeviceKindDevice or ManagedDeviceKindProxy
	Kind string
	// the name the user gave the device, else its description; may be empty
	Name string
	// the system and model the app reported ("18.5 iPhone 16 Pro Max"); may
	// be empty
	Spec string
	// the device this controller was opened from; never removable here (sign
	// out instead)
	ThisDevice bool
	// connected now, so it takes a slot
	Connected bool
	// when it last signed in or renewed its credential, in unix epoch
	// milliseconds; 0 when unknown
	LastSeenTime int64
}

type ManagedDeviceList struct {
	exportedList[*ManagedDevice]
}

func NewManagedDeviceList() *ManagedDeviceList {
	return &ManagedDeviceList{exportedList: *newExportedList[*ManagedDevice]()}
}

// ManageDevicesSnapshot is one readout of the controller.
type ManageDevicesSnapshot struct {
	// this device first, then connected ones, then by the time last seen: the
	// window of the list that is loaded (manage_devices_pages.go)
	Devices *ManagedDeviceList
	// the search as it was typed, and the ManageDevicesFilter* shown
	Search   string
	FilterId string
	// the page shows its search field and its filters: the network has more
	// devices than fit a screen, or one of the two is set
	ShowsSearch bool
	// more rows follow the last one, and rows were dropped before the first
	// one; rows of either side are being loaded
	HasMore     bool
	HasBefore   bool
	LoadingMore bool
	// the devices and hosted proxies of the network, those connected, and those
	// that match the search and the filter; with CountsMore each can be more,
	// since the server counts no further
	TotalCount     int
	ConnectedCount int
	MatchCount     int
	CountsMore     bool
	// why Devices is empty, a ManageDevicesEmpty* value
	EmptyId string
	// the network has too many clients to list them all: its devices here are
	// its newest ones and this device, without its providers, and the screen
	// says so above the list. Its hosted proxies are all listed.
	NewestDevicesOnly bool
	// the list loaded at least once
	Loaded bool
	// a load is in flight, or waits for the typing to rest. The rows and
	// MatchCount are the search's before until it is done
	Loading bool
	// the client a removal is in flight for; nil with none. One removal runs
	// at a time.
	RemovingClientId *Id
	// the last failure, a ManageDevicesError constant; ManageDevicesErrorNone
	// after a success
	ErrorId string
	// the removals that freed a slot and added this device again
	AddRetryCount int
	// a removal just added this device again, so the screen says it is
	// connecting this device: set with each AddRetryCount step and cleared
	// ConnectingThisDeviceDuration later
	ConnectingThisDevice bool
	// the network's Pro features in use, from the same proxies list: the list
	// shows its Prompt (pro_features_status.go). Never nil; it has no prompt
	// before the first load, or when the proxies could not be read.
	ProFeatures *ProFeaturesStatus
	// the warning of a hosted proxy of the network that tried to send email
	// over SMTP's port 25, from the same proxies list: the list shows it while
	// Show (hosted_smtp_warning.go). Never nil; not shown before the first
	// load, or when the proxies could not be read.
	SmtpWarning *HostedSmtpWarning
	// later whenever the snapshot changes, its devices alone included
	// (snapshot_versions.go)
	Version int64
}

// ManageDevicesListener receives every change of the snapshot.
type ManageDevicesListener interface {
	ManageDevicesChanged(snapshot *ManageDevicesSnapshot)
}

// ManageDevicesSignInRetry is the host's retry of a sign-in the client limit
// refused: called once after each removal that freed a slot, on a goroutine of
// the controller's, it runs the sign-in's auth-client again.
type ManageDevicesSignInRetry interface {
	RetrySignIn()
}

// What the controller needs of the device it was opened from, so a test can
// stand in for one.
type manageDevicesDevice interface {
	GetClientId() *Id
	GetApi() *Api
	GetClientLimitStatus() *ClientLimitStatus
	RetryClientLimitAfterChange() bool
}

// manageDevicesSettings tunes the controller.
type manageDevicesSettings struct {
	// how long after a removal whose retry the device refused the controller
	// retries again, and between those retries: just past the device's
	// ClientLimitRetryMinInterval (30 s by default), the least time between
	// two change retries, so a user who removes devices in a row is not left
	// in the hold. Zero or less does not retry again.
	RetryAddDelay time.Duration
	// how many times it retries again, while the hold lasts
	RetryAddAttempts int
	// bounds each request
	RequestTimeout time.Duration
	// how long the snapshot says this device is connecting after a removal
	// added it again (ConnectingThisDevice): long enough to read, and about
	// as long as the dial the retry starts. Zero or less never says it.
	ConnectingThisDeviceDuration time.Duration
	// the pages of the list (manage_devices_pages.go)
	pages *manageDevicesPageSettings
	// the time a loaded smtp warning is read at (hostedSmtpWarningFor);
	// time.Now, replaced only by tests
	now func() time.Time
	// the delay of RetryAddDelay; time.After, replaced only by tests
	after func(timeout time.Duration) <-chan time.Time
	// the delay of ConnectingThisDeviceDuration; time.After, replaced only by
	// tests
	connectingAfter func(timeout time.Duration) <-chan time.Time
}

func defaultManageDevicesSettings() *manageDevicesSettings {
	return &manageDevicesSettings{
		RetryAddDelay:                31 * time.Second,
		RetryAddAttempts:             8,
		RequestTimeout:               30 * time.Second,
		ConnectingThisDeviceDuration: 10 * time.Second,
		pages:                        defaultManageDevicesPageSettings(),
		now:                          time.Now,
		after:                        time.After,
		connectingAfter:              time.After,
	}
}

type ManageDevicesViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	api *Api
	// nil for a sign-in
	device manageDevicesDevice
	// the network credential of a sign-in in progress, and its retry; empty
	// when opened from a device, which uses the api's kept credential
	signInByJwt string
	signInRetry ManageDevicesSignInRetry

	settings  *manageDevicesSettings
	listeners *connect.CallbackList[ManageDevicesListener]

	stateLock sync.Mutex
	// the search as it was typed, and the query that is wanted. The list is of
	// an earlier query until its read is done
	search string
	query  networkClientsQuery
	// never nil; empty before the first load
	list    *manageDevicesList
	loaded  bool
	loading bool
	// each load, and what ends the one in flight
	loadGeneration uint64
	cancelLoad     context.CancelFunc
	// the typing goes on, and each search as it was typed
	searchWaits      bool
	searchGeneration uint64
	// rows at one end of the window are being read, before its first one or
	// after its last one
	reading       bool
	readingBefore bool
	// once the load in flight is done: the rows after its last one, and the
	// proxies and this device, which a load that was replaced was to read
	moreWaits        bool
	allWaits         bool
	removingClientId *Id
	errorId          string
	addRetryCount    int
	// ConnectingThisDevice, and the add retry it is for, so the clear of an
	// earlier one leaves a later one shown
	connectingThisDevice bool
	connectingRetryCount int
	proFeatures          *ProFeaturesStatus
	smtpWarning          *HostedSmtpWarning
	// the snapshots' versions
	snapshotVersions snapshotVersions
}

func newManageDevicesViewController(ctx context.Context, device Device) *ManageDevicesViewController {
	return newManageDevicesViewControllerWithDevice(ctx, device, defaultManageDevicesSettings())
}

func newManageDevicesViewControllerWithDevice(ctx context.Context, device manageDevicesDevice, settings *manageDevicesSettings) *ManageDevicesViewController {
	vc := newManageDevicesViewControllerWithApi(ctx, device.GetApi(), settings)
	vc.device = device
	return vc
}

func newManageDevicesViewControllerWithApi(ctx context.Context, api *Api, settings *manageDevicesSettings) *ManageDevicesViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &ManageDevicesViewController{
		ctx:         cancelCtx,
		cancel:      cancel,
		api:         api,
		settings:    settings,
		listeners:   connect.NewCallbackList[ManageDevicesListener](),
		query:       networkClientsQuery{filterId: ManageDevicesFilterAll},
		list:        &manageDevicesList{},
		proFeatures: ProFeaturesStatusFor(nil),
		smtpWarning: &HostedSmtpWarning{},
	}
}

// NewSignInManageDevicesViewController opens the network's devices for a
// sign-in the client limit refused (AuthNetworkClientError.ClientLimitPrompt):
// there is no device yet, so no device is this one, and every request carries
// networkByJwt, the sign-in's network token. After a removal frees a slot it
// calls retry, which runs the sign-in's auth-client again; a nil retry only
// reloads the list. The caller closes it.
func NewSignInManageDevicesViewController(api *Api, networkByJwt string, retry ManageDevicesSignInRetry) *ManageDevicesViewController {
	vc := newManageDevicesViewControllerWithApi(api.ctx, api, defaultManageDevicesSettings())
	vc.signInByJwt = networkByJwt
	vc.signInRetry = retry
	return vc
}

// OpenManageDevicesViewController opens the network's devices on this api
// alone, for a signed-in app that holds no device (a desktop app's settings
// while it is disconnected): every request carries the network credential the
// api keeps, no device is this one, and a removal adds nothing, since there is
// no hold or sign-in to retry. Without a network credential it reports
// ManageDevicesErrorSignInRequired. The caller closes it; it ends with the api.
func (self *Api) OpenManageDevicesViewController() *ManageDevicesViewController {
	return newManageDevicesViewControllerWithApi(self.ctx, self, defaultManageDevicesSettings())
}

// Start loads the list.
func (self *ManageDevicesViewController) Start() {
	self.Refresh()
}

func (self *ManageDevicesViewController) Stop() {}

func (self *ManageDevicesViewController) Close() {
	self.cancel()
}

// GetCanManage reports whether the controller holds a network credential to
// list and remove devices with. Without one the user signs in again.
func (self *ManageDevicesViewController) GetCanManage() bool {
	return self.networkByJwt() != ""
}

func (self *ManageDevicesViewController) AddManageDevicesListener(listener ManageDevicesListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// GetSnapshot is the current readout. Never nil.
func (self *ManageDevicesViewController) GetSnapshot() *ManageDevicesSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshotWithLock()
}

func (self *ManageDevicesViewController) snapshotWithLock() *ManageDevicesSnapshot {
	snapshot := &ManageDevicesSnapshot{
		Devices:              NewManagedDeviceList(),
		Loaded:               self.loaded,
		RemovingClientId:     self.removingClientId,
		ErrorId:              self.errorId,
		AddRetryCount:        self.addRetryCount,
		ConnectingThisDevice: self.connectingThisDevice,
		ProFeatures:          cloneProFeaturesStatus(self.proFeatures),
		SmtpWarning:          cloneHostedSmtpWarning(self.smtpWarning),
	}
	self.listSnapshotWithLock(snapshot)
	snapshot.Version = self.snapshotVersions.of(snapshot)
	return snapshot
}

func (self *ManageDevicesViewController) publish() {
	snapshot := self.GetSnapshot()
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.ManageDevicesChanged(snapshot)
		})
	}
}

// networkByJwt is the credential every request carries: the sign-in's, else the
// network credential the api keeps beside the device's client token.
func (self *ManageDevicesViewController) networkByJwt() string {
	if self.signInByJwt != "" {
		return self.signInByJwt
	}
	return self.api.networkCredential()
}

// Refresh loads the list again, with its search and as far as it is loaded. A
// refresh replaces one in flight.
func (self *ManageDevicesViewController) Refresh() {
	self.startLoad(true)
}

// manageDevicesErrorFor maps a failed request: a missing network credential,
// or one the server refused (401, 403), needs a new sign-in; any other failure,
// a devices list longer than the sdk keeps among them, is the given retryable
// one, so a screen always has words for it.
func manageDevicesErrorFor(err error, failed string) string {
	if errors.Is(err, ErrNetworkCredentialRequired) {
		return ManageDevicesErrorSignInRequired
	}
	var refusal *apiClientRemovalError
	if errors.Is(err, errApiClientRemovalUnsigned) || errors.As(err, &refusal) {
		return ManageDevicesErrorRemoveUnsigned
	}
	var statusError *connect.HttpStatusError
	if errors.As(err, &statusError) &&
		(statusError.StatusCode == http.StatusUnauthorized || statusError.StatusCode == http.StatusForbidden) {
		return ManageDevicesErrorSignInRequired
	}
	return failed
}

// RemoveDevice removes a device or hosted proxy of the list. Its client is
// deactivated on the server, which revokes its credentials, closes its
// connection and frees its slot at once; then the controller adds this device
// again (see the file header) and reloads the list. A client the server no
// longer has reads as removed. This device is never removed here, and one
// removal runs at a time.
func (self *ManageDevicesViewController) RemoveDevice(clientId *Id) {
	if clientId == nil {
		return
	}
	if self.device != nil {
		if thisClientId := self.device.GetClientId(); thisClientId != nil && *thisClientId == *clientId {
			return
		}
	}
	networkByJwt := self.networkByJwt()
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || self.removingClientId != nil {
			return false
		}
		if networkByJwt == "" {
			self.errorId = ManageDevicesErrorSignInRequired
			return true
		}
		self.removingClientId = clientId
		return true
	}()
	if !start {
		return
	}
	self.publish()
	if networkByJwt == "" {
		return
	}
	go connect.HandleError(func() {
		// the network credential removes the person's own clients, and in a
		// Team another person's with this device's signature
		// (api_client_removal.go); a client token would remove only its own
		err := self.api.removeClientSigned(self.ctx, clientId, networkByJwt, func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, self.settings.RequestTimeout)
		})
		removed := err == nil
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.removingClientId = nil
			if removed {
				self.errorId = ManageDevicesErrorNone
				self.list.remove(clientId)
			} else {
				self.errorId = manageDevicesErrorFor(err, ManageDevicesErrorRemoveFailed)
			}
		}()
		self.publish()
		if removed && self.ctx.Err() == nil {
			self.retryAdd()
			self.Refresh()
		}
	})
}

// retryAdd adds this device again after a removal freed a slot: the device's
// hold ends at once, or the sign-in runs its auth-client again. The device's
// retry is the change retry (Device.RetryClientLimitAfterChange): the removal
// is a change the server confirmed, so the backoff of the retries refused
// before it does not hold this one back.
func (self *ManageDevicesViewController) retryAdd() {
	switch {
	case self.device != nil:
		retry := func() (held bool, retried bool) {
			status := self.device.GetClientLimitStatus()
			if status == nil || status.Status != ClientLimitStatusExceeded {
				// not held: nothing to retry
				return false, false
			}
			return true, self.device.RetryClientLimitAfterChange()
		}
		held, retried := retry()
		if !held {
			return
		}
		self.countAddRetry()
		if !retried && 0 < self.settings.RetryAddDelay {
			// inside the change retries' interval, from a removal just
			// before: again each RetryAddDelay while the hold lasts, so
			// removals in a row are not left waiting out the hold. The device
			// decides when a retry dials; one it refuses costs nothing.
			go connect.HandleError(func() {
				for range self.settings.RetryAddAttempts {
					select {
					case <-self.ctx.Done():
						return
					case <-self.settings.after(self.settings.RetryAddDelay):
					}
					if held, retried := retry(); !held || retried {
						return
					}
				}
			})
		}
	case self.signInRetry != nil:
		self.countAddRetry()
		connect.HandleError(self.signInRetry.RetrySignIn)
	}
}

// Counts an add retry, and says this device is connecting for
// ConnectingThisDeviceDuration. A later retry restarts the time.
func (self *ManageDevicesViewController) countAddRetry() {
	connectingDuration := self.settings.ConnectingThisDeviceDuration
	retryCount := func() int {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.addRetryCount += 1
		if 0 < connectingDuration {
			self.connectingThisDevice = true
			self.connectingRetryCount = self.addRetryCount
		}
		return self.addRetryCount
	}()
	self.publish()
	if connectingDuration <= 0 {
		return
	}
	go connect.HandleError(func() {
		select {
		case <-self.ctx.Done():
			return
		case <-self.settings.connectingAfter(connectingDuration):
		}
		self.endConnectingThisDevice(retryCount)
	})
}

// Ends ConnectingThisDevice when its time for the add retry `retryCount`
// passed, unless a later retry restarted it.
func (self *ManageDevicesViewController) endConnectingThisDevice(retryCount int) {
	ended := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.connectingThisDevice || self.connectingRetryCount != retryCount {
			return false
		}
		self.connectingThisDevice = false
		return true
	}()
	if ended {
		self.publish()
	}
}
