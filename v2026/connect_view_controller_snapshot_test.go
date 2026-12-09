//go:build !ios_extension

// The connect screen's snapshot: one display state for every app (owner,
// 2026-12-08: "Extras for all apps") and the main control's rule (owner,
// 2026-12-08: "Fix now, through the SDK"). Before this, the apps disagreed on
// one window: with one provider added and the minimum unmet, android and
// apple said "Connecting to providers", windows said "Connected", and linux
// said "Finding providers…"; windows and linux each kept their own 7 s degrade
// hold, and windows held its Disconnect disabled for the first 8 s of every
// connecting. The hold runs on a manual clock here, never on real time.
package sdk

import (
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A clock that moves only when the test moves it.
type testingConnectClock struct {
	stateLock sync.Mutex
	now       time.Time
}

func newTestingConnectClock() *testingConnectClock {
	return &testingConnectClock{now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
}

func (self *testingConnectClock) Now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now
}

func (self *testingConnectClock) advance(timeout time.Duration) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.now = self.now.Add(timeout)
}

// Collects the snapshots the controller's goroutine delivers.
type testingConnectSnapshotListener struct {
	snapshots chan *ConnectSnapshot
}

func newTestingConnectSnapshotListener() *testingConnectSnapshotListener {
	return &testingConnectSnapshotListener{snapshots: make(chan *ConnectSnapshot, 64)}
}

func (self *testingConnectSnapshotListener) ConnectSnapshotChanged(snapshot *ConnectSnapshot) {
	self.snapshots <- snapshot
}

// Waits for a delivered snapshot with the display state. The wait is on the
// delivery, an event, with a bound only so a broken goroutine fails the test.
func (self *testingConnectSnapshotListener) awaitDisplayState(t *testing.T, displayState string) *ConnectSnapshot {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case snapshot := <-self.snapshots:
			if snapshot.DisplayState == displayState {
				return snapshot
			}
		case <-timeout:
			t.Fatalf("no snapshot with display state %s was delivered", displayState)
			return nil
		}
	}
}

// A real controller over a real device, with the window monitor, the hold
// and the clock the test controls.
func testingSnapshotController(
	t *testing.T,
	holdTimeout time.Duration,
	clock *testingConnectClock,
) (*DeviceLocal, *ConnectViewController, *testing_gridWindowMonitor) {
	t.Helper()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	settings := defaultConnectViewControllerSettings()
	settings.DegradeHoldTimeout = holdTimeout
	controller := newConnectViewControllerWithSettings(device.Ctx(), device, settings, clock.Now)
	monitor := newTestingGridWindowMonitor()
	controller.testingWindowMonitor = monitor
	t.Cleanup(controller.Close)
	return device, controller, monitor
}

func testingSetMinSatisfied(monitor *testing_gridWindowMonitor, minSatisfied bool) {
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	monitor.windowExpandEvent = connect.WindowExpandEvent{TargetSize: 4, MinSatisfied: minSatisfied}
}

func testingSetFailed(monitor *testing_gridWindowMonitor, failed bool) {
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	monitor.windowExpandEvent.Failed = failed
}

func testingAssertDisplayState(t *testing.T, controller *ConnectViewController, displayState string) {
	t.Helper()
	if snapshot := controller.GetSnapshot(); snapshot.DisplayState != displayState {
		t.Fatalf("display state %s, expected %s", snapshot.DisplayState, displayState)
	}
}

