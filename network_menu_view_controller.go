//go:build !ios_extension && !sidecar_page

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
// each opening and at each change while open. Without a Sidecar or an
// enrolled local daemon, ListenersState is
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
// The programs are D4's (sidecar_network_menu_programs.go): the person's running
// programs, and any that wait on them, from this device's Programs(), read at
// each opening and at each change while open, and never while closed.
// The app can supply its own Sidecar or use the enrolled local daemon;
// without one, ProgramsState is NetworkMenuProgramsUnavailable and the menu
// has no Programs section. A row opens its program in the app (T14) and
// "N more" opens the program list (T13); the menu acts on no program.
//
// Safe for concurrent use. Change listeners are called on a goroutine of the
// controller's, in order, never with its lock held.

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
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
	// the menu reads its first devices alone, and no longer says it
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

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// no programs section here: the menu has no Programs section
	NetworkMenuProgramsUnavailable = "unavailable"
	// no member is signed in on this device: the menu has no Programs
	// section (DESIGN-UI D1)
	NetworkMenuProgramsSignedOut = "signed_out"
	// not read yet at this opening: "Loading"
	NetworkMenuProgramsLoading = "loading"
	// nothing runs and nothing waits on the person: "No programs running"
	NetworkMenuProgramsEmpty = "empty"
	// the programs could not be read: "Couldn't load your programs."
	NetworkMenuProgramsFailed = "failed"
	// the programs are shown
	NetworkMenuProgramsShown = "shown"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// D4's groups in menu order: what waits on the person first, then the
	// busy dot's states
	NetworkMenuProgramGroupNeedsYou = "needs_you"
	NetworkMenuProgramGroupWorking  = "working"
	NetworkMenuProgramGroupWaiting  = "waiting"
	NetworkMenuProgramGroupIdle     = "idle"
	NetworkMenuProgramGroupOffline  = "offline"
)

// List's words (sidecar DESIGN-UI.md, the List shape). Format values.
const (
	networkMenuListenersListVersion = 1
	networkMenuListOptionsJson      = `{"include_own_view":false}`

	networkMenuDisclosureAcknowledged = "acknowledged"
	networkMenuDisclosureGrace        = "grace"
	networkMenuDisclosureRequired     = "required"
	networkMenuListsAll               = "all"
	networkMenuListsOwn               = "own"

	networkMenuBadgeListed = "listed"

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
	networkMenuWindowsSpecPattern   = &lazyRegexp{expression: `\bwindows\b`}
	networkMenuLinuxSpecPattern     = &lazyRegexp{expression: `\blinux\b`}
	networkMenuAndroidSpecPattern   = &lazyRegexp{expression: `\bandroid\b`}
	networkMenuIphoneSpecPattern    = &lazyRegexp{expression: `\biphone`}
	networkMenuIpadSpecPattern      = &lazyRegexp{expression: `\bipad`}
	networkMenuVisionSpecPattern    = &lazyRegexp{expression: `\b(apple vision|realitydevice)`}
	networkMenuTvSpecPattern        = &lazyRegexp{expression: `\bapple ?tv`}
	networkMenuMacSpecPattern       = &lazyRegexp{expression: `\b(macos|imac|macbook|mac ?mini|mac ?pro|mac ?studio|mac[0-9]|xserve)`}
	networkMenuVersionSpecPattern   = &lazyRegexp{expression: `^[0-9]+(\.[0-9]+)*\s+\S`}
	networkMenuAppleWordSpecPattern = &lazyRegexp{expression: `\bapple\b`}
)

