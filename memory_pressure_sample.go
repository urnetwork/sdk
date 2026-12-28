//go:build !sidecar_page

package sdk

// The packet tunnel samples its memory before and after the release a
// memory-pressure warning asks for (apple PacketTunnelProvider). A sample
// reads Go's allocator statistics, which stops the world, and writes a
// [memory] line to the diagnostic log and to the system log. iOS sends a
// tunnel near its warning line tens of warnings a second (42 in one second on
// 2026-11-13), so a pair per warning stopped the world twice and wrote four
// lines per warning, when the process could least afford either. A pair is
// now taken at most once per pressureSampleSettings.MinInterval, and the pair
// reports how many warnings went unsampled since the pair before it, so the
// [memory] lines still count every warning.

import (
	"sync"
	"time"
)

// Tunes how often a pressure warning is sampled.
type pressureSampleSettings struct {
	// The least time between two sampled warnings. 5 s keeps the first pair
	// of a burst and one every 5 s while the pressure lasts, against up to 42
	// warnings a second. Non-positive samples every warning.
	MinInterval time.Duration
}

func defaultPressureSampleSettings() *pressureSampleSettings {
	return &pressureSampleSettings{
		MinInterval: 5 * time.Second,
	}
}

// Admits the samples of pressure warnings. Safe for concurrent use.
type pressureSampleAdmission struct {
	settings *pressureSampleSettings

	stateLock      sync.Mutex
	lastSampleTime time.Time
	// warnings not sampled since the last that was
	skippedCount int64
}

func newPressureSampleAdmission(settings *pressureSampleSettings) *pressureSampleAdmission {
	return &pressureSampleAdmission{
		settings: settings,
	}
}

// the process's: its pressure warnings and its log are the process's
var processPressureSampleAdmission = newPressureSampleAdmission(defaultPressureSampleSettings())

// Returns whether the warning at now is sampled, and when it is, how many
// were not since the last that was.
func (self *pressureSampleAdmission) admit(now time.Time) (skippedCount int64, admitted bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < self.settings.MinInterval && !self.lastSampleTime.IsZero() && now.Sub(self.lastSampleTime) < self.settings.MinInterval {
		self.skippedCount += 1
		return 0, false
	}
	skippedCount = self.skippedCount
	self.skippedCount = 0
	self.lastSampleTime = now
	return skippedCount, true
}
