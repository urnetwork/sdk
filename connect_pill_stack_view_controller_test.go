//go:build !ios_extension

package sdk

// The connect screen's pill stack (connect_pill_stack_view_controller.go): the
// rule of which pills show and in which order, with which words, for a host
// with no controller (ConnectPillStackFor) and through the controller over a
// real device and connect view controller; the mode switch and its toast, with
// a manual timer in place of time.AfterFunc.

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// The pill of a kind in a list, nil when it has none.
func testingConnectPill(pills *ConnectPillList, kind string) *ConnectPill {
	for _, pill := range pills.getAll() {
		if pill.Kind == kind {
			return pill
		}
	}
	return nil
}

// The kinds that show, in order.
func testingVisibleConnectPillKinds(pills *ConnectPillList) []string {
	kinds := []string{}
	for _, pill := range pills.getAll() {
		if pill.Visible {
			kinds = append(kinds, pill.Kind)
		}
	}
	return kinds
}

// The mode pill shows for UR Pro only, and only while the mode is Auto (or
// unset) or Speed: Quality chosen in the drawer, the Free plan and a plan not
// known yet (Pro false) show none.
func TestConnectPillStackModePillShowsOnlyForProInAutoOrSpeed(t *testing.T) {
	cases := []struct {
		pro        bool
		windowType string
		visible    bool
	}{
		{true, WindowTypeAuto, true},
		{true, "", true},
		{true, WindowTypeSpeed, true},
		{true, WindowTypeQuality, false},
		// a window type this build does not know
		{true, "turbo", false},
		{false, WindowTypeAuto, false},
		{false, "", false},
		{false, WindowTypeSpeed, false},
		{false, WindowTypeQuality, false},
	}
	for _, c := range cases {
		for _, status := range []string{Disconnected, Connecting, Connected} {
			state := NewConnectPillStackState()
			state.Pro = c.pro
			state.WindowType = c.windowType
			state.ConnectionStatus = status
			mode := testingConnectPill(ConnectPillStackFor(state), ConnectPillKindMode)
			if mode == nil {
				t.Fatalf("pro %t, %q, %s: no mode pill in the list", c.pro, c.windowType, status)
			}
			if mode.Visible != c.visible || mode.Tappable != c.visible {
				t.Errorf("pro %t, %q, %s: visible %t tappable %t, want %t", c.pro, c.windowType, status, mode.Visible, mode.Tappable, c.visible)
			}
		}
	}
}

// Auto reads "Quality" with the "Auto" tag, the quality icon and the switch
// icon; Speed reads "Speed" with no tag; each with the mock's accessibility
// label, as a control.
func TestConnectPillStackModePillWords(t *testing.T) {
	state := NewConnectPillStackState()
	state.Pro = true
	state.WindowType = WindowTypeAuto
	auto := testingConnectPill(ConnectPillStackFor(state), ConnectPillKindMode)
	want := ConnectPill{
		Kind:                  ConnectPillKindMode,
		Visible:               true,
		LabelKey:              "connect_pill_quality",
		TagKey:                "window_type_auto",
		IconId:                ConnectPillIconQuality,
		TrailingIconId:        ConnectPillIconSwap,
		AccessibilityLabelKey: "connect_pill_auto_accessibility",
		Tappable:              true,
		Tone:                  ConnectPillToneControl,
	}
	if *auto != want {
		t.Errorf("auto pill %+v, want %+v", *auto, want)
	}

	state.WindowType = WindowTypeSpeed
	speed := testingConnectPill(ConnectPillStackFor(state), ConnectPillKindMode)
	want = ConnectPill{
		Kind:                  ConnectPillKindMode,
		Visible:               true,
		LabelKey:              "connect_pill_speed",
		IconId:                ConnectPillIconSpeed,
		TrailingIconId:        ConnectPillIconSwap,
		AccessibilityLabelKey: "connect_pill_speed_accessibility",
		Tappable:              true,
		Tone:                  ConnectPillToneControl,
	}
	if *speed != want {
		t.Errorf("speed pill %+v, want %+v", *speed, want)
	}
}