// One device of the network in the menu (DESIGN-UI D1, D2).
type NetworkMenuDevice struct {
	// A standing pairing with this device's island, never inferred from a name.
	Paired   bool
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

// One program in the menu (DESIGN-UI D4): the numbers and states the app
// words as `<dot> <name> — <words>`, its words the bar's ("12 of 20 · about 10
// min left", "5 open"), with "needs you" where something waits. A menu shows
// text, so there is no bar.
type NetworkMenuProgram struct {
	// what a click opens in the app (T14)
	ProgramId string
	// the program's name, which the menu shows as text alone
	Name string
	// its group, a NetworkMenuProgramGroup constant
	Group string
	// the busy dot: working, waiting, idle or offline
	Busy string
	// its runs running now
	RunningRunCount int
	// what waits on the person; positive puts it under Needs you
	NeedsYouCount int
	// when an agent of its run was last active, in unix epoch milliseconds; 0
	// when none was seen active
	LastActiveTime int64
	// the bar's kind: steps, count, open_ended, or none for no goal, whose
	// ProgressOpen counts the running agents; empty where no progress is known
	ProgressKind string
	// finished steps or units: done, failed and skipped
	ProgressFinished int64
	// of which failed
	ProgressFailed int64
	ProgressOpen   int64
	ProgressTotal  int64
	// a lone batch's unit, which the menu shows as text alone; may be empty
	ProgressUnit string
	// an open-ended goal's steps finished in the last 24 hours
	ProgressDone24h    int
	HasProgressDone24h bool
	// the provider's rounded guess of the time left, for steps and counts
	// while the run goes on
	TimeLeftSeconds int64
	HasTimeLeft     bool
	// done, stopped, failed or ended once the run has ended; empty while it
	// goes on
	Ended string
}

type NetworkMenuProgramList struct {
	exportedList[*NetworkMenuProgram]
}

func NewNetworkMenuProgramList() *NetworkMenuProgramList {
	return &NetworkMenuProgramList{exportedList: *newExportedList[*NetworkMenuProgram]()}
}

// One readout of the menu.
type NetworkMenuSnapshot struct {
	// Opens Paired devices in the app. Only a Community island can pair.
	ShowPairDevice bool
	// The Community status link to Storage. Absent while caught up.
	ShowSyncStatus   bool
	SyncHolder       string
	SyncOffline      bool
	SyncWaitingCount int32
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

	// a NetworkMenuPrograms constant
	ProgramsState string
	// the person's running programs and those that wait on them: Needs you
	// first, then Working, Waiting, Idle and Offline, by name within each; at
	// most 20, and empty unless ProgramsState is NetworkMenuProgramsShown
	Programs *NetworkMenuProgramList
	// programs past the cap, not listed: "N more", which opens the app at T13
	ProgramOverflowCount int
	// The opening's Left open indicator. Only the ready state carries counts.
	// A menu never receives a thread title, path or action digest.
	ThreadsState    string
	ThreadQuestions int
	ThreadWork      int
	ThreadProblems  int
	ThreadAmber     bool
	// a SidecarLeftOpenKept* value: whether this device keeps folders with
	// unsaved work, and how many, whatever ThreadsState says
	KeptId    string
	KeptCount int
	// the one leave to say that nothing is left behind: the counts, the folders
	// and the messages that wait for the person were read, and there is nothing
	// (owner decision 1273)
	NothingLeft bool
	// Even an unchanged count can represent different work. Invalidate old clicks.
	ThreadVersion int64
	// The menu's rows for all of the above, in order: what a menu draws. Never
	// nil.
	Rows *NetworkMenuRowList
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
// its changes, never its acts. Only the app asks for private entries or
// the publication disclosure. The tray opens the review in the app.
type networkMenuListenersSource interface {
	// every device's entries, as networkMenuListenersJson
	List(optionsJson string) (string, error)
	// a live ask of one device (LISTENERS, DESIGN-COMPUTE §26.8)
	Refresh(sidecarId string) error
	// calls changed at each change of what List answers, until the Sub closes
	addChangeCallback(changed func()) Sub
}

// The menu's Programs section (sidecar_network_menu_programs.go), which reads the
// person's programs while the menu is open. Set before any opening and never
// after.
type networkMenuProgramsSection interface {
	// Starts the opening's reads and returns at once. changed marks each
	// readout the section applies; it takes the controller's lock.
	opened(opening *networkMenuOpening, changed func())
	// The section's readout. Called with the controller's lock held, so it
	// takes no lock of the controller's.
	readout() (state string, programs []*NetworkMenuProgram, overflowCount int)
}

// List's JSON, as the menu reads it (sidecar DESIGN-UI.md, the List shape).
// Unknown keys are ignored, so sidecar may add fields.
type networkMenuListenersJson struct {
	V int `json:"v,case:strict"`
	// acknowledged, grace, or required: the person has not acknowledged
	// listeners:publish
	Disclosure string `json:"disclosure,case:strict"`
	// all, or own where this device's stored lists hold only its own entries
	// (owner decision 816)
	Lists   string                            `json:"lists,case:strict"`
	Devices []*networkMenuListenersDeviceJson `json:"devices,case:strict"`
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

// The read-only sections for a single desktop opening. Device-only builds
// leave them empty. The daemon's handle lives only for this opening.
type networkMenuSections struct {
	listeners     networkMenuListenersSource
	programs      networkMenuProgramsSection
	followStorage func(context.Context, func(networkMenuStorage))
	followThreads func(context.Context, func(networkMenuThreads))
}

// The absence of an enrolled source leaves the section hidden. A failed
// read clears stale counts without pretending the person finished everything.
const (
	NetworkMenuThreadsLoading     = "loading"
	NetworkMenuThreadsReady       = "ready"
	NetworkMenuThreadsUnavailable = "unavailable"
)

// The cursor stays inside the SDK. The menu receives only a local version.
type networkMenuThreads struct {
	state     string
	questions int
	work      int
	problems  int
	amber     bool
	cursor    string
	// a SidecarLeftOpenKept* value, and how many
	keptId    string
	keptCount int
	// no message that a run would send waits for the person
	noneHeld bool
}

// Whether nothing is left behind, as NetworkMenuSnapshot.NothingLeft.
func (self networkMenuThreads) nothingLeft() bool {
	return self.state == NetworkMenuThreadsReady && self.questions == 0 && self.work == 0 && self.problems == 0 &&
		self.keptId == SidecarLeftOpenKeptNone && self.noneHeld
}

// Only display data crosses from storage. No pairing numbers or credentials.
type networkMenuStorage struct {
	showPair         bool
	pairedSidecarIds map[connect.Id]bool
	showSync         bool
	holder           string
	offline          bool
	waitingCount     int32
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

	// Optional desktop sources. Opening a daemon connection runs off the ui thread.
	localState    *LocalState
	openSections  func(context.Context) *networkMenuSections
	followStorage func(context.Context, func(networkMenuStorage))
	followThreads func(context.Context, func(networkMenuThreads))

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

// One native menu opening, with the deadline measured from the first notice.
type networkMenuOpening struct {
	ctx      context.Context
	cancel   context.CancelFunc
	deadline time.Time
	now      func() time.Time

	// These sections belong to this opening even if an old read finishes late.
	sections      networkMenuSections
	storage       networkMenuStorage
	threads       networkMenuThreads
	threadVersion int64

	// The controller's stateLock guards List order and the opening's live asks.
	listenersReadGeneration    uint64
	listenersAppliedGeneration uint64
	listenerAskSidecarIds      []string
	listenerAsksDone           bool
}

// An opening admits reads only before its close or deadline.
func (self *networkMenuOpening) active() bool {
	return self.activeAt(self.now())
}

// Uses the same clock sample for admission and the operation's timing.
func (self *networkMenuOpening) activeAt(now time.Time) bool {
	return self.ctx.Err() == nil && (self.deadline.IsZero() || now.Before(self.deadline))
}

type NetworkMenuViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	api      *Api
	log      connect.Logger
	settings *networkMenuSettings

	changeListeners *connect.CallbackList[NetworkMenuChangeListener]
	// the current menu opening, or nil
	open *connect.MonitorValue[*networkMenuOpening]

	// the listeners, set before any opening and never after
	listenersSource networkMenuListenersSource
	// the programs, set before any opening and never after
	programs networkMenuProgramsSection

	stateLock sync.Mutex
	// every change of the state below, which the publish loop delivers
	stateMonitor *connect.Monitor
	stateVersion uint64

	// Only ids with exactly one visible device across all pages, before the menu cap.
	sidecarIdClientIds map[connect.Id]connect.Id
	thisDevice         *NetworkMenuDevice
	peers              []*NetworkMenuDevice
	onlinePeerCount    int
	peerOverflowCount  int
	loaded             bool
	loading            bool
	errorId            string
	// the earliest a read of the devices may start
	nextReadTime time.Time
	// failed reads in a row
	failureCount int

	listenersState        string
	listenerGroups        []*NetworkMenuListenerGroup
	listenerOverflowCount int
	// the last live ask of each device, by sidecar id
	sidecarAskTimes map[string]time.Time

	// Test hooks for completion of each read and the opening's live asks.
	// Set before any opening.
	testingAfterDevicesRead    func()
	testingAfterListenersRead  func()
	testingAfterListenersAsked func(sidecarIds []string)
}

// OpenNetworkMenuViewController opens the menu's view of the network on this
// api: the devices list it reads with the network credential it keeps, and
// this device as the client its credential names. Nothing is read until the
// menu opens (MenuOpened). The caller closes it; it ends with the api.
func (self *Api) OpenNetworkMenuViewController() *NetworkMenuViewController {
	return newNetworkMenuViewController(self.ctx, self, nil, nil, defaultNetworkMenuSettings())
}

func newNetworkMenuViewController(
	ctx context.Context,
	api *Api,
	listenersSource networkMenuListenersSource,
	programs networkMenuProgramsSection,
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
		open:            connect.NewMonitorValue[*networkMenuOpening](nil),
		listenersSource: listenersSource,
		programs:        programs,
		stateMonitor:    connect.NewMonitor(),
		errorId:         NetworkMenuErrorNone,
		listenersState:  listenersState,
		sidecarAskTimes: map[string]time.Time{},
	}
	go connect.HandleError(vc.run)
	go connect.HandleError(vc.runPublish)
	return vc
}

// MenuOpened says the menu opened. The devices are read if RefreshMinInterval
// and any failure's backoff have passed since the last read, and the
// listeners and the programs are read; while the menu stays open the devices
// are read every OpenRefreshInterval. Returns at once.
func (self *NetworkMenuViewController) MenuOpened() {
	opening := func() *networkMenuOpening {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || self.open.Value() != nil {
			return nil
		}
		ctx, cancel := context.WithCancel(self.ctx)
		opening := &networkMenuOpening{ctx: ctx, cancel: cancel, now: self.settings.now}
		if maxDuration := self.settings.OpenMaxDuration; 0 < maxDuration {
			opening.deadline = opening.now().Add(maxDuration)
		}
		self.open.Set(opening)
		return opening
	}()
	if opening == nil {
		return
	}
	self.readDevicesIfDue(opening)
	if open := self.settings.openSections; open != nil {
		go connect.HandleError(func() {
			if sections := open(opening.ctx); sections != nil {
				self.startSections(opening, *sections)
			}
		})
		return
	}
	self.startSections(opening, networkMenuSections{
		listeners: self.listenersSource, programs: self.programs, followStorage: self.settings.followStorage,
		followThreads: self.settings.followThreads,
	})
}

// A slow daemon cannot attach to a later opening. The sources are immutable
// after publication and their callbacks never run under the menu's lock.
func (self *NetworkMenuViewController) startSections(opening *networkMenuOpening, sections networkMenuSections) {
	self.stateLock.Lock()
	if !opening.active() {
		self.stateLock.Unlock()
		return
	}
	opening.sections = sections
	if sections.followThreads != nil {
		opening.threads.state = NetworkMenuThreadsLoading
		if self.settings.openSections == nil {
			self.changedWithLock()
		}
	}
	if self.settings.openSections != nil {
		if sections.listeners != nil {
			self.listenersState = NetworkMenuListenersLoading
		}
		self.changedWithLock()
	}
	self.stateLock.Unlock()
	if sections.listeners != nil {
		go connect.HandleError(func() { self.followListeners(opening) })
	}
	if sections.programs != nil {
		sections.programs.opened(opening, self.programsChanged)
	}
	if sections.followThreads != nil {
		go connect.HandleError(func() {
			sections.followThreads(opening.ctx, func(update networkMenuThreads) {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if opening.active() && update != opening.threads {
					opening.threads = update
					self.changedWithLock()
					opening.threadVersion = int64(self.stateVersion)
				}
			})
		})
	}
	if sections.followStorage != nil {
		go connect.HandleError(func() {
			sections.followStorage(opening.ctx, func(storage networkMenuStorage) {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				if opening.active() && !opening.storage.equal(storage) {
					opening.storage = storage
					self.changedWithLock()
				}
			})
		})
	}
}

// Coalesce storage changes that did not affect this readout.
func (self networkMenuStorage) equal(other networkMenuStorage) bool {
	return self.showPair == other.showPair && self.showSync == other.showSync &&
		self.holder == other.holder && self.offline == other.offline && self.waitingCount == other.waitingCount &&
		maps.Equal(self.pairedSidecarIds, other.pairedSidecarIds)
}

// Marks a readout the programs section applied, for the publish loop.
func (self *NetworkMenuViewController) programsChanged() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changedWithLock()
}

// MenuClosed says the menu closed: nothing more is read until it opens again.
func (self *NetworkMenuViewController) MenuClosed() {
	self.closeOpening(nil)
}

// A timer may only close the opening it was armed for. A host close applies
// to the current opening.
func (self *NetworkMenuViewController) closeOpening(expected *networkMenuOpening) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	opening := self.open.Value()
	if opening == nil || (expected != nil && expected != opening) {
		return
	}
	opening.cancel()
	self.open.Set(nil)
	if self.settings.openSections != nil {
		self.listenersState = NetworkMenuListenersUnavailable
		self.listenerGroups = nil
		self.listenerOverflowCount = 0
	}
	if self.settings.openSections != nil || opening.sections.followStorage != nil || opening.sections.followThreads != nil {
		self.changedWithLock()
	}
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
	self.cancel()
	self.MenuClosed()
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
	var storage networkMenuStorage
	var threads networkMenuThreads
	var threadVersion int64
	programSection := self.programs
	if opening := self.open.Value(); opening != nil {
		storage = opening.storage
		if opening.active() {
			threads = opening.threads
			threadVersion = opening.threadVersion
		}
		if self.settings.openSections != nil {
			programSection = opening.sections.programs
		}
	}
	pairedClientIds := map[connect.Id]bool{}
	if storage.showPair && self.errorId == NetworkMenuErrorNone {
		for sidecarId := range storage.pairedSidecarIds {
			if clientId, ok := self.sidecarIdClientIds[sidecarId]; ok {
				pairedClientIds[clientId] = true
			}
		}
	}
	peers := NewNetworkMenuDeviceList()
	for _, peer := range self.peers {
		device := copyDevice(peer)
		device.Paired = device.ClientId != nil && pairedClientIds[device.ClientId.id]
		peers.Add(device)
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
	programsState := NetworkMenuProgramsUnavailable
	programs := NewNetworkMenuProgramList()
	programOverflowCount := 0
	if programSection != nil {
		var rows []*NetworkMenuProgram
		// the section's rows are new for each readout
		programsState, rows, programOverflowCount = programSection.readout()
		programs.addAll(rows...)
	}
	snapshot := &NetworkMenuSnapshot{
		ShowPairDevice:        storage.showPair,
		ShowSyncStatus:        storage.showSync,
		SyncHolder:            storage.holder,
		SyncOffline:           storage.offline,
		SyncWaitingCount:      storage.waitingCount,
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
		ProgramsState:         programsState,
		Programs:              programs,
		ProgramOverflowCount:  programOverflowCount,
		ThreadsState:          threads.state, ThreadVersion: threadVersion,
		ThreadQuestions: threads.questions, ThreadWork: threads.work,
		ThreadProblems: threads.problems, ThreadAmber: threads.amber,
		KeptId: threads.keptId, KeptCount: threads.keptCount, NothingLeft: threads.nothingLeft(),
		Version: int64(self.stateVersion),
	}
	snapshot.Rows = NewNetworkMenuRowList()
	snapshot.Rows.addAll(networkMenuRowsOf(snapshot)...)
	return snapshot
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
	defer self.MenuClosed()
	for {
		opening, openNotify := self.open.Get()
		var next <-chan time.Time
		if opening != nil {
			now := opening.now()
			if !opening.activeAt(now) {
				self.closeOpening(opening)
				continue
			}
			interval := self.settings.OpenRefreshInterval
			if !opening.deadline.IsZero() {
				remaining := opening.deadline.Sub(now)
				if interval <= 0 || remaining < interval {
					interval = remaining
				}
			}
			if 0 < interval {
				next = self.settings.after(interval)
			}
		}
		select {
		case <-self.ctx.Done():
			return
		case <-openNotify:
			// closed, or the opening's MenuOpened read what was due
		case <-next:
			if 0 < self.settings.OpenRefreshInterval {
				self.readDevicesIfDue(opening)
			}
		}
	}
}

// Starts a read of the devices unless one is in flight or the next may not
// start yet. Returns at once.
func (self *NetworkMenuViewController) readDevicesIfDue(opening *networkMenuOpening) {
	var readStartTime time.Time
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		readStartTime = opening.now()
		if !opening.activeAt(readStartTime) || self.loading || readStartTime.Before(self.nextReadTime) {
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
	// the api sends the network credential on this route, and nothing without
	// one (api_network_credential.go). The first page has every device that the
	// menu lists, and counts the others
	var thisClientId *Id
	if clientId, ok := desktopClientId(self.api.GetByJwt(), self.settings.localState); ok {
		thisClientId = newId(clientId)
	}
	result, counts, err := self.readFirstDevices(ctx, thisClientId)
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
	self.sidecarIdClientIds = networkMenuBindings(result)
	self.thisDevice, self.peers, self.onlinePeerCount, self.peerOverflowCount = networkMenuDevicesFrom(
		result,
		thisClientId,
		self.settings.PeerMaxCount,
	)
	if counts != nil {
		otherCount, otherOnlineCount := counts.Total, counts.Connected
		if self.thisDevice != nil {
			otherCount -= 1
			if self.thisDevice.Online {
				otherOnlineCount -= 1
			}
		}
		// the counts and the rows are of one answer, but this device's may be
		// of the next
		self.onlinePeerCount = max(self.onlinePeerCount, otherOnlineCount)
		self.peerOverflowCount = max(self.peerOverflowCount, otherCount-len(self.peers))
	}
}

// The pages that the menu reads at most for its devices. One is enough but where
// few of a very large network's devices are connected.
const networkMenuDevicesReadMaxCount = 5

// The network's first devices in the order that people read them, this one
// among them wherever it stands, and how many there are.
func (self *NetworkMenuViewController) readFirstDevices(ctx context.Context, thisClientId *Id) (*NetworkClientsResult, *networkClientsCounts, error) {
	byJwt := self.api.GetByJwt()
	clients := NewNetworkClientInfoList()
	var counts *networkClientsCounts
	newestDevicesOnly := false
	cursor := ""
	for range networkMenuDevicesReadMaxCount {
		page, err := self.api.readRecentNetworkClients(ctx, byJwt, networkClientsQuery{}, cursor, networkClientsPageLimit)
		if err != nil {
			return nil, nil, err
		}
		if page.Clients != nil {
			clients.addAll(page.Clients.getAll()...)
		}
		if counts == nil {
			counts = page.Counts
		}
		newestDevicesOnly = newestDevicesOnly || page.NewestDevicesOnly
		cursor = page.NextCursor
		if cursor == "" || self.settings.PeerMaxCount < clients.Len() {
			break
		}
	}
	result := &NetworkClientsResult{Clients: clients}
	if thisClientId != nil && (cursor != "" || newestDevicesOnly) && networkClientsResultFor(result, thisClientId).Clients.Len() == 0 {
		this, err := self.api.readNetworkClient(ctx, byJwt, thisClientId)
		if err != nil {
			return nil, nil, err
		}
		clients.addAll(this.Clients.getAll()...)
	}
	return result, counts, nil
}

// A signed-in desktop may restore the network credential first, before
// opening a tunnel. Only a client of that same person names this device: the
// one another member of the team left here is not this sign-in's.
func desktopClientId(byJwt string, localState *LocalState) (connect.Id, bool) {
	if id, err := parseByJwtClientId(byJwt); err == nil {
		return id, id != (connect.Id{})
	}
	person, ok := sidecarPersonOf(byJwt)
	if !ok || localState == nil {
		return connect.Id{}, false
	}
	clientJwt := localState.GetByClientJwt()
	if client, ok := sidecarPersonOf(clientJwt); !ok || person != client {
		return connect.Id{}, false
	}
	id, err := parseByJwtClientId(clientJwt)
	return id, err == nil && id != (connect.Id{})
}

// A binding can move between pages. Refuse every ambiguous id, including
// one also claimed by a row beyond the menu cap. Old servers send no ids.
func networkMenuBindings(result *NetworkClientsResult) map[connect.Id]connect.Id {
	ids := map[connect.Id]connect.Id{}
	if result == nil || result.Clients == nil {
		return ids
	}
	for _, client := range result.Clients.getAll() {
		if client == nil || client.ClientId == nil || client.SourceClientId != nil ||
			client.ProxyClient != nil || client.SidecarIds == nil {
			continue
		}
		for _, id := range client.SidecarIds.getAll() {
			if id == nil || id.id == (connect.Id{}) {
				continue
			}
			if other, ok := ids[id.id]; ok && other != client.ClientId.id {
				ids[id.id] = connect.Id{}
			} else {
				ids[id.id] = client.ClientId.id
			}
		}
	}
	maps.DeleteFunc(ids, func(_ connect.Id, clientId connect.Id) bool { return clientId == (connect.Id{}) })
	return ids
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

// Subscribes before the opening's initial list so a change at admission is
// visible either in that read or in a change callback.
func (self *NetworkMenuViewController) followListeners(opening *networkMenuOpening) {
	source := opening.sections.listeners
	if !opening.active() {
		return
	}
	subscription := source.addChangeCallback(func() {
		self.readListeners(opening)
	})
	if subscription != nil {
		defer subscription.Close()
	}
	self.readListeners(opening)
	go connect.HandleError(func() {
		askedSidecarIds := self.refreshListenerSidecars(opening)
		if self.testingAfterListenersAsked != nil {
			self.testingAfterListenersAsked(askedSidecarIds)
		}
	})
	<-opening.ctx.Done()
}

// Reads and applies a list for the current opening. A newer read suspends
// live asks until their device list is current.
func (self *NetworkMenuViewController) readListeners(opening *networkMenuOpening) {
	source := opening.sections.listeners
	generation := func() uint64 {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !opening.active() {
			return 0
		}
		opening.listenersReadGeneration += 1
		return opening.listenersReadGeneration
	}()
	if generation == 0 {
		return
	}
	go connect.HandleError(func() {
		if self.testingAfterListenersRead != nil {
			defer self.testingAfterListenersRead()
		}
		if !opening.active() {
			return
		}
		var list *networkMenuListenersJson
		listJson, err := source.List(networkMenuListOptionsJson)
		if err == nil {
			list, err = parseNetworkMenuListenersJson(listJson)
		}
		if err != nil && opening.ctx.Err() == nil {
			self.log.Infof("[nm]listeners read failed: %s", err)
		}
		state, groups, overflowCount, askSidecarIds := networkMenuListenersFrom(list, self.settings.ListenerEntryMaxCount)
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if !opening.active() || generation <= opening.listenersAppliedGeneration {
				return
			}
			if !opening.listenerAsksDone {
				if askSidecarIds == nil {
					// A read without live-ask authority ends the opening's remaining asks.
					opening.listenerAsksDone = true
					opening.listenerAskSidecarIds = nil
				} else if generation == opening.listenersReadGeneration {
					opening.listenerAskSidecarIds = askSidecarIds
					self.pruneSidecarAskTimesWithLock(opening.now())
				}
			}
			opening.listenersAppliedGeneration = generation
			self.listenersState = state
			self.listenerGroups = groups
			self.listenerOverflowCount = overflowCount
			self.changedWithLock()
		}()
	})
}

// Retains recent asks through list changes and across menu openings.
// Callers hold stateLock.
func (self *NetworkMenuViewController) pruneSidecarAskTimesWithLock(now time.Time) {
	for sidecarId, askTime := range self.sidecarAskTimes {
		if !now.Before(askTime.Add(self.settings.ListenersRefreshMinInterval)) {
			delete(self.sidecarAskTimes, sidecarId)
		}
	}
}

// Finishes this opening's live asks, taking remaining peers from the latest
// authorized list. A pending List pauses asks until its result applies.
func (self *NetworkMenuViewController) refreshListenerSidecars(opening *networkMenuOpening) []string {
	defer func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		opening.listenerAsksDone = true
		opening.listenerAskSidecarIds = nil
	}()
	var sidecarIds []string
	for len(sidecarIds) < self.settings.ListenersRefreshMaxCount {
		sidecarId, notify := self.nextListenerAsk(opening, sidecarIds)
		if notify != nil {
			select {
			case <-opening.ctx.Done():
				return sidecarIds
			case <-notify:
			}
			continue
		}
		if sidecarId == "" {
			break
		}
		sidecarIds = append(sidecarIds, sidecarId)
		if err := opening.sections.listeners.Refresh(sidecarId); err != nil && opening.ctx.Err() == nil {
			self.log.Infof("[nm]listeners ask %s failed: %s", sidecarId, err)
		}
	}
	return sidecarIds
}

// Reserves the next eligible peer or returns the notification for a pending
// list. The opening spends its budget only when a peer is reserved.
func (self *NetworkMenuViewController) nextListenerAsk(opening *networkMenuOpening, askedSidecarIds []string) (string, <-chan struct{}) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	now := opening.now()
	if !opening.activeAt(now) || opening.listenerAsksDone {
		return "", nil
	}
	if opening.listenersAppliedGeneration == 0 || opening.listenersAppliedGeneration != opening.listenersReadGeneration {
		return "", self.stateMonitor.NotifyChannel()
	}
	for _, sidecarId := range opening.listenerAskSidecarIds {
		if slices.Contains(askedSidecarIds, sidecarId) {
			continue
		}
		if askTime, ok := self.sidecarAskTimes[sidecarId]; ok &&
			now.Before(askTime.Add(self.settings.ListenersRefreshMinInterval)) {
			continue
		}
		self.sidecarAskTimes[sidecarId] = now
		return sidecarId, nil
	}
	return "", nil
}

