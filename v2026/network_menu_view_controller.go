//go:build !ios_extension

package sdk

// network_menu_view_controller.go -- the network in a desktop menu (owner,
// 2026-12-01: "can the desktop menu bar apps show the peer clients and active
// listeners on the network in the menu, similar to the tailscale menu bar
// apps?"): this device, the network's other devices with whether each is
// online, and the network's listeners. The macOS menu bar extra and the
// windows and linux tray menus draw the snapshot. What is listed, in what
// order, what a row copies and when anything is read are decided here (sidecar
// DESIGN-UI.md D1 to D3).
//
// The devices are the network's devices list (GET /network/clients: its
// top-level clients that are not hosted proxies), which the api sends with the
// network credential it keeps (api_network_credential.go). It is read only
// while the menu is open: at MenuOpened once RefreshMinInterval has passed
// since the last read, and every OpenRefreshInterval while the menu stays
// open. One read runs at a time, and a failure holds the next one back by a
// backoff that doubles up to its cap. A closed menu reads nothing, and an
// opening that no MenuClosed ends counts as closed after OpenMaxDuration, so a
// platform that misses a close does not read forever.
//
// The listeners are sidecar's (DESIGN-COMPUTE §26): every device's published
// entries with this device's badges, from sidecar's Listeners().List, read at
// each opening and at each change while open. Sidecar builds them at its
// M13a; until a listeners source is set, ListenersState is
// NetworkMenuListenersUnavailable and the menu has no listeners section. The
// menu keeps §26's rules. Until the person has acknowledged listeners:publish
// it shows "review in app" in the list's place, never an empty list. This
// desktop's own list waits for its confirmation in the app. Hidden and
// own-view entries never show, and a badge carries the rule it names. Where
// this device's stored lists hold only its own entries (owner decision 816: a
// Community network without an indexer), each opening asks the online devices
// live, each at most once a ListenersRefreshMinInterval and at most
// ListenersRefreshMaxCount of them. The menu never acts: Label, Hide, Map,
// Confirm and the disclosure stay the app's.
//
// Safe for concurrent use. Change listeners are called on a goroutine of the
// controller's, in order, never with its lock held.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	NetworkMenuErrorNone = ""
	// there is no network credential, or the server refused it: the app's own
	// screens sign in again
	NetworkMenuErrorSignInRequired = ManageDevicesErrorSignInRequired
	// the devices could not be read, or are more than the sdk keeps in one
	// list (ApiErrorKindListTooLong); the devices shown before stay as they
	// were, and a later opening reads again
	NetworkMenuErrorLoadFailed = ManageDevicesErrorLoadFailed
	// Deprecated: no longer reported. Devices more than the sdk keeps in one
	// list are NetworkMenuErrorLoadFailed.
	NetworkMenuErrorListTooLong = ManageDevicesErrorListTooLong
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// no listeners source here: the menu has no listeners section
	NetworkMenuListenersUnavailable = "unavailable"
	// not read yet
	NetworkMenuListenersLoading = "loading"
	// the person has not acknowledged listeners:publish (DESIGN-COMPUTE
	// §26.6): the menu shows "review in app", which opens the app, in the
	// list's place
	NetworkMenuListenersReviewInApp = "review_in_app"
	// the list is shown
	NetworkMenuListenersShown = "shown"
	// the list could not be read
	NetworkMenuListenersFailed = "failed"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// sidecar's badges (DESIGN-COMPUTE §26.7), on an entry or on a device
	NetworkMenuBadgeNone        = ""
	NetworkMenuBadgeReachable   = "reachable"
	NetworkMenuBadgeBlocked     = "blocked"
	NetworkMenuBadgeSharedPort  = "shared_port"
	NetworkMenuBadgeNotFromHere = "not_from_here"
	NetworkMenuBadgeNoAddress   = "no_address"
	NetworkMenuBadgeWaiting     = "waiting"
	NetworkMenuBadgeOffline     = "offline"
)

// List's words (sidecar DESIGN-UI.md, the List shape). Format values.
const (
	networkMenuListenersListVersion = 1
	networkMenuListOptionsJson      = `{"include_own_view":false}`

	networkMenuDisclosureRequired = "required"
	networkMenuListsOwn           = "own"

	networkMenuWhoseThisDevice = "this_device"
	networkMenuWhoseOwn        = "own"
	networkMenuWhoseMember     = "member"
	networkMenuWhoseTagged     = "tagged"

	// this desktop's first list waits for its confirmation
	networkMenuWithheldDevice = "device"
	// a hidden device, and one the network's document leaves out: never shown
	networkMenuWithheldHidden  = "hidden"
	networkMenuWithheldNetwork = "network"
)

// The entry kinds a device lists to the network (DESIGN-COMPUTE §26.4). Any
// other kind, an own-view one among them, is never shown.
var networkMenuListenerKinds = []string{"socket", "map", "forward", "sock", "tls", "ssh"}

