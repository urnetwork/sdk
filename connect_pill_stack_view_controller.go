//go:build !ios_extension && !sidecar_page

package sdk

// connect_pill_stack_view_controller.go -- the connect screen's pill stack
// (owner, 2026-12-21: "the pill stack should likely have its own view
// controller"; the design is mmm design/pro-quality-speed-pill.html). Every
// status pill of the connect screen sits in one stack in its top right corner:
// square corners, aligned right, one shared right edge. The controller decides
// which pills show, in which order, with which words, tag, icons and
// accessibility label, and owns the one action, the mode pill's switch between
// Auto and Speed with its toast. The apps draw the snapshot with their own
// strings for the keys (localizations) and their own icons for the icon ids.
//
// The pills, top to bottom (connectPillStack):
//   - mode: UR Pro only, and only while the connection mode (the profile's
//     window type) is Auto or Speed. Auto reads "Quality" with an "Auto" tag:
//     for a Pro member Auto uses Quality providers (the server's Quality pool
//     follows the plan), so a member who upgrades sees Auto change from Speed
//     providers to Quality ones. Speed reads "Speed". A tap switches Auto and
//     Speed (ToggleMode) and shows a short toast. Quality chosen in the
//     connect drawer, the Free plan and a plan not known yet show no pill.
//   - system stop: the platform stopped the VPN from outside the app
//     (SystemStopNoticeVisible).
//   - kill switch: the kill switch is on while disconnected
//     (KillSwitchNoticeVisible); a system stop hides it.
//   - post-quantum: post-quantum encryption is on and the connection is
//     connected.
//
// The mode pill is first, so the one pill that takes a tap keeps its place in
// the corner; the notices show only while disconnected and the post-quantum
// pill only while connected, so they never show together. The slow internet
// pill (apple/DELAY.md §5.2) keeps its own rule, which its Live Activity,
// notification and widget share; the apps draw it above the stack, on the
// same right edge.
//
// A host with no controller (the Windows and Linux connect pages, which keep
// no connect view controller while disconnected, and the web app) applies the
// same rule to what its connect page shows (ConnectPillStackFor), and switches
// the mode with ConnectPillNextWindowType and ConnectPillToastKeyFor.
//
// The controller follows the device's profile (the mode and post-quantum
// encryption) and the connect view controller it is opened with (the
// connection status and its two notices); the app tells it the plan
// (SetAccountPro) and its platform (SetPlatform). The mode switch does not
// write the profile: the app applies the window type ToggleMode returns
// through its connect drawer, which stays the profile's one writer. The pill
// shows the new mode from the tap, and follows each report of the device's
// profile after it (a remote device reports a write once the device process
// applied it). Listeners hear each
// change of the snapshot on the goroutine that made it, never with the
// controller's lock held. Safe for concurrent use.

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The values of ConnectPill.Kind, in stack order.
const (
	ConnectPillKindMode        string = "mode"
	ConnectPillKindSystemStop  string = "system_stop"
	ConnectPillKindKillSwitch  string = "kill_switch"
	ConnectPillKindPostQuantum string = "post_quantum"
)

// The values of ConnectPill.IconId and TrailingIconId: each app draws its own
// icon for each (the mock's gem, bolt, two arrows and lock).
const (
	ConnectPillIconNone        string = ""
	ConnectPillIconQuality     string = "quality"
	ConnectPillIconSpeed       string = "speed"
	ConnectPillIconSwap        string = "swap"
	ConnectPillIconPostQuantum string = "post_quantum"
)

// The values of ConnectPill.Tone: how the app draws the pill.
const (
	// the mode pill: the card fill, a hairline outline and the text colour,
	// at least 44 tall (a touch target); the icon in its mode's colour
	ConnectPillToneControl string = "control"
	// the post-quantum pill: the card fill, a hairline outline and the muted
	// text colour, smaller words, at least 32 tall
	ConnectPillToneStatus string = "status"
	// the kill switch and system stop notices: amber words in the notice box
	// with its amber outline, at least 30 tall
	ConnectPillToneNotice string = "notice"
)

// The localization keys the pills and the toast name (localizations keys/).
const (
	connectPillKeyQuality                 = "connect_pill_quality"
	connectPillKeySpeed                   = "connect_pill_speed"
	connectPillKeyAutoTag                 = "window_type_auto"
	connectPillKeyAutoAccessibility       = "connect_pill_auto_accessibility"
	connectPillKeySpeedAccessibility      = "connect_pill_speed_accessibility"
	connectPillKeyPostQuantum             = "connect_pill_post_quantum"
	connectPillKeyKillSwitch              = "kill_switch_notice"
	connectPillKeySystemStopAndroid       = "system_stop_notice"
	connectPillKeySystemStop              = "system_stop_notice_outside_app"
	connectPillKeySystemStopAccessibility = "system_stop_notice_outside_app_accessibility"
	connectPillKeyToastSpeed              = "connect_pill_toast_speed"
	connectPillKeyToastAuto               = "connect_pill_toast_auto"
)

