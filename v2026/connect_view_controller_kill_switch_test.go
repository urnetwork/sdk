//go:build !ios_extension

package sdk

// The connect screen's kill switch notice (owner, 2026-12-07): shown while
// the kill switch is on (route local off) and the connection status is
// Disconnected, and hidden while the kill switch is off or a connection is
// asked for (connecting, destination set, connect failed, connected). These
// run the real device and controller, with the controller's window monitor
// standing in for the platform, and pin that the flag follows each change of
// either input live and notifies only when it changes.

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Counts the changes the controller notifies.
type testingKillSwitchNoticeListener struct {
	changed chan struct{}
}

func (self *testingKillSwitchNoticeListener) KillSwitchNoticeChanged() {
	self.changed <- struct{}{}
}

// The notifications so far, without waiting.
func (self *testingKillSwitchNoticeListener) drain() int {
	count := 0
	for {
		select {
		case <-self.changed:
			count += 1
		default:
			return count
		}
	}
}

// A controller of a preference test device, with its notice listener. The
// device has no provider, so it starts with route local off: each test sets
// the kill switch it starts from before it opens the controller.
func newTestingKillSwitchNoticeController(t *testing.T, routeLocal bool) (*DeviceLocal, *ConnectViewController, *testingKillSwitchNoticeListener) {
	t.Helper()
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)
	device.SetRouteLocal(routeLocal)
	controller := testingPreferenceController(t, device)
	listener := &testingKillSwitchNoticeListener{changed: make(chan struct{}, 64)}
	sub := controller.AddKillSwitchNoticeListener(listener)
	t.Cleanup(sub.Close)
	return device, controller, listener
}

func TestKillSwitchNoticeVisibleOnlyWithTheKillSwitchOnWhileDisconnected(t *testing.T) {
	cases := []struct {
		killSwitch       bool
		connectionStatus ConnectionStatus
		visible          bool
	}{
		{true, Disconnected, true},
		{true, Connecting, false},
		{true, DestinationSet, false},
		{true, Connected, false},
		{true, ConnectFailed, false},
		// a status this build does not know hides it
		{true, "", false},
		{true, "RPC_ONLY", false},
		{false, Disconnected, false},
		{false, Connecting, false},
		{false, DestinationSet, false},
		{false, Connected, false},
		{false, ConnectFailed, false},
	}
	for _, c := range cases {
		if visible := KillSwitchNoticeVisible(c.killSwitch, c.connectionStatus); visible != c.visible {
			t.Errorf("kill switch %t, status %q: visible %t, want %t", c.killSwitch, c.connectionStatus, visible, c.visible)
		}
	}
}

// A controller opened while the kill switch is on and nothing is connected
// shows the notice at once; one opened with it off shows nothing.
func TestConnectViewControllerKillSwitchNoticeAtOpen(t *testing.T) {
	_, onController, _ := newTestingKillSwitchNoticeController(t, false)
	if onController.GetConnectionStatus() != Disconnected {
		t.Fatalf("status %s at open, want %s", onController.GetConnectionStatus(), Disconnected)
	}
	if !onController.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch on and disconnected: no notice at open")
	}

	_, offController, _ := newTestingKillSwitchNoticeController(t, true)
	if offController.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch off: the notice shows at open")
	}
}

// Turning the kill switch on and off while disconnected shows and hides the
// notice, and each change notifies once.
func TestConnectViewControllerKillSwitchNoticeFollowsTheKillSwitch(t *testing.T) {
	device, controller, listener := newTestingKillSwitchNoticeController(t, true)
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch off: the notice shows")
	}

	device.SetRouteLocal(false)
	if !controller.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch turned on while disconnected: no notice")
	}
	if count := listener.drain(); count != 1 {
		t.Fatalf("kill switch turned on: %d notifications, want 1", count)
	}

	// the same value again changes nothing
	device.SetRouteLocal(false)
	if count := listener.drain(); count != 0 {
		t.Fatalf("the kill switch set on again: %d notifications, want 0", count)
	}

	device.SetRouteLocal(true)
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch turned off: the notice still shows")
	}
	if count := listener.drain(); count != 1 {
		t.Fatalf("kill switch turned off: %d notifications, want 1", count)
	}
}