func TestConnectMainControlFor(t *testing.T) {
	cases := []struct {
		name                string
		failed              bool
		sessionUp           bool
		disconnectRequested bool
		outOfBalance        bool
		confirmingPurchase  bool
		action              string
		enabled             bool
		disconnectBeside    bool
	}{
		// windows held this press disabled for the first 8 s of every
		// connecting; a connection still being made is a session to stop
		{"a connection being made disconnects at once", false, true, false, false, false, ConnectMainActionDisconnect, true, false},
		{"no session connects", false, false, false, false, false, ConnectMainActionConnect, true, false},
		{"a disconnect in flight holds the press", false, true, true, false, false, ConnectMainActionDisconnect, false, false},
		{"a disconnect in flight over a session already down", false, false, true, false, false, ConnectMainActionDisconnect, false, false},
		{"out of balance a session still disconnects", false, true, false, true, false, ConnectMainActionDisconnect, true, false},
		// owner, 2026-12-08: the upgrade in place of a connect, never a
		// disabled Connect (windows drew it disabled, linux and apple enabled)
		{"out of balance with no session upgrades", false, false, false, true, false, ConnectMainActionUpgrade, true, false},
		{"out of balance a purchase being confirmed is processing", false, false, false, true, true, ConnectMainActionConnect, false, false},
		{"confirming a purchase a session still disconnects", false, true, false, false, true, ConnectMainActionDisconnect, true, false},
		{"confirming a purchase a connect is refused", false, false, false, false, true, ConnectMainActionConnect, false, false},
		{"a failure retries with a disconnect beside", true, true, false, false, false, ConnectMainActionRetry, true, true},
		{"a failure with no session retries alone", true, false, false, false, false, ConnectMainActionRetry, true, false},
		{"a failure out of balance offers the disconnect", true, true, false, true, false, ConnectMainActionDisconnect, true, false},
		{"a failure out of balance with no session upgrades", true, false, false, true, false, ConnectMainActionUpgrade, true, false},
		{"a failure while confirming refuses the retry", true, true, false, false, true, ConnectMainActionRetry, false, true},
		{"a failure with a disconnect in flight waits for it", true, true, true, false, false, ConnectMainActionDisconnect, false, false},
	}
	for _, c := range cases {
		control := ConnectMainControlFor(c.failed, c.sessionUp, c.disconnectRequested, c.outOfBalance, c.confirmingPurchase)
		if control.Action != c.action || control.Enabled != c.enabled || control.DisconnectBeside != c.disconnectBeside {
			t.Errorf("%s: %+v, expected action %s enabled %t beside %t",
				c.name, *control, c.action, c.enabled, c.disconnectBeside)
		}
	}
}

// The hold's boundary, degraded, and back to connected, on the hold alone.
func TestConnectDegradeHoldBoundary(t *testing.T) {
	clock := newTestingConnectClock()
	holdTimeout := 7 * time.Second
	hold := &connectDegradeHold{}
	read := func(status ConnectionStatus, activeProviderCount int) (string, time.Time) {
		hold.report(status, clock.Now())
		return hold.displayState(status, activeProviderCount, clock.Now(), holdTimeout)
	}

	if displayState, _ := read(DestinationSet, 0); displayState != ConnectDisplayConnecting {
		t.Fatalf("a new connection: %s", displayState)
	}
	if displayState, _ := read(Connecting, 1); displayState != ConnectDisplayFindingProviders {
		t.Fatalf("one provider active, minimum unmet: %s", displayState)
	}
	if displayState, _ := read(Connected, 4); displayState != ConnectDisplayConnected {
		t.Fatalf("minimum met: %s", displayState)
	}
	lostTime := clock.Now()
	displayState, holdEndTime := read(Connecting, 1)
	if displayState != ConnectDisplayConnected || !holdEndTime.Equal(lostTime.Add(holdTimeout)) {
		t.Fatalf("a drop below the minimum is held: %s until %s", displayState, holdEndTime)
	}
	clock.advance(holdTimeout - time.Nanosecond)
	if displayState, _ := hold.displayState(Connecting, 1, clock.Now(), holdTimeout); displayState != ConnectDisplayConnected {
		t.Fatalf("just inside the hold: %s", displayState)
	}
	clock.advance(time.Nanosecond)
	if displayState, holdEndTime := hold.displayState(Connecting, 1, clock.Now(), holdTimeout); displayState != ConnectDisplayDegraded || !holdEndTime.IsZero() {
		t.Fatalf("at the end of the hold: %s, hold until %s", displayState, holdEndTime)
	}
	// a connection that was working and then failed stays degraded, not failed
	if displayState, _ := read(ConnectFailed, 0); displayState != ConnectDisplayDegraded {
		t.Fatalf("failed after the hold: %s", displayState)
	}
	// recovery is immediate
	if displayState, _ := read(Connected, 4); displayState != ConnectDisplayConnected {
		t.Fatalf("connected again: %s", displayState)
	}
	// and a new drop holds again from its own start
	clock.advance(time.Hour)
	if displayState, holdEndTime := read(Connecting, 0); displayState != ConnectDisplayConnected || !holdEndTime.Equal(clock.Now().Add(holdTimeout)) {
		t.Fatalf("a second drop: %s until %s", displayState, holdEndTime)
	}
	if displayState, _ := read(Disconnected, 0); displayState != ConnectDisplayDisconnected {
		t.Fatalf("disconnected: %s", displayState)
	}
	if displayState, _ := read(ConnectFailed, 0); displayState != ConnectDisplayFailed {
		t.Fatalf("a new connection that failed: %s", displayState)
	}
}