// How long the mode switch's toast shows, in milliseconds (the mock's 3 s): a
// host with no controller times its toast with it.
const ConnectPillToastMillis int64 = 3000

// One pill of the stack, ready to draw. Immutable.
type ConnectPill struct {
	// a ConnectPillKind* value
	Kind string
	// the pill shows; a hidden pill keeps its place in the list
	Visible bool
	// the localization key of the pill's words
	LabelKey string
	// the localization key of the tag after the words ("Auto"), "" for none.
	// The tag is set off by a hairline on its left, in the muted colour
	TagKey string
	// the icon before the words, a ConnectPillIcon* value
	IconId string
	// the icon after the words and the tag, a ConnectPillIcon* value
	TrailingIconId string
	// the localization key of what a screen reader says for the whole pill,
	// which it reads as one element
	AccessibilityLabelKey string
	// a tap switches the mode (ToggleMode); the other pills are readouts
	Tappable bool
	// a ConnectPillTone* value
	Tone string
}

type ConnectPillList struct {
	exportedList[*ConnectPill]
}

func NewConnectPillList() *ConnectPillList {
	return &ConnectPillList{
		exportedList: *newExportedList[*ConnectPill](),
	}
}

// What a connect page shows, for a host with no controller
// (ConnectPillStackFor).
type ConnectPillStackState struct {
	// a SplitPlatform* value: the system stop notice names Android on android
	Platform string
	// the plan is UR Pro (SubscriptionProTracker.GetIsPro); false while the
	// plan is not known
	Pro bool
	// the profile's window type, a WindowType* value; "" is Auto
	WindowType string
	// the profile's post-quantum encryption
	PostQuantumEncryption bool
	// the connection status the page shows, a ConnectionStatus value
	ConnectionStatus string
	// the kill switch is on (route local off)
	KillSwitch bool
	// a system stop holds (VpnSystemStop.Stopped)
	SystemStopped bool
}

func NewConnectPillStackState() *ConnectPillStackState {
	return &ConnectPillStackState{
		ConnectionStatus: Disconnected,
	}
}

// The pills of a connect page that keeps no controller, in stack order, the
// hidden ones too: the rule of the controller's snapshot, with the kill switch
// and system stop notices by their own rules.
func ConnectPillStackFor(state *ConnectPillStackState) *ConnectPillList {
	if state == nil {
		state = NewConnectPillStackState()
	}
	pills := NewConnectPillList()
	pills.addAll(connectPillStack(connectPillStackInputs{
		platform:              state.Platform,
		pro:                   state.Pro,
		profileKnown:          true,
		windowType:            state.WindowType,
		postQuantumEncryption: state.PostQuantumEncryption,
		connected:             state.ConnectionStatus == Connected,
		systemStopNotice:      SystemStopNoticeVisible(state.SystemStopped, state.ConnectionStatus),
		killSwitchNotice:      KillSwitchNoticeVisible(state.KillSwitch && !state.SystemStopped, state.ConnectionStatus),
	})...)
	return pills
}

// The window type a tap on the mode pill switches to: Speed from Auto (or an
// unset window type), Auto from Speed. "" for Quality and anything else, where
// the pill does not show and nothing switches.
func ConnectPillNextWindowType(windowType string) string {
	switch windowType {
	case WindowTypeAuto, "":
		return WindowTypeSpeed
	case WindowTypeSpeed:
		return WindowTypeAuto
	default:
		return ""
	}
}

// The localization key of the toast after the mode switched to windowType: "Speed:
// connects to more providers for the fastest setup. Tap again for Auto." or
// "Auto: as a Pro member, Auto uses Quality providers." "" for any other
// window type.
func ConnectPillToastKeyFor(windowType string) string {
	switch windowType {
	case WindowTypeSpeed:
		return connectPillKeyToastSpeed
	case WindowTypeAuto, "":
		return connectPillKeyToastAuto
	default:
		return ""
	}
}

// The pill stack's inputs, each decided by its own rule.
type connectPillStackInputs struct {
	platform string
	pro      bool
	// the device's profile is known: until then neither the mode nor
	// post-quantum encryption is
	profileKnown          bool
	windowType            string
	postQuantumEncryption bool
	connected             bool
	systemStopNotice      bool
	killSwitchNotice      bool
}

