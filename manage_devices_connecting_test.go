//go:build !ios_extension

package sdk

import (
	"sync"
	"testing"
	"time"
)

// "Connecting this device…" after a removal added this device again is the
// sdk's, timed, one rule for every app (owner 2026-12-08: "Fix now, through
// the SDK"). Android and Apple each timed it themselves for 10 s, and Windows
// and Linux showed it from the add retry count, so it stayed until the sheet
// closed.

// The connecting time's waits, each its own, so a test ends exactly the one it
// means.
type testingConnectingTimers struct {
	stateLock sync.Mutex
	timers    []chan time.Time
	made      chan struct{}
}

func newTestingConnectingTimers() *testingConnectingTimers {
	return &testingConnectingTimers{made: make(chan struct{}, 8)}
}

func (self *testingConnectingTimers) after(time.Duration) <-chan time.Time {
	timer := make(chan time.Time, 1)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.timers = append(self.timers, timer)
	}()
	self.made <- struct{}{}
	return timer
}

// Ends the i-th wait, once it has been made.
func (self *testingConnectingTimers) end(t *testing.T, i int) {
	t.Helper()
	for {
		timer := func() chan time.Time {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if i < len(self.timers) {
				return self.timers[i]
			}
			return nil
		}()
		if timer != nil {
			timer <- time.Now()
			return
		}
		select {
		case <-self.made:
		case <-time.After(30 * time.Second):
			t.Fatalf("the connecting time %d never started", i)
		}
	}
}

func TestManageDevicesConnectingThisDeviceEndsAfterItsTime(t *testing.T) {
	this, laptop := NewId(), NewId()
	server := &testingManageDevicesServer{
		devices: []*NetworkClientInfo{
			testingManagedClient(this, "Phone", "", 2_000, false),
			testingManagedClient(laptop, "Laptop", "", 1_000, true),
		},
	}
	api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
	server.install(t, api)
	device := &testingManageDevicesDevice{
		api:      api,
		clientId: this,
		status:   &ClientLimitStatus{Status: ClientLimitStatusExceeded, RetryTime: 1, Prompt: ClientLimitPromptUpgrade},
		retries:  make(chan struct{}, 8),
	}
	timers := newTestingConnectingTimers()
	settings := defaultManageDevicesSettings()
	settings.connectingAfter = timers.after
	vc := newManageDevicesViewControllerWithDevice(t.Context(), device, settings)
	defer vc.Close()
	listener := newTestingManageDevicesListener()
	defer vc.AddManageDevicesListener(listener).Close()
	vc.Start()
	loaded := listener.until(t, "the list never loaded", func(s *ManageDevicesSnapshot) bool { return s.Loaded })
	if loaded.ConnectingThisDevice {
		t.Fatal("connecting before any removal")
	}

	// the removal frees a slot and adds this device again: connecting
	vc.RemoveDevice(laptop)
	listener.until(t, "the removal never said connecting", func(s *ManageDevicesSnapshot) bool {
		return s.AddRetryCount == 1 && s.ConnectingThisDevice
	})
	// the reload after it keeps saying so; the time has not passed
	listener.until(t, "the list never reloaded", func(s *ManageDevicesSnapshot) bool {
		return !s.Loading && s.RemovingClientId == nil && s.Devices.Len() == 1
	})
	if !vc.GetSnapshot().ConnectingThisDevice {
		t.Fatal("a reload ended connecting")
	}

	// and once its time passes the snapshot stops saying it, with the sheet
	// still open: the count stays, which is what kept Windows and Linux
	// showing it
	timers.end(t, 0)
	ended := listener.until(t, "connecting never ended", func(s *ManageDevicesSnapshot) bool {
		return !s.ConnectingThisDevice
	})
	if ended.AddRetryCount != 1 {
		t.Fatalf("add retry count = %d, want 1", ended.AddRetryCount)
	}
}

// A second retry restarts the time: the first one's end leaves it shown, and
// a zero time never says it.
func TestManageDevicesConnectingThisDeviceRestartsWithEachRetry(t *testing.T) {
	timers := newTestingConnectingTimers()
	settings := defaultManageDevicesSettings()
	settings.connectingAfter = timers.after
	vc := newManageDevicesViewControllerWithApi(t.Context(), newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt), settings)
	defer vc.Close()

	vc.countAddRetry()
	vc.countAddRetry()
	// what the first retry's wait does when its time passes
	vc.endConnectingThisDevice(1)
	if snapshot := vc.GetSnapshot(); !snapshot.ConnectingThisDevice || snapshot.AddRetryCount != 2 {
		t.Fatalf("the first retry's end: connecting %t, retries %d", snapshot.ConnectingThisDevice, snapshot.AddRetryCount)
	}
	vc.endConnectingThisDevice(2)
	if snapshot := vc.GetSnapshot(); snapshot.ConnectingThisDevice {
		t.Fatal("the second retry's end left connecting shown")
	}

	never := defaultManageDevicesSettings()
	never.ConnectingThisDeviceDuration = 0
	never.connectingAfter = timers.after
	quiet := newManageDevicesViewControllerWithApi(t.Context(), newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt), never)
	defer quiet.Close()
	quiet.countAddRetry()
	if snapshot := quiet.GetSnapshot(); snapshot.ConnectingThisDevice || snapshot.AddRetryCount != 1 {
		t.Fatalf("zero time: connecting %t, retries %d", snapshot.ConnectingThisDevice, snapshot.AddRetryCount)
	}
}