// With the kill switch on, a connection the user asks for hides the notice
// through every status it passes (destination set, connecting, connected,
// connect failed), and a disconnect shows it again.
func TestConnectViewControllerKillSwitchNoticeHidesWhileAConnectionIsAskedFor(t *testing.T) {
	_, controller, listener := newTestingKillSwitchNoticeController(t, false)
	if !controller.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch on and disconnected: no notice")
	}

	location := testingSpecificPreferenceLocation()
	location.ProviderCount = 2
	controller.Connect(location)
	// destination set, and connecting once the grid reads the window
	if status := controller.GetConnectionStatus(); status != DestinationSet && status != Connecting {
		t.Fatalf("status %s after connect, want %s or %s", status, DestinationSet, Connecting)
	}
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("a connection asked for: the notice still shows")
	}
	if count := listener.drain(); count != 1 {
		t.Fatalf("connect: %d notifications, want 1", count)
	}

	monitor := controller.testingWindowMonitor.(*testing_gridWindowMonitor)
	monitor.mu.Lock()
	monitor.windowExpandEvent = connect.WindowExpandEvent{TargetSize: 4, MinSatisfied: false}
	monitor.mu.Unlock()
	providerIdA := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
	})
	if status := controller.GetConnectionStatus(); status != Connecting {
		t.Fatalf("one of two providers added: status %s, want %s", status, Connecting)
	}
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("connecting: the notice shows")
	}

	providerIdB := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateAdded},
		providerIdB: {ClientId: providerIdB, State: connect.ProviderStateAdded},
	})
	if status := controller.GetConnectionStatus(); status != Connected {
		t.Fatalf("both providers added: status %s, want %s", status, Connected)
	}
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("connected: the notice shows")
	}

	monitor.mu.Lock()
	monitor.windowExpandEvent = connect.WindowExpandEvent{TargetSize: 4, Failed: true}
	monitor.mu.Unlock()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		providerIdA: {ClientId: providerIdA, State: connect.ProviderStateRemoved},
		providerIdB: {ClientId: providerIdB, State: connect.ProviderStateRemoved},
	})
	if status := controller.GetConnectionStatus(); status != ConnectFailed {
		t.Fatalf("a failed window: status %s, want %s", status, ConnectFailed)
	}
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("connect failed: the notice shows")
	}
	// hidden the whole way: no notification after the connect's
	if count := listener.drain(); count != 0 {
		t.Fatalf("statuses that keep the notice hidden: %d notifications, want 0", count)
	}

	controller.Disconnect()
	if status := controller.GetConnectionStatus(); status != Disconnected {
		t.Fatalf("status %s after disconnect, want %s", status, Disconnected)
	}
	if !controller.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch on and disconnected again: no notice")
	}
	if count := listener.drain(); count != 1 {
		t.Fatalf("disconnect: %d notifications, want 1", count)
	}
}

// With the kill switch off, connecting and disconnecting never show the
// notice and never notify.
func TestConnectViewControllerKillSwitchNoticeStaysHiddenWithTheKillSwitchOff(t *testing.T) {
	_, controller, listener := newTestingKillSwitchNoticeController(t, true)
	controller.Connect(testingSpecificPreferenceLocation())
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch off, connecting: the notice shows")
	}
	controller.Disconnect()
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("kill switch off, disconnected: the notice shows")
	}
	if count := listener.drain(); count != 0 {
		t.Fatalf("kill switch off: %d notifications, want 0", count)
	}
}

// A closed controller no longer follows the device's kill switch.
func TestConnectViewControllerKillSwitchNoticeStopsAtClose(t *testing.T) {
	device, controller, listener := newTestingKillSwitchNoticeController(t, true)
	controller.Close()
	device.SetRouteLocal(false)
	if count := listener.drain(); count != 0 {
		t.Fatalf("a closed controller: %d notifications, want 0", count)
	}
}
