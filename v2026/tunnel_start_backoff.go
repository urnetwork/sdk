//go:build !js && !ios_extension

// The pace at which an app starts its VPN tunnel again.
//
// While the user wants the VPN, an app starts its tunnel again when the
// tunnel stops on its own. A tunnel that stops as it starts made that a loop
// with no end: on 2026-12-15 an iOS packet tunnel went over its memory limit
// at every startup, and the app started it again about 5 s after each stop,
// 88 times in 12 minutes, each start spending the phone's memory and battery
// and making new system objects in the app. Android reset its retry counts on
// every start the system accepted, so a tunnel that stopped as it started was
// retried at the first, shortest step forever.
//
// The rule, the same on every app: a start that does not stay connected for
// StableUptimeMillis is a failure, and each failure in a row makes the next
// start wait longer. The user's intent never changes: the VPN stays wanted,
// and is started again at the slower pace, never disconnected for the user.
// After FailingCount failures in a row the app says so, with the time of the
// next start, and offers a start now.
//
// On windows and linux the tunnel lives in a system service, and the app never
// starts it again on its own: a start there is always the user's. What starts
// again by itself is the service process, which its service manager restarts
// after it stops, at this pace: the Windows service's failure actions and the
// systemd unit's RestartSec, RestartSteps and RestartMaxDelaySec carry these
// defaults, and a run that stays up starts their count over. Those apps report
// each service run here (a run starts and connects when the app reaches the
// service, and stops when the service goes away), so that Failing says when
// the service keeps stopping.
package sdk

import (
	"math"
	"sync"
	"time"
)

// The restart pace of TunnelStartBackoff. Exported to gomobile and the c abi.
type TunnelStartBackoffSettings struct {
	// The wait before the start that follows the first failure, in
	// milliseconds. Each further failure in a row doubles the wait. 5 s, the
	// pace the iOS app restarted at, and the macOS app provider's first
	// restart wait. Non-positive starts again at once after every failure,
	// with no backoff.
	InitialDelayMillis int64 `json:"initial_delay_millis"`
	// The longest wait, in milliseconds: the doubling stops here, so a tunnel
	// that fails for hours is still retried this often. 5 minutes, as the
	// macOS app provider. Non-positive has no bound.
	MaxDelayMillis int64 `json:"max_delay_millis"`
	// How long a start must stay connected to count as a success, in
	// milliseconds. A run this long ends the failures in a row, so its stop
	// starts again at once. 5 minutes: a tunnel that stops within minutes of
	// each start is still backed off. Non-positive counts every connect as a
	// success.
	StableUptimeMillis int64 `json:"stable_uptime_millis"`
	// After this many failures in a row the app tells the user (Failing). 3:
	// the first failures are often one bad network moment. Non-positive never
	// tells.
	FailingCount int `json:"failing_count"`
}

// A new instance on every call. Exported to gomobile and the c abi.
func DefaultTunnelStartBackoffSettings() *TunnelStartBackoffSettings {
	return &TunnelStartBackoffSettings{
		InitialDelayMillis: (5 * time.Second).Milliseconds(),
		MaxDelayMillis:     (5 * time.Minute).Milliseconds(),
		StableUptimeMillis: (5 * time.Minute).Milliseconds(),
		FailingCount:       3,
	}
}

// When an app may start its tunnel again. The app reports what it does and
// sees, with the time in unix milliseconds:
//   - SetWanted with the user's intent. A change starts over: the user's own
//     connect starts at once.
//   - Reset when the user asks for a start now (a Reconnect tap).
//   - Started when the app starts the tunnel. A start opens a run.
//   - Connected when the tunnel reports it is connected, as often as it does.
//     The first report of a run is its connect time.
//   - Stopped when the tunnel reports it stopped, as often as it does. The
//     first report ends the run: a success when it stayed connected for
//     StableUptimeMillis, else one more failure in a row. A start while a
//     run is open ends it the same way first.
//
// StartDelayMillis is how long the app waits before a start it makes on its
// own; the app starts when it is 0. Failing is whether the app tells the user
// that the tunnel keeps stopping, and NextStartTimeUnixMilli when the app
// will start it next.
//
// Safe for concurrent use.
type TunnelStartBackoff struct {
	settings *TunnelStartBackoffSettings

	stateLock sync.Mutex
	wanted    bool
	// whether a start is running: started, and not yet stopped
	runOpen bool
	// the first connected report of the open run, 0 before it
	runConnectTimeUnixMilli int64
	// failures in a row
	failureCount int
	// when the last failure ended its run; the wait runs from here
	failureTimeUnixMilli int64
}

// Exported to gomobile and the c abi.
func NewTunnelStartBackoffWithDefaults() *TunnelStartBackoff {
	return NewTunnelStartBackoff(DefaultTunnelStartBackoffSettings())
}

// A nil `settings` uses the defaults. Exported to gomobile and the c abi.
func NewTunnelStartBackoff(settings *TunnelStartBackoffSettings) *TunnelStartBackoff {
	if settings == nil {
		settings = DefaultTunnelStartBackoffSettings()
	}
	// a copy, so the caller's settings may change without a lock
	settingsCopy := *settings
	return &TunnelStartBackoff{
		settings: &settingsCopy,
	}
}

// The user's intent for the VPN. A change starts over.
func (self *TunnelStartBackoff) SetWanted(wanted bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.wanted == wanted {
		return
	}
	self.wanted = wanted
	self.resetLocked()
}

// The user asked for a start now: the failures in a row start over.
func (self *TunnelStartBackoff) Reset() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	self.resetLocked()
}

