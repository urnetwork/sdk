//go:build !ios_extension

package sdk

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// A Windows VM 8 hours fast stalled with "Can't reach URnetwork" (2026-12-18).
// On a device whose clock is measured wrong, a window that cannot reach the
// platform says device-clock-wrong: the app shows the device clock message
// once per turn, and never the connection region prompt, which no region
// answers.
func TestDeviceClockWrongOnStallRaisesOncePerTurnAndNotCantReach(t *testing.T) {
	clockWrong := connect.WindowStallDeviceClockWrong
	if clockWrong != "device-clock-wrong" {
		t.Fatalf("connect's device clock diagnosis is %q, the apps read %q", clockWrong, "device-clock-wrong")
	}
	others := []string{
		"",
		connect.WindowStallEvaluating,
		connect.WindowStallPlatformUnreachable,
		connect.WindowStallProvidersUnresponsive,
		connect.WindowStallRateLimited,
		connect.WindowStallAuthFailing,
	}
	for _, previous := range others {
		if !DeviceClockWrongOnStall(previous, clockWrong) {
			t.Errorf("no clock message as the diagnosis turned from %q to %q", previous, clockWrong)
		}
		if CantReachOnStall(previous, clockWrong) {
			t.Errorf("the region prompt as the diagnosis turned from %q to %q", previous, clockWrong)
		}
	}
	if DeviceClockWrongOnStall(clockWrong, clockWrong) {
		t.Error("the clock message repeated while the diagnosis stayed")
	}
	for _, previous := range append(others, clockWrong) {
		for _, stallReason := range others {
			if DeviceClockWrongOnStall(previous, stallReason) {
				t.Errorf("the clock message as the diagnosis turned from %q to %q", previous, stallReason)
			}
		}
	}
}

// The window status carries the device clock's measured skew, to the minute,
// only while it is wrong: ahead positive, behind negative.
func TestWindowStatusDeviceClock(t *testing.T) {
	observe := func(clock *connect.PlatformClock, deviceAhead time.Duration) {
		sendTime := time.Now()
		clock.Observe(time.Now().Add(-deviceAhead), time.Millisecond, sendTime, time.Now())
	}
	for _, c := range []struct {
		deviceAhead time.Duration
		measured    bool
		wrong       bool
		skewMillis  int64
	}{
		{measured: false},
		{deviceAhead: 8 * time.Hour, measured: true, wrong: true, skewMillis: (8 * time.Hour).Milliseconds()},
		{deviceAhead: -8 * time.Hour, measured: true, wrong: true, skewMillis: -(8 * time.Hour).Milliseconds()},
		{deviceAhead: 37*time.Minute + 20*time.Second, measured: true, wrong: true, skewMillis: (37 * time.Minute).Milliseconds()},
		// inside the threshold the clock is right enough
		{deviceAhead: 2 * time.Minute, measured: true},
		// beyond what is applied, still reported
		{deviceAhead: 3 * 24 * time.Hour, measured: true, wrong: true, skewMillis: (3 * 24 * time.Hour).Milliseconds()},
	} {
		clock := connect.NewPlatformClock(nil)
		if c.measured {
			observe(clock, c.deviceAhead)
		}
		windowStatus := &WindowStatus{StallReason: connect.WindowStallEvaluating}
		setWindowStatusDeviceClock(windowStatus, clock)
		if windowStatus.DeviceClockWrong != c.wrong || windowStatus.DeviceClockSkewMillis != c.skewMillis {
			t.Errorf("device %s ahead: wrong %t skew %dms, want %t %dms",
				c.deviceAhead, windowStatus.DeviceClockWrong, windowStatus.DeviceClockSkewMillis, c.wrong, c.skewMillis)
		}
	}
	// a nil clock is no measure
	windowStatus := &WindowStatus{DeviceClockWrong: true, DeviceClockSkewMillis: 1}
	setWindowStatusDeviceClock(windowStatus, nil)
	if windowStatus.DeviceClockWrong || windowStatus.DeviceClockSkewMillis != 0 {
		t.Error("a nil clock reported a skew")
	}
}

// Records every window status the listeners are told.
type testingDeviceClockWindowListener struct {
	stateLock sync.Mutex
	statuses  []WindowStatus
}

func (self *testingDeviceClockWindowListener) WindowStatusChanged(windowStatus *WindowStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.statuses = append(self.statuses, *windowStatus)
}

func (self *testingDeviceClockWindowListener) told() []WindowStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]WindowStatus(nil), self.statuses...)
}

// A device clock measured wrong while connected reaches the listeners with
// the window status at once, with no window event to carry it: the window
// status the device last told is compared under windowStatusLock, as the
// window's events are, and not through a reader's read, which would make the
// last told status unknown at the very change. Also when it is unknown
// already, after a reader read a status the listeners were not told: the
// reader, waiting for a change, hears it.
func TestWindowStatusDeviceClockChangeIsTold(t *testing.T) {
	for _, c := range []struct {
		name          string
		lastToldKnown bool
	}{
		{name: "last told known", lastToldKnown: true},
		{name: "last told unknown", lastToldKnown: false},
	} {
		t.Run(c.name, func(t *testing.T) {
			testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
				device := newTestingFixedIpConnected(t, network)
				synctest.Wait()
				listener := &testingDeviceClockWindowListener{}
				sub := device.device.AddWindowStatusChangeListener(listener)
				t.Cleanup(sub.Close)
				if !c.lastToldKnown {
					func() {
						device.device.windowStatusLock.Lock()
						defer device.device.windowStatusLock.Unlock()
						device.device.lastWindowStatus = nil
					}()
				}

				deviceAhead := 8 * time.Hour
				sendTime := time.Now()
				if !device.device.platformClock.Observe(time.Now().Add(-deviceAhead), time.Millisecond, sendTime, time.Now()) {
					t.Fatal("the sample was refused")
				}
				synctest.Wait()

				told := listener.told()
				if len(told) == 0 {
					t.Fatalf("the device clock measured %s ahead was not told; the window status reads %+v", deviceAhead, *device.device.GetWindowStatus())
				}
				last := told[len(told)-1]
				if !last.DeviceClockWrong || last.DeviceClockSkewMillis != deviceAhead.Milliseconds() {
					t.Fatalf("told wrong %t skew %dms, want true %dms", last.DeviceClockWrong, last.DeviceClockSkewMillis, deviceAhead.Milliseconds())
				}
				if last.ProviderStateAdded != 1 || !last.MinSatisfied {
					t.Fatalf("the status told with the clock is not the connected window's: %+v", last)
				}
			})
		})
	}
}