// The stack in order, the hidden pills too.
func connectPillStack(inputs connectPillStackInputs) []*ConnectPill {
	mode := &ConnectPill{
		Kind:     ConnectPillKindMode,
		Tappable: true,
		Tone:     ConnectPillToneControl,
	}
	switch {
	case !inputs.pro || !inputs.profileKnown:
	case inputs.windowType == WindowTypeAuto || inputs.windowType == "":
		mode.Visible = true
		mode.LabelKey = connectPillKeyQuality
		mode.TagKey = connectPillKeyAutoTag
		mode.IconId = ConnectPillIconQuality
		mode.TrailingIconId = ConnectPillIconSwap
		mode.AccessibilityLabelKey = connectPillKeyAutoAccessibility
	case inputs.windowType == WindowTypeSpeed:
		mode.Visible = true
		mode.LabelKey = connectPillKeySpeed
		mode.IconId = ConnectPillIconSpeed
		mode.TrailingIconId = ConnectPillIconSwap
		mode.AccessibilityLabelKey = connectPillKeySpeedAccessibility
	}
	if !mode.Visible {
		// nothing to switch
		mode.Tappable = false
	}

	systemStop := &ConnectPill{
		Kind:                  ConnectPillKindSystemStop,
		Visible:               inputs.systemStopNotice,
		LabelKey:              connectPillKeySystemStop,
		AccessibilityLabelKey: connectPillKeySystemStopAccessibility,
		Tone:                  ConnectPillToneNotice,
	}
	if inputs.platform == SplitPlatformAndroid {
		// Android names itself as what stopped the VPN
		systemStop.LabelKey = connectPillKeySystemStopAndroid
		systemStop.AccessibilityLabelKey = connectPillKeySystemStopAndroid
	}

	killSwitch := &ConnectPill{
		Kind:                  ConnectPillKindKillSwitch,
		Visible:               inputs.killSwitchNotice && !inputs.systemStopNotice,
		LabelKey:              connectPillKeyKillSwitch,
		AccessibilityLabelKey: connectPillKeyKillSwitch,
		Tone:                  ConnectPillToneNotice,
	}

	postQuantum := &ConnectPill{
		Kind:                  ConnectPillKindPostQuantum,
		Visible:               inputs.profileKnown && inputs.postQuantumEncryption && inputs.connected,
		LabelKey:              connectPillKeyPostQuantum,
		IconId:                ConnectPillIconPostQuantum,
		AccessibilityLabelKey: connectPillKeyPostQuantum,
		Tone:                  ConnectPillToneStatus,
	}

	return []*ConnectPill{mode, systemStop, killSwitch, postQuantum}
}

// One readout of the pill stack.
type ConnectPillStackSnapshot struct {
	// a later one for each change (CODESTYLE, SDK)
	Version int64
	// every pill in stack order, the hidden ones too
	Pills *ConnectPillList
	// the toast to show now, as a localization key; "" for none. The
	// controller clears it once ToastMillis have passed
	ToastKey string
	// a new one for each toast, so a second tap that shows the same words
	// shows them again
	ToastId int64
	// how long a toast shows
	ToastMillis int64
}

// Hears each change of the snapshot.
type ConnectPillStackListener interface {
	ConnectPillStackChanged(snapshot *ConnectPillStackSnapshot)
}

// The controller's tunables.
type connectPillStackSettings struct {
	ToastTimeout time.Duration
	// runs f once after d, and returns a stop that reports whether it stopped
	// f from running (time.AfterFunc; a manual one in tests)
	afterFunc func(d time.Duration, f func()) func() bool
}

func defaultConnectPillStackSettings() *connectPillStackSettings {
	return &connectPillStackSettings{
		ToastTimeout: time.Duration(ConnectPillToastMillis) * time.Millisecond,
		afterFunc: func(d time.Duration, f func()) func() bool {
			return time.AfterFunc(d, f).Stop
		},
	}
}

type ConnectPillStackViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device
	// the connect screen's controller, nil for none
	connectViewController *ConnectViewController
	settings              *connectPillStackSettings

	subsLock sync.Mutex
	closed   bool
	subs     []Sub

	stateLock sync.Mutex
	inputs    connectPillStackInputs
	// a profile the listener heard is never replaced by a read made before it,
	// nor a connect status by an earlier read's
	profileRead  openingRead
	connectReads numberedReads
	// Immutable test hook, called between a connect read and its use.
	testingConnectRead func()
	toastKey           string
	toastId            int64
	stopToast          func() bool
	snapshot           *ConnectPillStackSnapshot
	versions           snapshotVersions

	listeners *connect.CallbackList[ConnectPillStackListener]
}