// The badges the menu shows. An own-view badge (this_device_only,
// not_over_overlay, map_it) marks an entry the menu never shows.
var networkMenuListenerBadges = []string{
	NetworkMenuBadgeReachable,
	NetworkMenuBadgeBlocked,
	NetworkMenuBadgeSharedPort,
	NetworkMenuBadgeNotFromHere,
	NetworkMenuBadgeNoAddress,
	NetworkMenuBadgeWaiting,
	NetworkMenuBadgeOffline,
}

// The platforms a device's spec names. Product names, the same in every
// language.
const (
	networkMenuPlatformMacos    = "macOS"
	networkMenuPlatformIos      = "iOS"
	networkMenuPlatformIpados   = "iPadOS"
	networkMenuPlatformVisionos = "visionOS"
	networkMenuPlatformTvos     = "tvOS"
	networkMenuPlatformAndroid  = "Android"
	networkMenuPlatformWindows  = "Windows"
	networkMenuPlatformLinux    = "Linux"
)

var (
	networkMenuWindowsSpecPattern   = regexp.MustCompile(`\bwindows\b`)
	networkMenuLinuxSpecPattern     = regexp.MustCompile(`\blinux\b`)
	networkMenuAndroidSpecPattern   = regexp.MustCompile(`\bandroid\b`)
	networkMenuIphoneSpecPattern    = regexp.MustCompile(`\biphone`)
	networkMenuIpadSpecPattern      = regexp.MustCompile(`\bipad`)
	networkMenuVisionSpecPattern    = regexp.MustCompile(`\b(apple vision|realitydevice)`)
	networkMenuTvSpecPattern        = regexp.MustCompile(`\bapple ?tv`)
	networkMenuMacSpecPattern       = regexp.MustCompile(`\b(macos|imac|macbook|mac ?mini|mac ?pro|mac ?studio|mac[0-9]|xserve)`)
	networkMenuVersionSpecPattern   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*\s+\S`)
	networkMenuAppleWordSpecPattern = regexp.MustCompile(`\bapple\b`)
)

// One device of the network in the menu (DESIGN-UI D1, D2).
type NetworkMenuDevice struct {
	ClientId *Id
	// the name the user gave the device, else its description, else its spec,
	// else its client id: never empty
	Name string
	// the platform its spec names (macOS, iOS, iPadOS, Android, Windows,
	// Linux); empty when the spec names none
	Platform string
	// the system and model the app reported ("18.5 iPhone 16"); may be empty
	Spec string
	// connected now
	Online bool
	// when it last signed in or renewed its credential, in unix epoch
	// milliseconds; 0 when unknown
	LastSeenTime int64
	// what a click copies: the device's address on the network, which is its
	// client id until the bridge gives devices an address (DESIGN-UI Q-UI-73)
	CopyText string
}

type NetworkMenuDeviceList struct {
	exportedList[*NetworkMenuDevice]
}

func NewNetworkMenuDeviceList() *NetworkMenuDeviceList {
	return &NetworkMenuDeviceList{exportedList: *newExportedList[*NetworkMenuDevice]()}
}

// One listener of the network in the menu: an entry a device lists to the
// network (DESIGN-COMPUTE §26.4), as this device reads it (DESIGN-UI D3).
type NetworkMenuListenerEntry struct {
	// socket, map, forward, sock, tls or ssh
	Kind string
	// tcp or udp
	Proto string
	// where a client reaches it: ip:port at its device's overlay address, a
	// tls entry's name and port, or a sock entry's sock:<net>:<name>
	Address string
	// the person's label, else its program's name, else its target; may be
	// empty. The listing device's words, which the menu shows as text alone.
	// Not Description, which collides with NSObject's description in the
	// gomobile bindings.
	ListenerDescription string
	// its private name and port, beside its address; may be empty
	PrivateName string
	// this device's badge for it, a NetworkMenuBadge constant
	Badge string
	// what admits it, or for a blocked one the rule that would open it; may be
	// empty
	Rule string
	// what a click copies: its address
	CopyText string
}

type NetworkMenuListenerEntryList struct {
	exportedList[*NetworkMenuListenerEntry]
}

func NewNetworkMenuListenerEntryList() *NetworkMenuListenerEntryList {
	return &NetworkMenuListenerEntryList{exportedList: *newExportedList[*NetworkMenuListenerEntry]()}
}

// One device's listeners in the menu, grouped as Account › Bridge groups them
// (DESIGN-UI BR1).
type NetworkMenuListenerGroup struct {
	// the device's sidecar id, which a live ask names
	SidecarId string
	// the device's name in the network
	DeviceName string
	// the device's private name; may be empty
	PrivateName string
	// the device the menu runs on
	ThisDevice bool
	// the device's own badge (waiting, offline, no_address, not_from_here), a
	// NetworkMenuBadge constant
	Badge string
	// this desktop's first list waits for the person to confirm it in the app
	// (DESIGN-COMPUTE §26.6): the group shows "review in app" and no entries
	ReviewInApp bool
	Entries     *NetworkMenuListenerEntryList
}

type NetworkMenuListenerGroupList struct {
	exportedList[*NetworkMenuListenerGroup]
}

func NewNetworkMenuListenerGroupList() *NetworkMenuListenerGroupList {
	return &NetworkMenuListenerGroupList{exportedList: *newExportedList[*NetworkMenuListenerGroup]()}
}

// One readout of the menu.
type NetworkMenuSnapshot struct {
	// this device; nil before the devices are read, or when the api's
	// credential names no client of the list
	ThisDevice *NetworkMenuDevice
	// the network's other devices: online ones by name, then offline ones,
	// last seen first; at most PeerMaxCount of them
	Peers *NetworkMenuDeviceList
	// how many other devices are online, listed or not
	OnlinePeerCount int
	// other devices past the cap, not listed
	PeerOverflowCount int
	// the devices were read at least once
	Loaded bool
	// a read of the devices is in flight
	Loading bool
	// the last read's failure, a NetworkMenuError constant;
	// NetworkMenuErrorNone after a success
	ErrorId string

	// a NetworkMenuListeners constant
	ListenersState string
	// the network's listeners by device: this device, then the person's other
	// devices, then other members', then tagged sidecars; empty unless
	// ListenersState is NetworkMenuListenersShown
	ListenerGroups *NetworkMenuListenerGroupList
	// entries past the cap, not listed
	ListenerOverflowCount int
	// the state's version: later for each change, its lists alone included
	// (snapshot_versions.go)
	Version int64
}

// Receives every change of the snapshot.
type NetworkMenuChangeListener interface {
	NetworkMenuChanged(snapshot *NetworkMenuSnapshot)
}

// What the menu reads of sidecar's listeners (DESIGN-COMPUTE §15.3's
// SidecarListeners): List's JSON (networkMenuListenersJson), the live ask, and
// its changes, never its acts. Sidecar's SidecarListeners fills it once List,
// Refresh and AddListener are built (M13a), and OpenNetworkMenuViewController
// then sets it from the Sidecar beside the api. Until then none is set.
type networkMenuListenersSource interface {
	// every device's entries, as networkMenuListenersJson
	List(optionsJson string) (string, error)
	// a live ask of one device (LISTENERS, DESIGN-COMPUTE §26.8)
	Refresh(sidecarId string) error
	// calls changed at each change of what List answers, until the Sub closes
	addChangeCallback(changed func()) Sub
}

// List's JSON, as the menu reads it (sidecar DESIGN-UI.md, the List shape).
// Unknown keys are ignored, so sidecar may add fields.
type networkMenuListenersJson struct {
	V int `json:"v"`
	// acknowledged, grace, or required: the person has not acknowledged
	// listeners:publish
	Disclosure string `json:"disclosure"`
	// all, or own where this device's stored lists hold only its own entries
	// (owner decision 816)
	Lists   string                            `json:"lists"`
	Devices []*networkMenuListenersDeviceJson `json:"devices"`
}

type networkMenuListenersDeviceJson struct {
	SidecarId   string `json:"sidecar"`
	Name        string `json:"name"`
	PrivateName string `json:"private_name"`
	Address     string `json:"address"`
	// this_device, own, member or tagged
	Whose  string `json:"whose"`
	Online bool   `json:"online"`
	// the list's write time; empty when none is stored
	Updated string `json:"updated"`
	// DESIGN-COMPUTE §26.6's withheld word; null when the device publishes
	Withheld  *string                          `json:"withheld"`
	Badge     string                           `json:"badge"`
	Truncated bool                             `json:"truncated"`
	Entries   []*networkMenuListenersEntryJson `json:"entries"`
}

type networkMenuListenersEntryJson struct {
	Kind        string `json:"kind"`
	Proto       string `json:"proto"`
	Port        int    `json:"port"`
	Address     string `json:"address"`
	PrivateName string `json:"private_name"`
	Desc        string `json:"desc"`
	DescBy      string `json:"desc_by"`
	Badge       string `json:"badge"`
	Rule        string `json:"rule"`
	Hidden      bool   `json:"hidden"`
}

// Tunes the menu.
type networkMenuSettings struct {
	// The least time from the start of one read of the devices to the start of
	// the next: an opening within it shows the last read. The devices list is
	// a database read on the server. Non-positive reads at every opening.
	RefreshMinInterval time.Duration
	// How often the devices are read again while the menu stays open.
	// Non-positive reads only at openings.
	OpenRefreshInterval time.Duration
	// How long an opening counts as open with no MenuClosed, so a platform
	// that misses a close stops reading. Non-positive keeps it open until
	// MenuClosed.
	OpenMaxDuration time.Duration
	// The wait after a failed read before the next one may start, doubling
	// with each failure in a row up to FailureBackoffMax. Non-positive reads
	// again at the next opening.
	FailureBackoff    time.Duration
	FailureBackoffMax time.Duration
	// Bounds each read of the devices.
	RequestTimeout time.Duration
	// The most other devices the menu lists. Non-positive lists all.
	PeerMaxCount int
	// The most listener entries the menu lists, over every device.
	// Non-positive lists all.
	ListenerEntryMaxCount int
	// The least time between two live asks of one device (owner decision
	// 816).
	ListenersRefreshMinInterval time.Duration
	// The most devices one opening asks live. Non-positive asks none.
	ListenersRefreshMaxCount int

	// the clock and the wait: time.Now and time.After, replaced only by tests
	now   func() time.Time
	after func(timeout time.Duration) <-chan time.Time
}

func defaultNetworkMenuSettings() *networkMenuSettings {
	return &networkMenuSettings{
		// a menu opened again within a minute shows what it showed
		RefreshMinInterval:  60 * time.Second,
		OpenRefreshInterval: 60 * time.Second,
		// a menu is open for seconds; ten minutes is a menu left open, or a
		// close the platform missed
		OpenMaxDuration:   10 * time.Minute,
		FailureBackoff:    60 * time.Second,
		FailureBackoffMax: 10 * time.Minute,
		RequestTimeout:    30 * time.Second,
		// a menu, not a list screen: past these the app's own screens list
		// every one
		PeerMaxCount:          25,
		ListenerEntryMaxCount: 50,
		// each host also answers an asker at most once in 10 s (§26.8)
		ListenersRefreshMinInterval: 60 * time.Second,
		ListenersRefreshMaxCount:    16,
		now:                         time.Now,
		after:                       time.After,
	}
}

type NetworkMenuViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	api      *Api
	log      connect.Logger
	settings *networkMenuSettings

	changeListeners *connect.CallbackList[NetworkMenuChangeListener]
	// whether the menu is open, for the refresh loop
	open *connect.MonitorValue[bool]

	// the listeners, set before any opening and never after
	listenersSource networkMenuListenersSource
	listenersSub    Sub
	closeOnce       sync.Once

	stateLock sync.Mutex
	// every change of the state below, which the publish loop delivers
	stateMonitor *connect.Monitor
	stateVersion uint64
	// the last MenuOpened
	openTime time.Time

	thisDevice        *NetworkMenuDevice
	peers             []*NetworkMenuDevice
	onlinePeerCount   int
	peerOverflowCount int
	loaded            bool
	loading           bool
	errorId           string
	// the earliest a read of the devices may start
	nextReadTime time.Time
	// failed reads in a row
	failureCount int

	listenersState        string
	listenerGroups        []*NetworkMenuListenerGroup
	listenerOverflowCount int
	// each List read takes the next generation; a read's result applies only
	// over an older one's
	listenersReadGeneration    uint64
	listenersAppliedGeneration uint64
	// the last live ask of each device, by sidecar id
	sidecarAskTimes map[string]time.Time

	// called after each read of the devices has been applied, and after an
	// opening's live asks are made with the asked sidecar ids in order; tests
	// only, set before any opening
	testingAfterDevicesRead    func()
	testingAfterListenersAsked func(sidecarIds []string)
}

// OpenNetworkMenuViewController opens the menu's view of the network on this
// api: the devices list it reads with the network credential it keeps, and
// this device as the client its credential names. Nothing is read until the
// menu opens (MenuOpened). The caller closes it; it ends with the api.
func (self *Api) OpenNetworkMenuViewController() *NetworkMenuViewController {
	return newNetworkMenuViewController(self.ctx, self, nil, defaultNetworkMenuSettings())
}

func newNetworkMenuViewController(
	ctx context.Context,
	api *Api,
	listenersSource networkMenuListenersSource,
	settings *networkMenuSettings,
) *NetworkMenuViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	listenersState := NetworkMenuListenersUnavailable
	if listenersSource != nil {
		listenersState = NetworkMenuListenersLoading
	}
	vc := &NetworkMenuViewController{
		ctx:             cancelCtx,
		cancel:          cancel,
		api:             api,
		log:             api.log,
		settings:        settings,
		changeListeners: connect.NewCallbackList[NetworkMenuChangeListener](),
		open:            connect.NewMonitorValue(false),
		listenersSource: listenersSource,
		stateMonitor:    connect.NewMonitor(),
		errorId:         NetworkMenuErrorNone,
		listenersState:  listenersState,
		sidecarAskTimes: map[string]time.Time{},
	}
	if listenersSource != nil {
		vc.listenersSub = listenersSource.addChangeCallback(func() {
			// a closed menu reads the list at its next opening
			if vc.open.Value() {
				vc.readListeners(false)
			}
		})
	}
	go connect.HandleError(vc.run)
	go connect.HandleError(vc.runPublish)
	return vc
}

// MenuOpened says the menu opened. The devices are read if RefreshMinInterval
// and any failure's backoff have passed since the last read, and the
// listeners are read; while the menu stays open the devices are read every
// OpenRefreshInterval. Returns at once.
func (self *NetworkMenuViewController) MenuOpened() {
	if self.ctx.Err() != nil {
		return
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.openTime = self.settings.now()
	}()
	self.open.Set(true)
	self.readDevicesIfDue()
	self.readListeners(true)
}

// MenuClosed says the menu closed: nothing more is read until it opens again.
func (self *NetworkMenuViewController) MenuClosed() {
	self.open.Set(false)
}

func (self *NetworkMenuViewController) AddNetworkMenuChangeListener(listener NetworkMenuChangeListener) Sub {
	callbackId := self.changeListeners.Add(listener)
	return newSub(func() {
		self.changeListeners.Remove(callbackId)
	})
}

// GetSnapshot is the current readout. Never nil.
func (self *NetworkMenuViewController) GetSnapshot() *NetworkMenuSnapshot {
	snapshot, _ := self.snapshot()
	return snapshot
}

func (self *NetworkMenuViewController) Close() {
	self.closeOnce.Do(func() {
		self.cancel()
		self.open.Set(false)
		if self.listenersSub != nil {
			self.listenersSub.Close()
		}
	})
}

// the snapshot and the state version it reads
func (self *NetworkMenuViewController) snapshot() (*NetworkMenuSnapshot, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshotWithLock(), self.stateVersion
}

func (self *NetworkMenuViewController) snapshotWithLock() *NetworkMenuSnapshot {
	copyDevice := func(device *NetworkMenuDevice) *NetworkMenuDevice {
		copied := *device
		return &copied
	}
	var thisDevice *NetworkMenuDevice
	if self.thisDevice != nil {
		thisDevice = copyDevice(self.thisDevice)
	}
	peers := NewNetworkMenuDeviceList()
	for _, peer := range self.peers {
		peers.Add(copyDevice(peer))
	}
	listenerGroups := NewNetworkMenuListenerGroupList()
	for _, group := range self.listenerGroups {
		copiedGroup := *group
		copiedGroup.Entries = NewNetworkMenuListenerEntryList()
		for _, entry := range group.Entries.getAll() {
			copiedEntry := *entry
			copiedGroup.Entries.Add(&copiedEntry)
		}
		listenerGroups.Add(&copiedGroup)
	}
	return &NetworkMenuSnapshot{
		ThisDevice:            thisDevice,
		Peers:                 peers,
		OnlinePeerCount:       self.onlinePeerCount,
		PeerOverflowCount:     self.peerOverflowCount,
		Loaded:                self.loaded,
		Loading:               self.loading,
		ErrorId:               self.errorId,
		ListenersState:        self.listenersState,
		ListenerGroups:        listenerGroups,
		ListenerOverflowCount: self.listenerOverflowCount,
		Version:               int64(self.stateVersion),
	}
}

// Marks a change of the state for the publish loop. Callers hold stateLock.
func (self *NetworkMenuViewController) changedWithLock() {
	self.stateVersion += 1
	self.stateMonitor.NotifyAll()
}

// Delivers each change of the state to the change listeners, in order and
// coalesced, outside every lock.
func (self *NetworkMenuViewController) runPublish() {
	var deliveredVersion uint64
	for {
		var notify chan struct{}
		var snapshot *NetworkMenuSnapshot
		var version uint64
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			notify = self.stateMonitor.NotifyChannel()
			version = self.stateVersion
			if version != deliveredVersion {
				snapshot = self.snapshotWithLock()
			}
		}()
		if snapshot != nil {
			deliveredVersion = version
			for _, listener := range self.changeListeners.Get() {
				connect.HandleError(func() {
					listener.NetworkMenuChanged(snapshot)
				})
			}
			continue
		}
		select {
		case <-self.ctx.Done():
			return
		case <-notify:
		}
	}
}

// Reads the devices again every OpenRefreshInterval while the menu is open,
// and counts an opening as closed after OpenMaxDuration with no MenuClosed.
func (self *NetworkMenuViewController) run() {
	for {
		open, openNotify := self.open.Get()
		if !open {
			select {
			case <-self.ctx.Done():
				return
			case <-openNotify:
			}
			continue
		}
		var refresh <-chan time.Time
		if 0 < self.settings.OpenRefreshInterval {
			refresh = self.settings.after(self.settings.OpenRefreshInterval)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-openNotify:
			// closed, or the opening's MenuOpened read what was due
		case <-refresh:
			// a tick that raced MenuClosed reads nothing
			if !self.open.Value() {
				continue
			}
			if self.openExpired() {
				self.open.Set(false)
				continue
			}
			self.readDevicesIfDue()
		}
	}
}

func (self *NetworkMenuViewController) openExpired() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	maxDuration := self.settings.OpenMaxDuration
	return 0 < maxDuration && !self.settings.now().Before(self.openTime.Add(maxDuration))
}

// Starts a read of the devices unless one is in flight or the next may not
// start yet. Returns at once.
func (self *NetworkMenuViewController) readDevicesIfDue() {
	var readStartTime time.Time
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || self.loading {
			return false
		}
		readStartTime = self.settings.now()
		if readStartTime.Before(self.nextReadTime) {
			return false
		}
		self.loading = true
		self.changedWithLock()
		return true
	}()
	if start {
		go connect.HandleError(func() {
			self.readDevices(readStartTime)
		})
	}
}

func (self *NetworkMenuViewController) readDevices(readStartTime time.Time) {
	if self.testingAfterDevicesRead != nil {
		defer self.testingAfterDevicesRead()
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.RequestTimeout)
	defer cancel()
	var thisClientId *Id
	if clientId, err := parseByJwtClientId(self.api.GetByJwt()); err == nil {
		thisClientId = newId(clientId)
	}
	// the api sends the network credential on this route, and nothing without
	// one (api_network_credential.go); a page at a time, so no answer grows
	// with the network
	result, err := self.api.readNetworkClientsWithDevice(ctx, self.api.GetByJwt(), thisClientId)
	if err != nil && self.ctx.Err() == nil {
		self.log.Infof("[nm]devices read failed: %s", err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	defer self.changedWithLock()
	self.loading = false
	if err != nil {
		self.errorId = manageDevicesErrorFor(err, NetworkMenuErrorLoadFailed)
		self.failureCount += 1
		self.nextReadTime = self.settings.now().Add(networkMenuFailureBackoff(self.settings, self.failureCount))
		return
	}
	self.errorId = NetworkMenuErrorNone
	self.failureCount = 0
	self.nextReadTime = readStartTime.Add(self.settings.RefreshMinInterval)
	self.loaded = true
	self.thisDevice, self.peers, self.onlinePeerCount, self.peerOverflowCount = networkMenuDevicesFrom(
		result,
		thisClientId,
		self.settings.PeerMaxCount,
	)
}

// The wait after failureCount failed reads in a row: FailureBackoff, doubling
// with each, up to FailureBackoffMax. A non-positive FailureBackoffMax keeps
// FailureBackoff.
func networkMenuFailureBackoff(settings *networkMenuSettings, failureCount int) time.Duration {
	if settings.FailureBackoff <= 0 || failureCount <= 0 {
		return 0
	}
	backoff := settings.FailureBackoff
	for i := 1; i < failureCount && backoff < settings.FailureBackoffMax; i += 1 {
		backoff *= 2
	}
	if 0 < settings.FailureBackoffMax && settings.FailureBackoffMax < backoff {
		backoff = settings.FailureBackoffMax
	}
	return backoff
}

// The menu's devices from a devices list: this device, and the others, online
// ones by name, then offline ones, last seen first, at most peerMaxCount of
// them. A hosted proxy or a child client is no device of the menu, which the
// server's list already leaves out.
func networkMenuDevicesFrom(
	result *NetworkClientsResult,
	thisClientId *Id,
	peerMaxCount int,
) (thisDevice *NetworkMenuDevice, peers []*NetworkMenuDevice, onlinePeerCount int, peerOverflowCount int) {
	peers = []*NetworkMenuDevice{}
	if result == nil || result.Clients == nil {
		return
	}
	for _, client := range result.Clients.getAll() {
		if client == nil || client.ClientId == nil || client.SourceClientId != nil || client.ProxyClient != nil {
			continue
		}
		name := client.DeviceName
		if name == "" {
			name = client.DeviceDescription
		}
		if name == "" {
			name = client.DeviceSpec
		}
		if name == "" {
			name = client.ClientId.String()
		}
		var lastSeenTime int64
		if client.AuthTime != nil {
			lastSeenTime = client.AuthTime.UnixMilli()
		}
		device := &NetworkMenuDevice{
			ClientId:     client.ClientId,
			Name:         name,
			Platform:     networkMenuPlatformOf(client.DeviceSpec),
			Spec:         client.DeviceSpec,
			Online:       client.Connections != nil && 0 < client.Connections.Len(),
			LastSeenTime: lastSeenTime,
			CopyText:     client.ClientId.String(),
		}
		if thisClientId != nil && *thisClientId == *client.ClientId {
			thisDevice = device
			continue
		}
		if device.Online {
			onlinePeerCount += 1
		}
		peers = append(peers, device)
	}
	slices.SortStableFunc(peers, func(a *NetworkMenuDevice, b *NetworkMenuDevice) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		if !a.Online && a.LastSeenTime != b.LastSeenTime {
			if b.LastSeenTime < a.LastSeenTime {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return a.ClientId.Cmp(b.ClientId)
	})
	if 0 < peerMaxCount && peerMaxCount < len(peers) {
		peerOverflowCount = len(peers) - peerMaxCount
		peers = peers[:peerMaxCount]
	}
	return
}

// The platform a device's spec names, as the apps write their specs: "15.5.0
// MacBook Pro" or "15.5.0 Mac15,7" on macOS, "18.5 iPhone 16" on iOS, "17.0
// iPad Air" on iPadOS, "windows amd64" and "linux arm64" on Windows and
// Linux, and a version then the model, "16.1 Pixel 8", on Android, the one
// app whose spec names no platform. Empty when the spec names none.
func networkMenuPlatformOf(spec string) string {
	s := strings.ToLower(strings.TrimSpace(spec))
	switch {
	case s == "":
		return ""
	case networkMenuWindowsSpecPattern.MatchString(s):
		return networkMenuPlatformWindows
	case networkMenuAndroidSpecPattern.MatchString(s):
		return networkMenuPlatformAndroid
	case networkMenuLinuxSpecPattern.MatchString(s):
		return networkMenuPlatformLinux
	case networkMenuIphoneSpecPattern.MatchString(s):
		return networkMenuPlatformIos
	case networkMenuIpadSpecPattern.MatchString(s):
		return networkMenuPlatformIpados
	case networkMenuVisionSpecPattern.MatchString(s):
		return networkMenuPlatformVisionos
	case networkMenuTvSpecPattern.MatchString(s):
		return networkMenuPlatformTvos
	case networkMenuMacSpecPattern.MatchString(s):
		return networkMenuPlatformMacos
	case networkMenuAppleWordSpecPattern.MatchString(s):
		// another apple device: no guess
		return ""
	case networkMenuVersionSpecPattern.MatchString(s):
		return networkMenuPlatformAndroid
	default:
		return ""
	}
}

// Reads the listeners, if there is a source, on a goroutine of its own. At an
// opening, where this device's stored lists hold only its own entries (owner
// decision 816), it then asks the online devices live.
func (self *NetworkMenuViewController) readListeners(opening bool) {
	source := self.listenersSource
	if source == nil || self.ctx.Err() != nil {
		return
	}
	var generation uint64
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.listenersReadGeneration += 1
		generation = self.listenersReadGeneration
	}()
	go connect.HandleError(func() {
		var list *networkMenuListenersJson
		listJson, err := source.List(networkMenuListOptionsJson)
		if err == nil {
			list, err = parseNetworkMenuListenersJson(listJson)
		}
		if err != nil && self.ctx.Err() == nil {
			self.log.Infof("[nm]listeners read failed: %s", err)
		}
		state, groups, overflowCount := networkMenuListenersFrom(list, self.settings.ListenerEntryMaxCount)
		var askSidecarIds []string
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.ctx.Err() != nil {
				return
			}
			// an opening asks even when a newer read applied first: the asks
			// are each device's, at most one a ListenersRefreshMinInterval
			if opening && state == NetworkMenuListenersShown && list.Lists == networkMenuListsOwn {
				askSidecarIds = self.sidecarsToAskWithLock(list)
			}
			if generation <= self.listenersAppliedGeneration {
				return
			}
			self.listenersAppliedGeneration = generation
			self.listenersState = state
			self.listenerGroups = groups
			self.listenerOverflowCount = overflowCount
			self.changedWithLock()
		}()
		for _, sidecarId := range askSidecarIds {
			if err := source.Refresh(sidecarId); err != nil && self.ctx.Err() == nil {
				self.log.Infof("[nm]listeners ask %s failed: %s", sidecarId, err)
			}
		}
		if opening && self.testingAfterListenersAsked != nil {
			self.testingAfterListenersAsked(askSidecarIds)
		}
	})
}

// The devices an opening asks live under owner decision 816: the online ones
// but this one, in the list's order, each at most once a
// ListenersRefreshMinInterval, and at most ListenersRefreshMaxCount of them.
// Callers hold stateLock.
func (self *NetworkMenuViewController) sidecarsToAskWithLock(list *networkMenuListenersJson) []string {
	now := self.settings.now()
	devices := networkMenuListenersDevicesInOrder(list)
	listed := map[string]bool{}
	for _, device := range devices {
		listed[device.SidecarId] = true
	}
	// a device that left the network is not asked again
	for sidecarId := range self.sidecarAskTimes {
		if !listed[sidecarId] {
			delete(self.sidecarAskTimes, sidecarId)
		}
	}
	sidecarIds := []string{}
	for _, device := range devices {
		if self.settings.ListenersRefreshMaxCount <= len(sidecarIds) {
			break
		}
		if device.SidecarId == "" || device.Whose == networkMenuWhoseThisDevice || !device.Online {
			continue
		}
		if askTime, ok := self.sidecarAskTimes[device.SidecarId]; ok &&
			now.Before(askTime.Add(self.settings.ListenersRefreshMinInterval)) {
			continue
		}
		self.sidecarAskTimes[device.SidecarId] = now
		sidecarIds = append(sidecarIds, device.SidecarId)
	}
	return sidecarIds
}

func parseNetworkMenuListenersJson(listJson string) (*networkMenuListenersJson, error) {
	list := &networkMenuListenersJson{}
	if err := json.Unmarshal([]byte(listJson), list); err != nil {
		return nil, err
	}
	if list.V != networkMenuListenersListVersion {
		return nil, fmt.Errorf("listeners list v %d is not %d", list.V, networkMenuListenersListVersion)
	}
	return list, nil
}

// List's devices in the menu's order: this device, the person's other
// devices, other members', tagged sidecars, then any other, each by name.
func networkMenuListenersDevicesInOrder(list *networkMenuListenersJson) []*networkMenuListenersDeviceJson {
	rank := func(whose string) int {
		switch whose {
		case networkMenuWhoseThisDevice:
			return 0
		case networkMenuWhoseOwn:
			return 1
		case networkMenuWhoseMember:
			return 2
		case networkMenuWhoseTagged:
			return 3
		default:
			return 4
		}
	}
	devices := []*networkMenuListenersDeviceJson{}
	for _, device := range list.Devices {
		if device != nil {
			devices = append(devices, device)
		}
	}
	slices.SortStableFunc(devices, func(a *networkMenuListenersDeviceJson, b *networkMenuListenersDeviceJson) int {
		if c := rank(a.Whose) - rank(b.Whose); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.SidecarId, b.SidecarId)
	})
	return devices
}

// The menu's listeners from List's answer, nil for a failed read, under
// DESIGN-COMPUTE §26's rules: "review in app" until the person acknowledges
// listeners:publish; a hidden device, one the network's document leaves out,
// and a hidden or own-view entry never shown; this desktop's own list waiting
// for its confirmation shown as "review in app"; another device that
// publishes nothing yet shown as waiting; at most entryMaxCount entries over
// every device.
func networkMenuListenersFrom(
	list *networkMenuListenersJson,
	entryMaxCount int,
) (state string, groups []*NetworkMenuListenerGroup, overflowCount int) {
	groups = []*NetworkMenuListenerGroup{}
	if list == nil {
		state = NetworkMenuListenersFailed
		return
	}
	if list.Disclosure == networkMenuDisclosureRequired {
		state = NetworkMenuListenersReviewInApp
		return
	}
	state = NetworkMenuListenersShown
	badgeOf := func(badge string) string {
		if slices.Contains(networkMenuListenerBadges, badge) {
			return badge
		}
		return NetworkMenuBadgeNone
	}
	listedCount := 0
	for _, device := range networkMenuListenersDevicesInOrder(list) {
		withheld := ""
		if device.Withheld != nil {
			withheld = *device.Withheld
		}
		if withheld == networkMenuWithheldHidden || withheld == networkMenuWithheldNetwork {
			continue
		}
		group := &NetworkMenuListenerGroup{
			SidecarId:   device.SidecarId,
			DeviceName:  device.Name,
			PrivateName: device.PrivateName,
			ThisDevice:  device.Whose == networkMenuWhoseThisDevice,
			Badge:       badgeOf(device.Badge),
			Entries:     NewNetworkMenuListenerEntryList(),
		}
		if withheld != "" {
			if group.ThisDevice && withheld == networkMenuWithheldDevice {
				group.ReviewInApp = true
				group.Badge = NetworkMenuBadgeNone
			} else if group.Badge == NetworkMenuBadgeNone {
				group.Badge = NetworkMenuBadgeWaiting
			}
			groups = append(groups, group)
			continue
		}
		for _, entry := range device.Entries {
			if entry == nil || entry.Hidden || entry.Address == "" || !slices.Contains(networkMenuListenerKinds, entry.Kind) {
				continue
			}
			badge := badgeOf(entry.Badge)
			if entry.Badge != "" && badge == NetworkMenuBadgeNone {
				// an own-view badge, or one this build does not know
				continue
			}
			if 0 < entryMaxCount && entryMaxCount <= listedCount {
				overflowCount += 1
				continue
			}
			listedCount += 1
			group.Entries.Add(&NetworkMenuListenerEntry{
				Kind:                entry.Kind,
				Proto:               entry.Proto,
				Address:             entry.Address,
				ListenerDescription: entry.Desc,
				PrivateName:         entry.PrivateName,
				Badge:               badge,
				Rule:                entry.Rule,
				CopyText:            entry.Address,
			})
		}
		if group.Entries.Len() == 0 && group.Badge == NetworkMenuBadgeNone {
			// nothing to show of it
			continue
		}
		groups = append(groups, group)
	}
	return
}