// Every list holds the four pills in stack order, the hidden ones too: the
// mode pill first, then the system stop and kill switch notices, then
// post-quantum.
func TestConnectPillStackOrder(t *testing.T) {
	want := []string{ConnectPillKindMode, ConnectPillKindSystemStop, ConnectPillKindKillSwitch, ConnectPillKindPostQuantum}
	for _, status := range []string{Disconnected, Connecting, DestinationSet, Connected, ConnectFailed} {
		for _, pro := range []bool{false, true} {
			state := NewConnectPillStackState()
			state.Pro = pro
			state.ConnectionStatus = status
			state.KillSwitch = true
			state.PostQuantumEncryption = true
			kinds := []string{}
			for _, pill := range ConnectPillStackFor(state).getAll() {
				kinds = append(kinds, pill.Kind)
			}
			if !slices.Equal(kinds, want) {
				t.Errorf("pro %t, %s: kinds %v, want %v", pro, status, kinds, want)
			}
		}
	}

	// connected Pro in Auto: the mock's stack
	state := NewConnectPillStackState()
	state.Pro = true
	state.PostQuantumEncryption = true
	state.KillSwitch = true
	state.ConnectionStatus = Connected
	if kinds := testingVisibleConnectPillKinds(ConnectPillStackFor(state)); !slices.Equal(kinds, []string{ConnectPillKindMode, ConnectPillKindPostQuantum}) {
		t.Errorf("connected: %v, want mode then post-quantum", kinds)
	}
	// disconnected with the kill switch on: the mode pill keeps the corner
	state.ConnectionStatus = Disconnected
	if kinds := testingVisibleConnectPillKinds(ConnectPillStackFor(state)); !slices.Equal(kinds, []string{ConnectPillKindMode, ConnectPillKindKillSwitch}) {
		t.Errorf("disconnected with the kill switch: %v, want mode then kill switch", kinds)
	}
	// a system stop takes the kill switch notice's place
	state.SystemStopped = true
	if kinds := testingVisibleConnectPillKinds(ConnectPillStackFor(state)); !slices.Equal(kinds, []string{ConnectPillKindMode, ConnectPillKindSystemStop}) {
		t.Errorf("system stop: %v, want mode then system stop", kinds)
	}
}

// The notices follow their own rules (KillSwitchNoticeVisible,
// SystemStopNoticeVisible), and the system stop notice names Android on
// android only.
func TestConnectPillStackNoticesFollowTheirRules(t *testing.T) {
	statuses := []string{Disconnected, Connecting, DestinationSet, Connected, ConnectFailed, "", "RPC_ONLY"}
	for _, status := range statuses {
		for _, killSwitch := range []bool{false, true} {
			for _, systemStopped := range []bool{false, true} {
				state := NewConnectPillStackState()
				state.ConnectionStatus = status
				state.KillSwitch = killSwitch
				state.SystemStopped = systemStopped
				pills := ConnectPillStackFor(state)
				wantSystemStop := SystemStopNoticeVisible(systemStopped, status)
				wantKillSwitch := KillSwitchNoticeVisible(killSwitch && !systemStopped, status)
				if got := testingConnectPill(pills, ConnectPillKindSystemStop).Visible; got != wantSystemStop {
					t.Errorf("%q kill switch %t stopped %t: system stop %t, want %t", status, killSwitch, systemStopped, got, wantSystemStop)
				}
				if got := testingConnectPill(pills, ConnectPillKindKillSwitch).Visible; got != wantKillSwitch {
					t.Errorf("%q kill switch %t stopped %t: kill switch %t, want %t", status, killSwitch, systemStopped, got, wantKillSwitch)
				}
			}
		}
	}

	state := NewConnectPillStackState()
	state.SystemStopped = true
	for _, platform := range []string{SplitPlatformIos, SplitPlatformMacos, SplitPlatformWindows, SplitPlatformLinux, ""} {
		state.Platform = platform
		systemStop := testingConnectPill(ConnectPillStackFor(state), ConnectPillKindSystemStop)
		if systemStop.LabelKey != "system_stop_notice_outside_app" ||
			systemStop.AccessibilityLabelKey != "system_stop_notice_outside_app_accessibility" ||
			systemStop.Tone != ConnectPillToneNotice {
			t.Errorf("%q: system stop %+v", platform, *systemStop)
		}
	}
	state.Platform = SplitPlatformAndroid
	systemStop := testingConnectPill(ConnectPillStackFor(state), ConnectPillKindSystemStop)
	if systemStop.LabelKey != "system_stop_notice" || systemStop.AccessibilityLabelKey != "system_stop_notice" {
		t.Errorf("android: system stop %+v", *systemStop)
	}
	state.SystemStopped = false
	state.KillSwitch = true
	killSwitch := testingConnectPill(ConnectPillStackFor(state), ConnectPillKindKillSwitch)
	if killSwitch.LabelKey != "kill_switch_notice" || killSwitch.Tone != ConnectPillToneNotice || killSwitch.Tappable {
		t.Errorf("kill switch %+v", *killSwitch)
	}
}