func newConnectPillStackViewController(
	ctx context.Context,
	device Device,
	connectViewController *ConnectViewController,
) *ConnectPillStackViewController {
	return newConnectPillStackViewControllerWithSettings(ctx, device, connectViewController, defaultConnectPillStackSettings())
}

func newConnectPillStackViewControllerWithSettings(
	ctx context.Context,
	device Device,
	connectViewController *ConnectViewController,
	settings *connectPillStackSettings,
) *ConnectPillStackViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &ConnectPillStackViewController{
		ctx:                   cancelCtx,
		cancel:                cancel,
		device:                device,
		connectViewController: connectViewController,
		settings:              settings,
		listeners:             connect.NewCallbackList[ConnectPillStackListener](),
	}
	func() {
		vc.stateLock.Lock()
		defer vc.stateLock.Unlock()
		vc.snapshot = vc.snapshotWithLock()
	}()

	if device != nil {
		vc.keep(device.AddPerformanceProfileChangeListener(&connectPillStackPerformanceProfileListener{vc: vc}))
		// a remote device answers its profile from what it holds, with no call
		// to the device process; not known yet shows neither profile pill
		if holder, ok := device.(performanceProfileHolder); ok {
			if performanceProfile, known := holder.knownPerformanceProfile(); known {
				vc.setPerformanceProfile(performanceProfile, false)
			}
		}
	}
	if connectViewController != nil {
		vc.keep(connectViewController.AddConnectionStatusListener(&connectPillStackConnectListener{vc: vc}))
		vc.keep(connectViewController.AddKillSwitchNoticeListener(&connectPillStackConnectListener{vc: vc}))
		vc.keep(connectViewController.AddSystemStopNoticeListener(&connectPillStackConnectListener{vc: vc}))
		vc.connectChanged()
	}
	return vc
}

// Keeps the stack with the device's profile.
type connectPillStackPerformanceProfileListener struct {
	vc *ConnectPillStackViewController
}

func (self *connectPillStackPerformanceProfileListener) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	self.vc.setPerformanceProfile(performanceProfile, true)
}

// Keeps the stack with the connect view controller's status and notices.
type connectPillStackConnectListener struct {
	vc *ConnectPillStackViewController
}

func (self *connectPillStackConnectListener) ConnectionStatusChanged() {
	self.vc.connectChanged()
}

func (self *connectPillStackConnectListener) KillSwitchNoticeChanged() {
	self.vc.connectChanged()
}

func (self *connectPillStackConnectListener) SystemStopNoticeChanged() {
	self.vc.connectChanged()
}

func (self *ConnectPillStackViewController) Start() {}

func (self *ConnectPillStackViewController) Stop() {}

func (self *ConnectPillStackViewController) Close() {
	self.cancel()
	subs := func() []Sub {
		self.subsLock.Lock()
		defer self.subsLock.Unlock()
		self.closed = true
		subs := self.subs
		self.subs = nil
		return subs
	}()
	for _, sub := range subs {
		sub.Close()
	}
	stopToast := func() func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		stopToast := self.stopToast
		self.stopToast = nil
		return stopToast
	}()
	if stopToast != nil {
		stopToast()
	}
}

// Keeps a subscription for Close, or ends it at once once the controller
// closed.
func (self *ConnectPillStackViewController) keep(sub Sub) {
	kept := func() bool {
		self.subsLock.Lock()
		defer self.subsLock.Unlock()
		if self.closed {
			return false
		}
		self.subs = append(self.subs, sub)
		return true
	}()
	if !kept {
		sub.Close()
	}
}

func (self *ConnectPillStackViewController) AddListener(listener ConnectPillStackListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Takes only the controller's own lock, never a device call, so an app reads
// it on its main thread.
func (self *ConnectPillStackViewController) GetSnapshot() *ConnectPillStackSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshot
}

// The plan is UR Pro, as the app decides it (SubscriptionProTracker.GetIsPro),
// at each change. False, the plan Free or not known yet, shows no mode pill.
func (self *ConnectPillStackViewController) SetAccountPro(pro bool) {
	self.update(func() {
		self.inputs.pro = pro
	})
}

// The app's platform, a SplitPlatform* value: the system stop notice names
// Android on android.
func (self *ConnectPillStackViewController) SetPlatform(platform string) {
	self.update(func() {
		self.inputs.platform = platform
	})
}

