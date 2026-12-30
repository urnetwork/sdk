//go:build !sidecar_page

package sdk

// The device clock: how far it is off URnetwork's, for the app's message
// (owner 2026-12-18: "Server-clock offset + tell the user").
//
// The platform signs each contract with a deadline on its own clock. connect
// measures the platform's clock from the platform's answers to the device's
// own requests and judges every signed deadline on it (connect
// platform_clock.go), so a device whose clock is hours off still connects.
// The clock is still wrong, and other checks fail for it: the extender
// records and seeds, the platform's post-quantum certificates, and other
// apps. So the app tells the user, and how to fix it:
//
//   - WindowStatus.DeviceClockWrong is true while the device clock is measured
//     more than 5 minutes off (connect PlatformClockSettings.SkewThreshold),
//     and WindowStatus.DeviceClockSkewMillis says by how much, positive when
//     the device clock is ahead;
//   - a window that cannot reach the platform on such a device says
//     device-clock-wrong (WindowStatus.StallReason), not
//     platform-unreachable, so the app shows the clock message where it
//     would have offered the connection region picker (DeviceClockWrongOnStall,
//     beside CantReachOnStall in cant_reach.go).
//
// The device's clients share one measure (DeviceLocal.platformClock).

import (
	"time"

	"github.com/urnetwork/connect"
)

// Sets the device clock fields of a window status from the device's measure.
// The skew is to the minute, so the status changes only when the measure
// moves by one.
func setWindowStatusDeviceClock(windowStatus *WindowStatus, clock *connect.PlatformClock) {
	skew := clock.Skew()
	if !skew.Wrong {
		windowStatus.DeviceClockWrong = false
		windowStatus.DeviceClockSkewMillis = 0
		return
	}
	windowStatus.DeviceClockWrong = true
	windowStatus.DeviceClockSkewMillis = skew.DeviceAhead.Round(time.Minute).Milliseconds()
}

// The measure changed: a connected device's window status, which carries it,
// goes to the listeners when its device clock fields changed. Everything else
// in it stays the window monitor's to send. Read and compared under
// windowStatusLock, as the window monitor's events are: this is no reader's
// read (GetWindowStatus), which would leave the listeners' last status unknown
// at the very change it is to send. With it unknown (nil: a reader read
// another, or none was sent yet) the status goes out, as the monitor's next
// one would: a reader waiting for a change hears it.
func (self *DeviceLocal) deviceClockChanged() {
	if self.ctx.Err() != nil {
		return
	}
	var windowStatus *WindowStatus
	changed := false
	func() {
		self.windowStatusLock.Lock()
		defer self.windowStatusLock.Unlock()
		windowStatus = self.readWindowStatus()

		if source := self.windowSource.Load(); source == nil ||
			source.remoteUserNatClient == nil ||
			source.connectionGeneration != windowStatus.ConnectionGeneration {
			return
		}
		if self.lastWindowStatus == nil ||
			self.lastWindowStatus.DeviceClockWrong != windowStatus.DeviceClockWrong ||
			self.lastWindowStatus.DeviceClockSkewMillis != windowStatus.DeviceClockSkewMillis {
			self.lastWindowStatus = windowStatus
			changed = true
		}
	}()
	if changed {
		self.windowStatusChanged(windowStatus)
	}
}