// The post-quantum pill shows while post-quantum encryption is on and the
// connection is connected, on every plan.
func TestConnectPillStackPostQuantumOnlyWhileConnected(t *testing.T) {
	for _, status := range []string{Disconnected, Connecting, DestinationSet, Connected, ConnectFailed} {
		for _, postQuantumEncryption := range []bool{false, true} {
			for _, pro := range []bool{false, true} {
				state := NewConnectPillStackState()
				state.Pro = pro
				state.ConnectionStatus = status
				state.PostQuantumEncryption = postQuantumEncryption
				postQuantum := testingConnectPill(ConnectPillStackFor(state), ConnectPillKindPostQuantum)
				want := postQuantumEncryption && status == Connected
				if postQuantum.Visible != want {
					t.Errorf("%s pq %t pro %t: visible %t, want %t", status, postQuantumEncryption, pro, postQuantum.Visible, want)
				}
				if postQuantum.LabelKey != "connect_pill_post_quantum" || postQuantum.IconId != ConnectPillIconPostQuantum ||
					postQuantum.Tone != ConnectPillToneStatus || postQuantum.Tappable {
					t.Errorf("post-quantum pill %+v", *postQuantum)
				}
			}
		}
	}
}

// A tap switches Auto (or unset) to Speed and Speed to Auto, each with its
// toast; Quality switches nothing.
func TestConnectPillNextWindowTypeAndToast(t *testing.T) {
	cases := []struct {
		windowType string
		next       string
		toastKey   string
	}{
		{WindowTypeAuto, WindowTypeSpeed, "connect_pill_toast_speed"},
		{"", WindowTypeSpeed, "connect_pill_toast_speed"},
		{WindowTypeSpeed, WindowTypeAuto, "connect_pill_toast_auto"},
		{WindowTypeQuality, "", ""},
		{"turbo", "", ""},
	}
	for _, c := range cases {
		next := ConnectPillNextWindowType(c.windowType)
		if next != c.next {
			t.Errorf("%q: next %q, want %q", c.windowType, next, c.next)
		}
		if next == "" {
			continue
		}
		if toastKey := ConnectPillToastKeyFor(next); toastKey != c.toastKey {
			t.Errorf("%q: toast %q, want %q", c.windowType, toastKey, c.toastKey)
		}
	}
	if toastKey := ConnectPillToastKeyFor(WindowTypeQuality); toastKey != "" {
		t.Errorf("quality: toast %q, want none", toastKey)
	}
	if ConnectPillToastMillis != 3000 {
		t.Errorf("toast %d ms, want the mock's 3000", ConnectPillToastMillis)
	}
}

// A manual timer for the toast: each scheduled run waits until the test fires
// it.
type testingConnectPillTimers struct {
	stateLock sync.Mutex
	timers    []*testingConnectPillTimer
}

type testingConnectPillTimer struct {
	timeout time.Duration
	run     func()
	stopped bool
	fired   bool
}

func (self *testingConnectPillTimers) afterFunc(d time.Duration, f func()) func() bool {
	timer := &testingConnectPillTimer{timeout: d, run: f}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.timers = append(self.timers, timer)
	return func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		stopped := !timer.stopped && !timer.fired
		timer.stopped = true
		return stopped
	}
}

// Fires timer i unless it was stopped; reports whether it ran.
func (self *testingConnectPillTimers) fire(i int) bool {
	timer := func() *testingConnectPillTimer {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		timer := self.timers[i]
		if timer.stopped || timer.fired {
			return nil
		}
		timer.fired = true
		return timer
	}()
	if timer == nil {
		return false
	}
	timer.run()
	return true
}

func (self *testingConnectPillTimers) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.timers)
}

// Collects the snapshots the controller notifies.
type testingConnectPillStackListener struct {
	stateLock sync.Mutex
	snapshots []*ConnectPillStackSnapshot
}

