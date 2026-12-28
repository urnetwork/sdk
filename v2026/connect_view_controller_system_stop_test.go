//go:build !ios_extension

package sdk

// The connect screen's system stop notice (connect_view_controller_system_stop.go):
// shown while a system stop holds and the connection is Disconnected, and it
// hides the kill switch notice, since the kill switch holds nothing until the
// user connects again. These run the real device and controller.

import (
	"testing"
)

func TestSystemStopNoticeVisibleOnlyWhileStoppedAndDisconnected(t *testing.T) {
	cases := []struct {
		systemStopped    bool
		connectionStatus ConnectionStatus
		visible          bool
	}{
		{true, Disconnected, true},
		{true, Connecting, false},
		{true, DestinationSet, false},
		{true, Connected, false},
		{true, ConnectFailed, false},
		{true, "", false},
		{false, Disconnected, false},
		{false, Connected, false},
	}
	for _, c := range cases {
		if visible := SystemStopNoticeVisible(c.systemStopped, c.connectionStatus); visible != c.visible {
			t.Errorf("stopped %t, status %q: visible %t, want %t", c.systemStopped, c.connectionStatus, visible, c.visible)
		}
	}
}

// Counts the system stop notice changes the controller notifies.
type testingSystemStopNoticeListener struct {
	changed chan struct{}
}

func (self *testingSystemStopNoticeListener) SystemStopNoticeChanged() {
	self.changed <- struct{}{}
}

func (self *testingSystemStopNoticeListener) drain() int {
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

// With the kill switch on and disconnected, the app's stop replaces the kill
// switch notice with the system stop notice, each notifying once, and the
// stop's clear brings the kill switch notice back.
func TestConnectViewControllerSystemStopNoticeReplacesTheKillSwitchNotice(t *testing.T) {
	_, controller, killSwitchListener := newTestingKillSwitchNoticeController(t, false)
	systemStopListener := &testingSystemStopNoticeListener{changed: make(chan struct{}, 64)}
	sub := controller.AddSystemStopNoticeListener(systemStopListener)
	t.Cleanup(sub.Close)
	if !controller.GetKillSwitchNoticeVisible() || controller.GetSystemStopNoticeVisible() {
		t.Fatal("kill switch on, no stop: want the kill switch notice alone")
	}

	controller.SetVpnSystemStopped(true)
	if controller.GetKillSwitchNoticeVisible() {
		t.Fatal("after a system stop the kill switch notice still shows")
	}
	if !controller.GetSystemStopNoticeVisible() {
		t.Fatal("after a system stop, disconnected: no system stop notice")
	}
	if count := killSwitchListener.drain(); count != 1 {
		t.Fatalf("the stop: %d kill switch notice notifications, want 1", count)
	}
	if count := systemStopListener.drain(); count != 1 {
		t.Fatalf("the stop: %d system stop notice notifications, want 1", count)
	}

	// the same value again changes nothing
	controller.SetVpnSystemStopped(true)
	if count := killSwitchListener.drain() + systemStopListener.drain(); count != 0 {
		t.Fatalf("the stop set again: %d notifications, want 0", count)
	}

	controller.SetVpnSystemStopped(false)
	if !controller.GetKillSwitchNoticeVisible() || controller.GetSystemStopNoticeVisible() {
		t.Fatal("the stop cleared: want the kill switch notice alone again")
	}
	if count := systemStopListener.drain(); count != 1 {
		t.Fatalf("the clear: %d system stop notice notifications, want 1", count)
	}
}

// A connection the user asks for hides the system stop notice.
func TestConnectViewControllerSystemStopNoticeHidesOnConnect(t *testing.T) {
	_, controller, _ := newTestingKillSwitchNoticeController(t, true)
	controller.SetVpnSystemStopped(true)
	if !controller.GetSystemStopNoticeVisible() {
		t.Fatal("stopped and disconnected: no system stop notice")
	}
	location := testingSpecificPreferenceLocation()
	location.ProviderCount = 2
	controller.Connect(location)
	if controller.GetSystemStopNoticeVisible() {
		t.Fatal("a connection asked for: the system stop notice still shows")
	}
}