// A non-positive hold says degraded at the drop.
func TestConnectDegradeHoldDisabled(t *testing.T) {
	clock := newTestingConnectClock()
	hold := &connectDegradeHold{}
	hold.report(Connected, clock.Now())
	hold.report(Connecting, clock.Now())
	if displayState, holdEndTime := hold.displayState(Connecting, 2, clock.Now(), 0); displayState != ConnectDisplayDegraded || !holdEndTime.IsZero() {
		t.Fatalf("no hold: %s until %s", displayState, holdEndTime)
	}
}

// With one provider added and the minimum unmet, the screen says finding
// providers on every app (android and apple said "Connecting to providers",
// windows "Connected", linux "Finding providers…"), then connected at the
// minimum.
func TestConnectSnapshotFindingProviders(t *testing.T) {
	clock := newTestingConnectClock()
	_, controller, monitor := testingSnapshotController(t, 7*time.Second, clock)
	listener := newTestingConnectSnapshotListener()
	defer controller.AddSnapshotListener(listener).Close()
	testingAssertDisplayState(t, controller, ConnectDisplayDisconnected)

	location := testingSpecificPreferenceLocation()
	location.ProviderCount = 10
	controller.Connect(location)
	testingAssertDisplayState(t, controller, ConnectDisplayConnecting)
	if control := controller.GetSnapshot().MainControl; control.Action != ConnectMainActionDisconnect || !control.Enabled {
		t.Fatalf("a connection being made: %+v", *control)
	}

	testingSetMinSatisfied(monitor, false)
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	if status := controller.GetConnectionStatus(); status != Connecting {
		t.Fatalf("status %s", status)
	}
	snapshot := listener.awaitDisplayState(t, ConnectDisplayFindingProviders)
	if snapshot.ProviderCount != 1 {
		t.Fatalf("provider count %d", snapshot.ProviderCount)
	}

	testingSetMinSatisfied(monitor, true)
	providerIdB := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdB: {ClientId: providerIdB, State: connect.ProviderStateAdded},
	})
	snapshot = listener.awaitDisplayState(t, ConnectDisplayConnected)
	if snapshot.ProviderCount != 2 {
		t.Fatalf("provider count %d", snapshot.ProviderCount)
	}
}

// Connected, then the window drops below its minimum: Connected through the
// hold, degraded at its end (and the listeners hear it, with no event from
// the window), and connected again at once when the window recovers.
func TestConnectSnapshotDegradeHold(t *testing.T) {
	clock := newTestingConnectClock()
	holdTimeout := 7 * time.Second
	_, controller, monitor := testingSnapshotController(t, holdTimeout, clock)
	listener := newTestingConnectSnapshotListener()
	defer controller.AddSnapshotListener(listener).Close()

	controller.Connect(testingSpecificPreferenceLocation())
	testingSetMinSatisfied(monitor, true)
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	listener.awaitDisplayState(t, ConnectDisplayConnected)

	// a provider migration takes the window below its minimum
	testingSetMinSatisfied(monitor, false)
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateRemoved},
	})
	if status := controller.GetConnectionStatus(); status != Connecting {
		t.Fatalf("status %s", status)
	}
	testingAssertDisplayState(t, controller, ConnectDisplayConnected)

	clock.advance(holdTimeout - time.Nanosecond)
	controller.updateSnapshot()
	testingAssertDisplayState(t, controller, ConnectDisplayConnected)

	// the goroutine's wake at the hold's end, on the manual clock
	clock.advance(time.Nanosecond)
	controller.updateSnapshot()
	degraded := listener.awaitDisplayState(t, ConnectDisplayDegraded)
	// degraded takes the failure tone on every app, as failed does
	if degraded.DotTone != ConnectDotToneFailure {
		t.Fatalf("degraded dot tone %s", degraded.DotTone)
	}
	if control := controller.GetSnapshot().MainControl; control.Action != ConnectMainActionDisconnect || !control.Enabled {
		t.Fatalf("degraded: %+v", *control)
	}

	// back to connected, at once
	testingSetMinSatisfied(monitor, true)
	providerIdB := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdB: {ClientId: providerIdB, State: connect.ProviderStateAdded},
	})
	listener.awaitDisplayState(t, ConnectDisplayConnected)
}