func (self *testingConnectPillStackListener) ConnectPillStackChanged(snapshot *ConnectPillStackSnapshot) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.snapshots = append(self.snapshots, snapshot)
}

func (self *testingConnectPillStackListener) take() []*ConnectPillStackSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	snapshots := self.snapshots
	self.snapshots = nil
	return snapshots
}

// A pill stack controller over a real preference test device and its connect
// view controller, with a manual toast timer.
func newTestingConnectPillStack(t *testing.T) (*DeviceLocal, *ConnectViewController, *ConnectPillStackViewController, *testingConnectPillTimers, *testingConnectPillStackListener) {
	t.Helper()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	// the kill switch off to start; each test turns it on as it needs
	device.SetRouteLocal(true)
	connectViewController := testingPreferenceController(t, device)
	timers := &testingConnectPillTimers{}
	settings := defaultConnectPillStackSettings()
	settings.afterFunc = timers.afterFunc
	vc := newConnectPillStackViewControllerWithSettings(device.Ctx(), device, connectViewController, settings)
	t.Cleanup(vc.Close)
	listener := &testingConnectPillStackListener{}
	sub := vc.AddListener(listener)
	t.Cleanup(sub.Close)
	return device, connectViewController, vc, timers, listener
}

func testingProfileWithWindowType(windowType string, postQuantumEncryption bool) *PerformanceProfile {
	profile := buildPerformanceProfile(windowType, false, false, postQuantumEncryption,
		advancedProviderSettings{}, defaultAdvancedProviderSettingsSettings())
	return profile
}

// The controller follows the device's profile and the plan the app gives it:
// the mode pill shows for Pro in Auto and Speed, and goes away in Quality and
// on the Free plan, each change notified once with a later version.
func TestConnectPillStackViewControllerFollowsTheProfileAndPlan(t *testing.T) {
	device, _, vc, _, listener := newTestingConnectPillStack(t)

	// the device's default profile is Auto, but the plan is not known yet
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); mode.Visible {
		t.Fatal("the plan not known: a mode pill")
	}
	version := vc.GetSnapshot().Version

	vc.SetAccountPro(true)
	snapshot := vc.GetSnapshot()
	if mode := testingConnectPill(snapshot.Pills, ConnectPillKindMode); !mode.Visible || mode.LabelKey != "connect_pill_quality" {
		t.Fatalf("Pro in Auto: mode pill %+v", *mode)
	}
	if snapshot.Version <= version {
		t.Fatalf("version %d after %d", snapshot.Version, version)
	}
	if notified := listener.take(); len(notified) != 1 || notified[0] != snapshot {
		t.Fatalf("Pro: %d notifications, want 1 with the snapshot", len(notified))
	}

	device.SetPerformanceProfile(testingProfileWithWindowType(WindowTypeSpeed, true))
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); !mode.Visible || mode.LabelKey != "connect_pill_speed" {
		t.Fatalf("Pro in Speed: mode pill %+v", *mode)
	}

	device.SetPerformanceProfile(testingProfileWithWindowType(WindowTypeQuality, true))
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); mode.Visible {
		t.Fatal("Pro with Quality chosen: a mode pill")
	}

	device.SetPerformanceProfile(testingProfileWithWindowType(WindowTypeAuto, true))
	vc.SetAccountPro(false)
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); mode.Visible {
		t.Fatal("Free in Auto: a mode pill")
	}
	listener.take()

	// the same plan again changes nothing
	vc.SetAccountPro(false)
	if notified := listener.take(); len(notified) != 0 {
		t.Fatalf("the same plan again: %d notifications, want 0", len(notified))
	}
}