func parseNetworkMenuListenersJson(listJson string) (*networkMenuListenersJson, error) {
	var response struct {
		List             networkMenuListenersJson  `json:",embed"`
		AdditionalFields map[string]jsontext.Value `json:",embed"`
	}
	// Preserve name matching for device and entry fields, including their
	// visibility flags. The envelope's tags require exact names.
	if err := jsonv2.Unmarshal([]byte(listJson), &response,
		jsonv2.MatchCaseInsensitiveNames(true), json.MatchCaseSensitiveDelimiter(true),
	); err != nil {
		return nil, errors.New("listeners list has malformed or ambiguous JSON")
	}
	// Other fields may extend the response, but case aliases for existing
	// names let a different decoder see a different version or authority.
	for name := range response.AdditionalFields {
		if strings.EqualFold(name, "v") || strings.EqualFold(name, "disclosure") ||
			strings.EqualFold(name, "lists") || strings.EqualFold(name, "devices") {
			return nil, errors.New("listeners list has a noncanonical field name")
		}
	}
	list := response.List
	if list.V != networkMenuListenersListVersion {
		return nil, fmt.Errorf("listeners list v %d is not %d", list.V, networkMenuListenersListVersion)
	}
	if list.Lists != networkMenuListsAll && list.Lists != networkMenuListsOwn {
		return nil, errors.New("listeners list has an invalid scope")
	}
	return &list, nil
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
// every device. An own list can supply live-ask candidates in the same order.
func networkMenuListenersFrom(
	list *networkMenuListenersJson,
	entryMaxCount int,
) (state string, groups []*NetworkMenuListenerGroup, overflowCount int, askSidecarIds []string) {
	groups = []*NetworkMenuListenerGroup{}
	if list == nil {
		state = NetworkMenuListenersFailed
		return
	}
	switch list.Disclosure {
	case networkMenuDisclosureRequired:
		state = NetworkMenuListenersReviewInApp
		return
	case networkMenuDisclosureAcknowledged, networkMenuDisclosureGrace:
		state = NetworkMenuListenersShown
	default:
		state = NetworkMenuListenersFailed
		return
	}
	if list.Lists == networkMenuListsOwn {
		// An authorized own list can have no eligible peers.
		askSidecarIds = []string{}
	}
	badgeOf := func(badge string) string {
		if slices.Contains(networkMenuListenerBadges, badge) {
			return badge
		}
		return NetworkMenuBadgeNone
	}
	listedCount := 0
	for _, device := range networkMenuListenersDevicesInOrder(list) {
		if askSidecarIds != nil && device.SidecarId != "" && device.Whose != networkMenuWhoseThisDevice && device.Online {
			askSidecarIds = append(askSidecarIds, device.SidecarId)
		}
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
			// The desktop's own published entries read "listed". This badge
			// belongs only to this device, with no reachability suffix.
			listed := group.ThisDevice && entry.Badge == networkMenuBadgeListed
			if !listed && entry.Badge != "" && badge == NetworkMenuBadgeNone {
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
