//go:build !sidecar_page

package sdk

// device_local_speed_meter.go -- what the automatic run of Optimize
// (device_optimize.go) spends on data, and how it measures a speed with
// little of it.
//
// Nobody tapped for that run, so its data has a hard bound. speedByteBudget
// holds it: a download asks for its bytes before it sends its request and is
// charged for all of them, with their headers, also when it ends early, since
// the rest may be on its way already.
//
// A small download is over before its connection has sped up: across a round
// trip of 100 ms, 512 KiB take about 6 round trips, most of them slow ones,
// and the body over its time reads a fraction of what the exit can carry.
// speedMeter reads the most the exit carried in any one round trip instead
// (at least speedMeterSettings.MinWindow). It ends the download once that says
// enough: fast at FastBytesPerSecond, or slow, still under SlowBytesPerSecond
// after SlowDuration and SlowRoundTripCount round trips with no pause. The
// reading only grows with more bytes, so a fast one stays fast; and past the
// speeding up, a steady exit that far under the line does not cross it.

import (
	"sync"
	"time"
)

type speedMeterSettings struct {
	// The speed is the most of one round trip, and the download ends once it
	// says enough. Else the speed is the body over its time and the whole body
	// is read; the meter only tells of a pause in it.
	EndsEarly bool
	// The shortest stretch a speed is read over. 100 ms: shorter ones read the
	// bursts of the line, not what the exit carries.
	MinWindow time.Duration
	// Reading this, the download ends: the exit is fast.
	FastBytesPerSecond float64
	// Reading under this after SlowDuration and SlowRoundTripCount round
	// trips, whichever is later, it ends: the exit is slow. In 6 round trips
	// a connection sends about 440 KB in one round trip, unless something
	// holds it back.
	SlowBytesPerSecond float64
	SlowDuration       time.Duration
	SlowRoundTripCount int
	// A gap between two reads this long, and longer than PauseRoundTripCount
	// round trips, is a pause: the link may have stopped, not the exit.
	PauseDuration       time.Duration
	PauseRoundTripCount int
}

func defaultSpeedMeterSettings() *speedMeterSettings {
	return &speedMeterSettings{
		EndsEarly:           true,
		MinWindow:           100 * time.Millisecond,
		FastBytesPerSecond:  optimizeFastBytesPerSecond,
		SlowBytesPerSecond:  optimizeFastBytesPerSecond / 4,
		SlowDuration:        750 * time.Millisecond,
		SlowRoundTripCount:  6,
		PauseDuration:       400 * time.Millisecond,
		PauseRoundTripCount: 3,
	}
}

// A read that a stretch may start from: its time, and the bytes up to it.
type speedMeterStart struct {
	time      time.Time
	byteCount int64
}

// One download's speed. A nil meter reads nothing and ends nothing.
type speedMeter struct {
	settings  *speedMeterSettings
	roundTrip time.Duration
	window    time.Duration
	startTime time.Time
	lastTime  time.Time
	byteCount int64
	// the latest start a window back, and those since
	starts []speedMeterStart
	// until then the bytes may have queued in a gap longer than a window, so
	// no stretch starts among them: it would count them without their gap
	queuedEndTime     time.Time
	maxBytesPerSecond float64
	hadPause          bool
}

func newSpeedMeter(settings *speedMeterSettings, roundTrip time.Duration) *speedMeter {
	return &speedMeter{
		settings:  settings,
		roundTrip: roundTrip,
		window:    max(settings.MinWindow, roundTrip, time.Millisecond),
	}
}

// Takes one read of the body. Returns whether the download may end.
func (self *speedMeter) read(readTime time.Time, byteCount int64) bool {
	if self == nil {
		return false
	}
	if self.startTime.IsZero() {
		// these bytes came before the clock started
		self.startTime = readTime
		self.lastTime = readTime
		self.starts = []speedMeterStart{{time: readTime}}
		return false
	}
	gap := readTime.Sub(self.lastTime)
	self.lastTime = readTime
	if self.settings.PauseDuration <= gap && time.Duration(self.settings.PauseRoundTripCount)*self.roundTrip < gap {
		self.hadPause = true
	}
	if self.window < gap {
		self.queuedEndTime = readTime.Add(self.window)
	}
	self.byteCount += byteCount
	first := 0
	for first+1 < len(self.starts) && self.window <= readTime.Sub(self.starts[first+1].time) {
		first += 1
	}
	self.starts = append(self.starts[:0], self.starts[first:]...)
	stretch := max(self.window, readTime.Sub(self.starts[0].time))
	self.maxBytesPerSecond = max(self.maxBytesPerSecond, float64(self.byteCount-self.starts[0].byteCount)/stretch.Seconds())
	if !readTime.Before(self.queuedEndTime) {
		self.starts = append(self.starts, speedMeterStart{time: readTime, byteCount: self.byteCount})
	}

	if !self.settings.EndsEarly {
		return false
	}
	if self.settings.FastBytesPerSecond <= self.maxBytesPerSecond {
		return true
	}
	elapsed := readTime.Sub(self.startTime)
	return !self.hadPause && self.maxBytesPerSecond < self.settings.SlowBytesPerSecond &&
		max(self.settings.SlowDuration, time.Duration(self.settings.SlowRoundTripCount)*self.roundTrip) <= elapsed
}

// The most the exit carried across one window.
func (self *speedMeter) bytesPerSecond() float64 {
	return self.maxBytesPerSecond
}

// Whether a speed may be the pause's rather than the exit's: there was one,
// and the speed is not fast beside it.
func (self *speedMeter) paused(bytesPerSecond float64) bool {
	return self.hadPause && bytesPerSecond < self.settings.FastBytesPerSecond
}

// What the downloads of one run may cost together. Safe for concurrent use; a
// nil budget allows everything.
type speedByteBudget struct {
	stateLock sync.Mutex
	remaining ByteCount
	used      ByteCount
	ended     bool
}

func newSpeedByteBudget(byteCount ByteCount) *speedByteBudget {
	return &speedByteBudget{remaining: max(0, byteCount)}
}

// What a download of byteCount costs: its body and a tenth more for the
// headers around it, those of the tunnel included.
func speedDownloadCost(byteCount int64) ByteCount {
	return ByteCount(byteCount + (byteCount+9)/10)
}

// Charges a download of byteCount; false when it does not fit, charging
// nothing.
func (self *speedByteBudget) take(byteCount int64) bool {
	if self == nil {
		return true
	}
	cost := speedDownloadCost(byteCount)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ended || self.remaining < cost {
		return false
	}
	self.remaining -= cost
	self.used += cost
	return true
}

func (self *speedByteBudget) covers(byteCount int64) bool {
	if self == nil {
		return true
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.ended && speedDownloadCost(byteCount) <= self.remaining
}

// Ends the budget, so a download of a stopped pass that is about to start does
// not, and returns what was used of it.
func (self *speedByteBudget) end() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.ended = true
	return self.used
}