// A tap on the mode pill: shows the toast for the mode it switches to, and
// returns that window type (WindowTypeSpeed from Auto, WindowTypeAuto from
// Speed), which the app applies through its connect drawer, as a choice there
// would be (the profile's one writer). "" while the mode pill does not show:
// nothing switches and no toast shows. The pill shows the new mode at once, so
// a second tap before the device reports the app's write switches back; the
// device's next report of its profile replaces it.
func (self *ConnectPillStackViewController) ToggleMode() string {
	var windowType string
	var stopToast func() bool
	var toastId int64
	self.update(func() {
		modeVisible := false
		for _, pill := range connectPillStack(self.inputs) {
			if pill.Kind == ConnectPillKindMode {
				modeVisible = pill.Visible
			}
		}
		if !modeVisible {
			return
		}
		windowType = ConnectPillNextWindowType(self.inputs.windowType)
		self.inputs.windowType = windowType
		self.toastId += 1
		self.toastKey = ConnectPillToastKeyFor(windowType)
		stopToast = self.stopToast
		self.stopToast = nil
		toastId = self.toastId
	})
	if windowType == "" {
		return ""
	}
	if stopToast != nil {
		stopToast()
	}
	stop := self.settings.afterFunc(self.settings.ToastTimeout, func() {
		self.toastEnded(toastId)
	})
	keep := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.toastId != toastId || self.ctx.Err() != nil {
			return false
		}
		self.stopToast = stop
		return true
	}()
	if !keep {
		stop()
	}
	return windowType
}

// Hides the toast toastId, unless a later tap showed another.
func (self *ConnectPillStackViewController) toastEnded(toastId int64) {
	self.update(func() {
		if self.toastId != toastId {
			return
		}
		self.toastKey = ""
		self.stopToast = nil
	})
}

// Takes the device's profile. A read the controller made before a listener
// call landed never replaces the listener's newer value. No profile is the
// device's: auto, without post-quantum encryption.
func (self *ConnectPillStackViewController) setPerformanceProfile(performanceProfile *PerformanceProfile, fromListener bool) {
	self.update(func() {
		if !self.profileRead.applies(fromListener) {
			return
		}
		self.inputs.profileKnown = true
		if performanceProfile == nil {
			self.inputs.windowType = WindowTypeAuto
			self.inputs.postQuantumEncryption = false
		} else {
			self.inputs.windowType = performanceProfile.WindowType
			self.inputs.postQuantumEncryption = performanceProfile.PostQuantumEncryption
		}
	})
}

// Reads the connect view controller's status and notices, each by its own
// rule (KillSwitchNoticeVisible, SystemStopNoticeVisible), outside this
// controller's lock.
func (self *ConnectPillStackViewController) connectChanged() {
	read := func() uint64 {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.connectReads.begin()
	}()
	connected := self.connectViewController.GetConnectionStatus() == Connected
	systemStopNotice := self.connectViewController.GetSystemStopNoticeVisible()
	killSwitchNotice := self.connectViewController.GetKillSwitchNoticeVisible()
	if self.testingConnectRead != nil {
		self.testingConnectRead()
	}
	self.update(func() {
		// two callbacks can read at once; the later read's answers stay
		if !self.connectReads.stores(read) {
			return
		}
		self.inputs.connected = connected
		self.inputs.systemStopNotice = systemStopNotice
		self.inputs.killSwitchNotice = killSwitchNotice
	})
}

// Applies a change and notifies the listeners when the snapshot changed.
func (self *ConnectPillStackViewController) update(change func()) {
	var snapshot *ConnectPillStackSnapshot
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		change()
		next := self.snapshotWithLock()
		if self.snapshot != nil && self.snapshot.Version == next.Version {
			return
		}
		self.snapshot = next
		snapshot = next
	}()
	if snapshot != nil {
		for _, listener := range self.listeners.Get() {
			connect.HandleError(func() {
				listener.ConnectPillStackChanged(snapshot)
			})
		}
	}
}

// The snapshot with its version. The caller holds stateLock.
func (self *ConnectPillStackViewController) snapshotWithLock() *ConnectPillStackSnapshot {
	pills := NewConnectPillList()
	pills.addAll(connectPillStack(self.inputs)...)
	snapshot := &ConnectPillStackSnapshot{
		Pills:       pills,
		ToastKey:    self.toastKey,
		ToastId:     self.toastId,
		ToastMillis: self.settings.ToastTimeout.Milliseconds(),
	}
	snapshot.Version = self.versions.of(snapshot)
	return snapshot
}
