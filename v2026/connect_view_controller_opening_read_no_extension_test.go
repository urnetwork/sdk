//go:build !ios_extension

// The connect page could open with an old connection on it: it listens for the
// device's changes and then asks what the device is doing, and a change in
// between was replaced by the older answer until the next change. The page
// showed "disconnected" and the default location over a running connection, or
// a connection that had ended.
package sdk

import (
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A device that changes while the page asks it for a value: the change is told
// first, and the answer is what the device was doing before.
type testingChangeDuringReadDevice struct {
	*DeviceRemote
	duringConnectLocation    func()
	duringDefaultLocation    func()
	duringPerformanceProfile func()

	performanceProfileListener PerformanceProfileChangeListener
}

func newTestingChangeDuringReadDevice(deviceRemote *DeviceRemote) *testingChangeDuringReadDevice {
	return &testingChangeDuringReadDevice{
		DeviceRemote:             deviceRemote,
		duringConnectLocation:    func() {},
		duringDefaultLocation:    func() {},
		duringPerformanceProfile: func() {},
	}
}

func (self *testingChangeDuringReadDevice) GetConnectLocation() *ConnectLocation {
	location := self.DeviceRemote.GetConnectLocation()
	self.duringConnectLocation()
	return location
}

func (self *testingChangeDuringReadDevice) GetDefaultLocation() *ConnectLocation {
	location := self.DeviceRemote.GetDefaultLocation()
	self.duringDefaultLocation()
	return location
}

func (self *testingChangeDuringReadDevice) AddPerformanceProfileChangeListener(listener PerformanceProfileChangeListener) Sub {
	self.performanceProfileListener = listener
	return self.DeviceRemote.AddPerformanceProfileChangeListener(listener)
}

func (self *testingChangeDuringReadDevice) knownPerformanceProfile() (*PerformanceProfile, bool) {
	performanceProfile, known := self.DeviceRemote.knownPerformanceProfile()
	self.duringPerformanceProfile()
	return performanceProfile, known
}

// Makes a change once, and fails unless the listeners heard it by its return.
func testingHeardChange(t *testing.T, recorder *testingConnectStateRecorder, event string, change func()) func() {
	return sync.OnceFunc(func() {
		change()
		if events := recorder.get(); len(events) == 0 || !slices.Contains(events[max(0, len(events)-2):], event) {
			t.Errorf("the change was not told during the read: %v, want %s", events, event)
		}
	})
}

func testingRequireConnectPage(t *testing.T, controller *ConnectViewController, connected bool, location string) {
	t.Helper()
	selected := ""
	if selectedLocation := controller.GetSelectedLocation(); selectedLocation != nil {
		selected = selectedLocation.Name
	}
	if controller.GetConnected() != connected || selected != location || (controller.GetGrid() != nil) != connected {
		t.Fatalf(
			"the page shows connected=%t location=%q grid=%t, want connected=%t location=%q",
			controller.GetConnected(), selected, controller.GetGrid() != nil, connected, location,
		)
	}
}

func TestConnectPageOpenedAsAConnectionStartsShowsIt(t *testing.T) {
	deviceRemote, recorder := testingConnectStateRemote(t)
	deviceRemote.SetDefaultLocation(testingConnectStateLocation("default"))
	device := newTestingChangeDuringReadDevice(deviceRemote)
	device.duringConnectLocation = testingHeardChange(t, recorder, "location:tapped", func() {
		deviceRemote.Reconnect(testingConnectStateLocation("tapped"))
	})

	controller := newConnectViewController(t.Context(), device)
	defer controller.Close()
	testingRequireConnectPage(t, controller, true, "tapped")
}

// The page selects the default location only while nothing is selected: not
// over a connection that starts while it asks for the default.
func TestConnectPageOpenedAsAConnectionStartsKeepsItOverTheDefaultLocation(t *testing.T) {
	deviceRemote, recorder := testingConnectStateRemote(t)
	deviceRemote.SetDefaultLocation(testingConnectStateLocation("default"))
	device := newTestingChangeDuringReadDevice(deviceRemote)
	device.duringDefaultLocation = testingHeardChange(t, recorder, "location:tapped", func() {
		deviceRemote.Reconnect(testingConnectStateLocation("tapped"))
	})

	controller := newConnectViewController(t.Context(), device)
	defer controller.Close()
	testingRequireConnectPage(t, controller, true, "tapped")
}

func TestConnectPageOpenedAsAConnectionEndsShowsDisconnected(t *testing.T) {
	deviceRemote, recorder := testingConnectStateRemote(t)
	deviceRemote.SetDefaultLocation(testingConnectStateLocation("default"))
	deviceRemote.Reconnect(testingConnectStateLocation("tapped"))
	device := newTestingChangeDuringReadDevice(deviceRemote)
	device.duringConnectLocation = testingHeardChange(t, recorder, "location:nil", func() {
		deviceRemote.SetConnectLocation(nil)
	})

	controller := newConnectViewController(t.Context(), device)
	defer controller.Close()
	testingRequireConnectPage(t, controller, false, "default")
}

// The post-quantum setting, which decides whether the page says that the
// location has no post-quantum exits.
func TestConnectPageOpenedAsPostQuantumTurnsOffKeepsTheSetting(t *testing.T) {
	deviceRemote := testingConnectStateRemoteWithoutListeners(t)
	deviceRemote.SetPerformanceProfile(&PerformanceProfile{PostQuantumEncryption: true})
	device := newTestingChangeDuringReadDevice(deviceRemote)
	device.duringPerformanceProfile = sync.OnceFunc(func() {
		// as the device reports it
		device.performanceProfileListener.PerformanceProfileChanged(&PerformanceProfile{PostQuantumEncryption: false})
	})

	controller := newConnectViewController(t.Context(), device)
	defer controller.Close()
	controller.stateLock.Lock()
	defer controller.stateLock.Unlock()
	connect.AssertEqual(t, controller.postQuantumEncryptionOff, true)
}