// A tap in Auto returns Speed for the app to apply and shows the Speed toast
// for the toast's time; once the device has Speed, a tap returns Auto with the
// Auto toast. A tap with no mode pill returns nothing and shows no toast.
func TestConnectPillStackViewControllerToggleShowsTheToast(t *testing.T) {
	device, _, vc, timers, _ := newTestingConnectPillStack(t)

	if windowType := vc.ToggleMode(); windowType != "" {
		t.Fatalf("no mode pill (plan not known): toggled to %q", windowType)
	}
	if snapshot := vc.GetSnapshot(); snapshot.ToastKey != "" || snapshot.ToastId != 0 || timers.count() != 0 {
		t.Fatalf("no mode pill: toast %q id %d, %d timers", snapshot.ToastKey, snapshot.ToastId, timers.count())
	}

	vc.SetAccountPro(true)
	windowType := vc.ToggleMode()
	if windowType != WindowTypeSpeed {
		t.Fatalf("Auto: toggled to %q, want speed", windowType)
	}
	snapshot := vc.GetSnapshot()
	if snapshot.ToastKey != "connect_pill_toast_speed" || snapshot.ToastId != 1 || snapshot.ToastMillis != 3000 {
		t.Fatalf("after the tap: toast %q id %d %d ms", snapshot.ToastKey, snapshot.ToastId, snapshot.ToastMillis)
	}
	if timers.count() != 1 || timers.timers[0].timeout != 3*time.Second {
		t.Fatalf("%d toast timers, want one of 3 s", timers.count())
	}
	// the controller does not write the profile: the app applies the choice.
	// The pill shows it from the tap
	if profile := device.GetPerformanceProfile(); profile.WindowType != WindowTypeAuto {
		t.Fatalf("the tap wrote window type %q", profile.WindowType)
	}
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); mode.LabelKey != "connect_pill_speed" {
		t.Fatalf("after the tap: mode pill %+v", *mode)
	}
	device.SetPerformanceProfile(testingProfileWithWindowType(windowType, true))
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); mode.LabelKey != "connect_pill_speed" {
		t.Fatalf("the device in Speed: mode pill %+v", *mode)
	}

	if !timers.fire(0) {
		t.Fatal("the toast timer did not run")
	}
	if snapshot := vc.GetSnapshot(); snapshot.ToastKey != "" || snapshot.ToastId != 1 {
		t.Fatalf("after the toast's time: toast %q id %d", snapshot.ToastKey, snapshot.ToastId)
	}

	windowType = vc.ToggleMode()
	if windowType != WindowTypeAuto {
		t.Fatalf("Speed: toggled to %q, want auto", windowType)
	}
	if snapshot := vc.GetSnapshot(); snapshot.ToastKey != "connect_pill_toast_auto" || snapshot.ToastId != 2 {
		t.Fatalf("after the second tap: toast %q id %d", snapshot.ToastKey, snapshot.ToastId)
	}

	device.SetPerformanceProfile(testingProfileWithWindowType(WindowTypeQuality, true))
	if windowType := vc.ToggleMode(); windowType != "" {
		t.Fatalf("Quality: toggled to %q", windowType)
	}
	if snapshot := vc.GetSnapshot(); snapshot.ToastId != 2 {
		t.Fatalf("Quality: toast id %d, want 2", snapshot.ToastId)
	}
}

// A second tap while the first toast shows ends the first toast's timer, so
// the first toast's time never hides the second toast early.
func TestConnectPillStackViewControllerEarlierToastNeverHidesALaterOne(t *testing.T) {
	device, _, vc, timers, _ := newTestingConnectPillStack(t)
	vc.SetAccountPro(true)

	if windowType := vc.ToggleMode(); windowType != WindowTypeSpeed {
		t.Fatalf("toggled to %q", windowType)
	}
	device.SetPerformanceProfile(testingProfileWithWindowType(WindowTypeSpeed, true))
	if windowType := vc.ToggleMode(); windowType != WindowTypeAuto {
		t.Fatalf("toggled to %q", windowType)
	}
	if timers.count() != 2 {
		t.Fatalf("%d timers, want 2", timers.count())
	}
	if timers.fire(0) {
		t.Fatal("the first toast's timer ran after the second tap")
	}
	// a late run of the first toast's end (stopped too late) changes nothing
	vc.toastEnded(1)
	if snapshot := vc.GetSnapshot(); snapshot.ToastKey != "connect_pill_toast_auto" || snapshot.ToastId != 2 {
		t.Fatalf("after the first toast's time: toast %q id %d", snapshot.ToastKey, snapshot.ToastId)
	}
	if !timers.fire(1) {
		t.Fatal("the second toast's timer did not run")
	}
	if snapshot := vc.GetSnapshot(); snapshot.ToastKey != "" {
		t.Fatalf("after the second toast's time: toast %q", snapshot.ToastKey)
	}
}