// The hold is the setting's, not a fixed 7 s.
func TestConnectSnapshotDegradeHoldSetting(t *testing.T) {
	clock := newTestingConnectClock()
	_, controller, monitor := testingSnapshotController(t, 2*time.Second, clock)

	controller.Connect(testingSpecificPreferenceLocation())
	testingSetMinSatisfied(monitor, true)
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	testingSetMinSatisfied(monitor, false)
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateRemoved},
	})
	testingAssertDisplayState(t, controller, ConnectDisplayConnected)
	clock.advance(2 * time.Second)
	controller.updateSnapshot()
	testingAssertDisplayState(t, controller, ConnectDisplayDegraded)
}

// A new connect from the controller is a new connection: its window building
// up says connecting, not a held connected that turns degraded.
func TestConnectSnapshotNewConnectResetsHold(t *testing.T) {
	clock := newTestingConnectClock()
	_, controller, monitor := testingSnapshotController(t, 7*time.Second, clock)

	controller.Connect(testingSpecificPreferenceLocation())
	testingSetMinSatisfied(monitor, true)
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	testingAssertDisplayState(t, controller, ConnectDisplayConnected)

	// the new connection's window starts empty
	testingSetMinSatisfied(monitor, false)
	monitor.setRetained(map[connect.Id]*connect.ProviderEvent{})
	controller.Connect(testingSpecificPreferenceLocation())
	testingAssertDisplayState(t, controller, ConnectDisplayConnecting)
	clock.advance(time.Minute)
	controller.updateSnapshot()
	testingAssertDisplayState(t, controller, ConnectDisplayConnecting)
}

// A connection to another destination from another surface (the tile, the
// tray, a link) starts over too. The same destination arriving again, as a
// remote device's sync replays it, keeps the hold.
func TestConnectSnapshotDestinationChangeResetsHold(t *testing.T) {
	clock := newTestingConnectClock()
	holdTimeout := 7 * time.Second
	device, controller, monitor := testingSnapshotController(t, holdTimeout, clock)

	location := testingSpecificPreferenceLocation()
	controller.Connect(location)
	testingSetMinSatisfied(monitor, true)
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	testingAssertDisplayState(t, controller, ConnectDisplayConnected)

	// the same destination again, with the window below its minimum: held
	testingSetMinSatisfied(monitor, false)
	monitor.setRetained(map[connect.Id]*connect.ProviderEvent{})
	controller.ConnectLocationChanged(controller.GetSelectedLocation())
	testingAssertDisplayState(t, controller, ConnectDisplayConnected)
	clock.advance(holdTimeout)
	controller.updateSnapshot()
	testingAssertDisplayState(t, controller, ConnectDisplayDegraded)

	// connected again, then another destination from outside the controller
	testingSetMinSatisfied(monitor, true)
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	testingAssertDisplayState(t, controller, ConnectDisplayConnected)
	testingSetMinSatisfied(monitor, false)
	monitor.setRetained(map[connect.Id]*connect.ProviderEvent{})
	device.SetConnectLocation(testingSpecificPreferenceLocation())
	testingAssertDisplayState(t, controller, ConnectDisplayConnecting)
	clock.advance(time.Minute)
	controller.updateSnapshot()
	testingAssertDisplayState(t, controller, ConnectDisplayConnecting)
}

// The sdk's ConnectFailed is the failed state, with Retry and a Disconnect
// beside it, for a connection that never connected.
func TestConnectSnapshotFailed(t *testing.T) {
	clock := newTestingConnectClock()
	_, controller, monitor := testingSnapshotController(t, 7*time.Second, clock)

	controller.Connect(testingSpecificPreferenceLocation())
	testingSetMinSatisfied(monitor, false)
	testingSetFailed(monitor, true)
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateEvaluationFailed},
	})
	if status := controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("status %s", status)
	}
	snapshot := controller.GetSnapshot()
	if snapshot.DisplayState != ConnectDisplayFailed {
		t.Fatalf("display state %s", snapshot.DisplayState)
	}
	if control := snapshot.MainControl; control.Action != ConnectMainActionRetry || !control.Enabled || !control.DisconnectBeside {
		t.Fatalf("failed: %+v", *control)
	}

	controller.Disconnect()
	snapshot = controller.GetSnapshot()
	if snapshot.DisplayState != ConnectDisplayDisconnected {
		t.Fatalf("display state %s", snapshot.DisplayState)
	}
	if control := snapshot.MainControl; control.Action != ConnectMainActionConnect || !control.Enabled {
		t.Fatalf("disconnected: %+v", *control)
	}
}