func (self *TunnelStartBackoff) resetLocked() {
	self.failureCount = 0
	self.failureTimeUnixMilli = 0
	// a run in progress is not counted: the user set its failure aside
	self.runOpen = false
	self.runConnectTimeUnixMilli = 0
}

// The app started the tunnel.
func (self *TunnelStartBackoff) Started(nowUnixMilli int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.runOpen {
		// a start over a run that did not report its stop: the app replaced it
		self.endRunLocked(nowUnixMilli)
	}
	self.runOpen = true
	self.runConnectTimeUnixMilli = 0
}

// The tunnel reported that it is connected.
func (self *TunnelStartBackoff) Connected(nowUnixMilli int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.runOpen && self.runConnectTimeUnixMilli == 0 {
		self.runConnectTimeUnixMilli = nowUnixMilli
	}
}

// The tunnel reported that it stopped.
func (self *TunnelStartBackoff) Stopped(nowUnixMilli int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.runOpen {
		self.endRunLocked(nowUnixMilli)
	}
}

// Judges the open run as it ends at `nowUnixMilli`.
func (self *TunnelStartBackoff) endRunLocked(nowUnixMilli int64) {
	if self.runStableLocked(nowUnixMilli) {
		self.failureCount = 0
		self.failureTimeUnixMilli = 0
	} else {
		self.failureCount += 1
		self.failureTimeUnixMilli = nowUnixMilli
	}
	self.runOpen = false
	self.runConnectTimeUnixMilli = 0
}

// Whether the open run has stayed connected for the stable uptime by
// `nowUnixMilli`.
func (self *TunnelStartBackoff) runStableLocked(nowUnixMilli int64) bool {
	if !self.runOpen || self.runConnectTimeUnixMilli == 0 {
		return false
	}
	return self.settings.StableUptimeMillis <= nowUnixMilli-self.runConnectTimeUnixMilli
}

// The failures in a row a run that is still connected has not yet ended:
// one that has stayed connected for the stable uptime has ended them.
func (self *TunnelStartBackoff) failureCountLocked(nowUnixMilli int64) int {
	if self.runStableLocked(nowUnixMilli) {
		return 0
	}
	return self.failureCount
}

// The wait after `failureCount` failures in a row, in milliseconds.
func (self *TunnelStartBackoff) delayMillisLocked(failureCount int) int64 {
	if failureCount <= 0 || self.settings.InitialDelayMillis <= 0 {
		return 0
	}
	delayMillis := self.settings.InitialDelayMillis
	for range failureCount - 1 {
		if 0 < self.settings.MaxDelayMillis && self.settings.MaxDelayMillis <= delayMillis {
			break
		}
		if math.MaxInt64/2 < delayMillis {
			// the next doubling overflows
			break
		}
		delayMillis *= 2
	}
	if 0 < self.settings.MaxDelayMillis && self.settings.MaxDelayMillis < delayMillis {
		delayMillis = self.settings.MaxDelayMillis
	}
	return delayMillis
}

// The wait after `failureCount` failures in a row, in milliseconds: the
// schedule itself, apart from any run. The desktop apps check their service
// manager's restart pace against it.
func (self *TunnelStartBackoff) DelayMillisAfterFailures(failureCount int) int64 {
	// the settings never change after construction
	return self.delayMillisLocked(failureCount)
}

// The time of the next start the app makes on its own, in unix milliseconds:
// the last failure's time plus the wait. 0 when it may start at once.
func (self *TunnelStartBackoff) nextStartTimeUnixMilliLocked(nowUnixMilli int64) int64 {
	failureCount := self.failureCountLocked(nowUnixMilli)
	delayMillis := self.delayMillisLocked(failureCount)
	if delayMillis == 0 {
		return 0
	}
	if math.MaxInt64-self.failureTimeUnixMilli < delayMillis {
		// a wait with no bound past the end of time
		return math.MaxInt64
	}
	return self.failureTimeUnixMilli + delayMillis
}

// How long to wait from `nowUnixMilli` before a start the app makes on its
// own, in milliseconds; 0 starts now.
func (self *TunnelStartBackoff) StartDelayMillis(nowUnixMilli int64) int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	nextStartTimeUnixMilli := self.nextStartTimeUnixMilliLocked(nowUnixMilli)
	if nextStartTimeUnixMilli <= nowUnixMilli {
		return 0
	}
	return nextStartTimeUnixMilli - nowUnixMilli
}

// When the app starts the tunnel next on its own, in unix milliseconds; 0
// when it starts at once.
func (self *TunnelStartBackoff) NextStartTimeUnixMilli(nowUnixMilli int64) int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	nextStartTimeUnixMilli := self.nextStartTimeUnixMilliLocked(nowUnixMilli)
	if nextStartTimeUnixMilli <= nowUnixMilli {
		return 0
	}
	return nextStartTimeUnixMilli
}

// The failures in a row as of `nowUnixMilli`.
func (self *TunnelStartBackoff) FailureCount(nowUnixMilli int64) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.failureCountLocked(nowUnixMilli)
}

// Whether the app tells the user that the tunnel keeps stopping as it
// starts: FailingCount failures in a row while the VPN is wanted, and no
// connected run since. A run that connects ends the notice; a stop before
// the stable uptime brings it back.
func (self *TunnelStartBackoff) Failing(nowUnixMilli int64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if !self.wanted || self.settings.FailingCount <= 0 {
		return false
	}
	if self.runOpen && self.runConnectTimeUnixMilli != 0 {
		return false
	}
	return self.settings.FailingCount <= self.failureCountLocked(nowUnixMilli)
}
