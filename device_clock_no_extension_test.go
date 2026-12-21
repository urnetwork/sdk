//go:build !ios_extension

// The tests of device_clock_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_clock_test.go
// builds there.
package sdk

import (
	"testing"
	"testing/synctest"
	"time"
)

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