// While a purchase is being confirmed every app's status row says the same
// processing line (owner, 2026-12-08), with the connecting tone; the dot
// otherwise follows the display state, degraded and failed in the failure
// tone.
func TestConnectStatusNoticeAndDotTone(t *testing.T) {
	if notice := ConnectStatusNoticeFor(true); notice != ConnectStatusNoticeProcessing {
		t.Fatalf("confirming: notice %q", notice)
	}
	if notice := ConnectStatusNoticeFor(false); notice != ConnectStatusNoticeNone {
		t.Fatalf("not confirming: notice %q", notice)
	}
	cases := []struct {
		displayState string
		statusNotice string
		dotTone      string
	}{
		{ConnectDisplayDisconnected, ConnectStatusNoticeNone, ConnectDotToneIdle},
		{ConnectDisplayConnecting, ConnectStatusNoticeNone, ConnectDotToneConnecting},
		{ConnectDisplayFindingProviders, ConnectStatusNoticeNone, ConnectDotToneConnecting},
		{ConnectDisplayConnected, ConnectStatusNoticeNone, ConnectDotToneConnected},
		{ConnectDisplayDegraded, ConnectStatusNoticeNone, ConnectDotToneFailure},
		{ConnectDisplayFailed, ConnectStatusNoticeNone, ConnectDotToneFailure},
		{"SOMETHING_NEW", ConnectStatusNoticeNone, ConnectDotToneIdle},
		// the processing line is in flight, over any connection
		{ConnectDisplayConnected, ConnectStatusNoticeProcessing, ConnectDotToneConnecting},
		{ConnectDisplayDegraded, ConnectStatusNoticeProcessing, ConnectDotToneConnecting},
		{ConnectDisplayDisconnected, ConnectStatusNoticeProcessing, ConnectDotToneConnecting},
	}
	for _, c := range cases {
		if tone := ConnectDotToneFor(c.displayState, c.statusNotice); tone != c.dotTone {
			t.Errorf("%s with notice %q: tone %s, expected %s", c.displayState, c.statusNotice, tone, c.dotTone)
		}
	}
}

// The controller's snapshot says processing while the space's start gate
// hears that a purchase is being confirmed, refuses a connect meanwhile, and
// goes back when the poll ends; the listeners hear both.
func TestConnectSnapshotProcessing(t *testing.T) {
	clock := newTestingConnectClock()
	device, controller, _ := testingSnapshotController(t, 7*time.Second, clock)
	listener := newTestingConnectSnapshotListener()
	defer controller.AddSnapshotListener(listener).Close()
	gate := connectStartGateOf(device)
	if gate == nil {
		t.Fatal("the device's network space has no start gate")
	}

	snapshot := controller.GetSnapshot()
	if snapshot.StatusNotice != ConnectStatusNoticeNone || snapshot.DotTone != ConnectDotToneIdle {
		t.Fatalf("idle: notice %q tone %s", snapshot.StatusNotice, snapshot.DotTone)
	}
	if control := snapshot.MainControl; control.Action != ConnectMainActionConnect || !control.Enabled {
		t.Fatalf("idle: %+v", *control)
	}

	gate.SetConfirmingPurchase(true)
	timeout := time.After(10 * time.Second)
	for {
		select {
		case snapshot = <-listener.snapshots:
		case <-timeout:
			t.Fatal("no snapshot with the processing notice was delivered")
		}
		if snapshot.StatusNotice == ConnectStatusNoticeProcessing {
			break
		}
	}
	if snapshot.DotTone != ConnectDotToneConnecting {
		t.Fatalf("processing: tone %s", snapshot.DotTone)
	}
	if control := snapshot.MainControl; control.Action != ConnectMainActionConnect || control.Enabled {
		t.Fatalf("processing: a connect is not refused: %+v", *control)
	}

	gate.SetConfirmingPurchase(false)
	timeout = time.After(10 * time.Second)
	for {
		select {
		case snapshot = <-listener.snapshots:
		case <-timeout:
			t.Fatal("no snapshot without the processing notice was delivered")
		}
		if snapshot.StatusNotice == ConnectStatusNoticeNone {
			break
		}
	}
	if snapshot.DotTone != ConnectDotToneIdle || !snapshot.MainControl.Enabled {
		t.Fatalf("after the poll: tone %s, %+v", snapshot.DotTone, *snapshot.MainControl)
	}
}