// The notices follow the connect view controller: the kill switch notice
// while the kill switch is on and nothing is connected, the system stop
// notice in its place after a system stop; the post-quantum pill while
// connected.
func TestConnectPillStackViewControllerFollowsTheConnectScreen(t *testing.T) {
	device, connectViewController, vc, _, listener := newTestingConnectPillStack(t)
	vc.SetAccountPro(true)
	vc.SetPlatform(SplitPlatformIos)
	if kinds := testingVisibleConnectPillKinds(vc.GetSnapshot().Pills); !slices.Equal(kinds, []string{ConnectPillKindMode}) {
		t.Fatalf("disconnected, kill switch off: %v", kinds)
	}
	listener.take()

	device.SetRouteLocal(false)
	if kinds := testingVisibleConnectPillKinds(vc.GetSnapshot().Pills); !slices.Equal(kinds, []string{ConnectPillKindMode, ConnectPillKindKillSwitch}) {
		t.Fatalf("kill switch on while disconnected: %v", kinds)
	}
	if notified := listener.take(); len(notified) == 0 {
		t.Fatal("kill switch on: no notification")
	}

	connectViewController.SetVpnSystemStopped(true)
	pills := vc.GetSnapshot().Pills
	if kinds := testingVisibleConnectPillKinds(pills); !slices.Equal(kinds, []string{ConnectPillKindMode, ConnectPillKindSystemStop}) {
		t.Fatalf("system stop: %v", kinds)
	}
	if label := testingConnectPill(pills, ConnectPillKindSystemStop).LabelKey; label != "system_stop_notice_outside_app" {
		t.Fatalf("ios system stop label %q", label)
	}
	vc.SetPlatform(SplitPlatformAndroid)
	if label := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindSystemStop).LabelKey; label != "system_stop_notice" {
		t.Fatalf("android system stop label %q", label)
	}
	connectViewController.SetVpnSystemStopped(false)

	// connected, with post-quantum encryption on (the default profile)
	connectViewController.setConnectionStatus(Connected)
	if kinds := testingVisibleConnectPillKinds(vc.GetSnapshot().Pills); !slices.Equal(kinds, []string{ConnectPillKindMode, ConnectPillKindPostQuantum}) {
		t.Fatalf("connected: %v", kinds)
	}
	device.SetPerformanceProfile(testingProfileWithWindowType(WindowTypeAuto, false))
	if kinds := testingVisibleConnectPillKinds(vc.GetSnapshot().Pills); !slices.Equal(kinds, []string{ConnectPillKindMode}) {
		t.Fatalf("connected, post-quantum off: %v", kinds)
	}
}

// The manager opens and closes the controller like every other, and a
// closed controller hears no more changes.
func TestCloseConcreteConnectPillStackViewControllerReleasesOwnership(t *testing.T) {
	device := newViewControllerCloseTestDevice(t)
	connectViewController := device.OpenConnectViewController()
	device.CloseConnectPillStackViewController(device.OpenConnectPillStackViewController(connectViewController))
	device.CloseConnectViewController(connectViewController)

	requireNoOwnedViewControllers(t, device)
}

// A second tap before the device reports the app's write switches back, as the
// pill already shows the first tap's mode; the device's next report of its
// profile is what the pill shows after.
func TestConnectPillStackViewControllerSecondTapBeforeTheDeviceReportsSwitchesBack(t *testing.T) {
	device, _, vc, _, _ := newTestingConnectPillStack(t)
	vc.SetAccountPro(true)

	if windowType := vc.ToggleMode(); windowType != WindowTypeSpeed {
		t.Fatalf("first tap: %q, want speed", windowType)
	}
	if windowType := vc.ToggleMode(); windowType != WindowTypeAuto {
		t.Fatalf("second tap before the device reported: %q, want auto", windowType)
	}
	if snapshot := vc.GetSnapshot(); snapshot.ToastKey != "connect_pill_toast_auto" || snapshot.ToastId != 2 {
		t.Fatalf("after the second tap: toast %q id %d", snapshot.ToastKey, snapshot.ToastId)
	}
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); mode.LabelKey != "connect_pill_quality" {
		t.Fatalf("after the second tap: mode pill %+v", *mode)
	}

	// the device's report wins over what the taps showed
	device.SetPerformanceProfile(testingProfileWithWindowType(WindowTypeSpeed, true))
	if mode := testingConnectPill(vc.GetSnapshot().Pills, ConnectPillKindMode); mode.LabelKey != "connect_pill_speed" {
		t.Fatalf("the device reported Speed: mode pill %+v", *mode)
	}
}
