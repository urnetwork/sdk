//go:build !sidecar_page

package sdk

// The memory brake: a footprint backstop (owner 2026-12-15), with a fast
// startup window (owner 2026-12-17) and the root's measured headroom cap,
// which stays on after the window in a process whose memory limit is the
// device's own (owner 2026-12-19).
//
// The iOS packet tunnel is killed near a 50-MiB phys_footprint, and some of
// what reaches the kill is memory no Go budget sees: native memory beside the
// Go heap, and a burst on top of a heap the collector's CPU limiter lets past
// its soft limit. The admission ledgers bound what they hold; the brake
// watches the footprint itself, which jetsam compares with the limit.
//
// The device samples the process's footprint from the host
// (PhysicalFootprintSource, iOS's TASK_VM_INFO.phys_footprint) every
// memoryBrakeSettings.SampleInterval. A sample at or above EngageByteCount
// engages the brake: the device's transfer root drops to RootFraction of its
// total. TransferMemoryBudget.SetTotalByteCount evicts nothing: owners keep
// what they hold, and the root admits nothing above its lower total until
// releases drain it there, so a transfer in flight keeps flowing inside the
// smaller root while the buffers stop growing. Nothing else is held: no
// window, carrier or dial waits on the brake.
//
// Release has hysteresis. The brake releases only after every sample has been
// at or below ReleaseByteCount for ReleaseHold. The root then returns in
// RestoreStepCount equal steps, one per RestoreStepInterval while the samples
// stay at or below ReleaseByteCount. A sample at or above EngageByteCount
// engages it again from wherever it is.
//
// The startup window. A tunnel start is the burst the steady brake misses:
// the OS hands the new process every flow it held while the tunnel started,
// and the owner's phone (2026-12-17, build 2026.12.16-1126789500) went from a
// Go total of 29-31 MB at tunnel-started to the 50-MB kill in 0.2-0.4 s,
// about 16 MB in 0.3 s, between two of the steady brake's 250-ms samples and
// below its 42-MiB threshold. For StartupDuration after the device's
// construction, while the process has a Go soft limit (SetMemoryLimit, the
// memory budget every host sets), the brake samples every
// StartupSampleInterval and engages on either of two lines sized from that
// limit: the process's Go total (runtime/metrics, total less released) at
// StartupGoTotalEngageFraction of it, or the footprint at
// StartupFootprintEngageFraction of it. Where the host gives no footprint the
// Go total stands in for it. After the window the brake is the steady one
// above, with its own thresholds, as before; a brake the window engaged
// releases by them, and with none, at its first quiet sample.
//
// The measured headroom cap (memory_brake_headroom.go). In the window, and
// after it where the process's soft limit is the device's own (the app handed
// it to the sdk, SetMemoryLimit: the phone and desktop apps, one device a
// process), each sample also caps the root at the room the process's Go total
// leaves under its soft limit, never below half the root, so a process that
// sits near its soft limit holds less in the root while it sits there, and
// the root grows back as the memory frees. After the window the brake samples
// for it every SampleInterval while the process's soft limit stays the
// device's. In a process of many devices, whose host sets the limit itself
// (the hosted proxies), the cap lifts when the window ends, as before.
//
// Every platform runs the same rule; only the budget, and who owns the
// process's memory limit, differ. A process without a Go soft limit has no
// window and no cap, and a device whose settings have no steady threshold
// stops sampling when its window has ended and its process has no soft limit
// that is the device's own.
//
// The sample is a cheap read: the host's kernel read, and runtime/metrics
// (three values, no stop of the world and no allocation). No ReadMemStats,
// and no log line. Only a change of the brake's state, and the end of a
// window that cut the root, log a line.

import (
	"context"
	"encoding/json"
	"math"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// Tunes the device's memory brake. The steady brake's defaults leave it off:
// a platform engages it with a footprint threshold
// (applyIosDeviceLocalSettings). The startup window's and the headroom cap's
// defaults are on for every platform, sized from the process's Go soft limit.
// The sdk's own,
// unexported, so neither the C ABI nor the mobile bindings carry it (the brake
// settings are Go-only, owner 2026-12-15); a host gives the brake only its
// footprint source (DeviceLocal.SetPhysicalFootprintSource).
type memoryBrakeSettings struct {
	// A sampled footprint at or above this engages the brake. Non-positive
	// turns the steady brake off.
	EngageByteCount ByteCount
	// The footprint every sample must stay at or below, for ReleaseHold,
	// before the brake releases. Below EngageByteCount, so a footprint near
	// the threshold does not engage and release by turns. Non-positive: just
	// below EngageByteCount.
	ReleaseByteCount ByteCount
	// How long the footprint must stay at or below ReleaseByteCount before
	// the brake releases. 10 s outlasts a page load and a reconnect, the
	// bursts that reach the threshold. Non-positive releases at the first
	// sample at or below ReleaseByteCount.
	ReleaseHold time.Duration
	// How often the steady brake samples the footprint, and how often the
	// headroom cap samples the Go total after the startup window, in a
	// process whose soft limit is the device's own. 250 ms (4 Hz): a burst
	// that would cross the 8 MiB between the iOS threshold and the kill must
	// allocate it within one interval to get past the brake. Non-positive
	// turns the steady brake and the cap after the window off.
	SampleInterval time.Duration
	// The share of its total the transfer root keeps while the brake is
	// engaged. Half. Outside (0, 1] the root keeps its total.
	RootFraction float64
	// The root returns to its total in this many equal steps, so the growth a
	// released brake lets back in comes a part at a time. 4. Non-positive
	// returns it in one step.
	RestoreStepCount int
	// The least time between two restore steps, during which every sample
	// must stay at or below ReleaseByteCount. 2 s.
	RestoreStepInterval time.Duration

	// How long after the device's construction its startup window lasts.
	// 30 s: the phone's kills came 0.2-0.4 s after tunnel-started, about 1.5
	// s after construction, and the held flows' own retries (a stub
	// resolver's at 1 and 3 s, a TCP SYN's at 1, 3, 7 and 15 s) are over by
	// then. A fixed time rather than "until stable": a phone whose steady Go
	// total sits at its soft limit would never be stable, and the window's
	// fast samples and Go total line would then hold for good. The headroom
	// cap outlasts the window, and holds only while the memory does.
	// Non-positive: no window.
	StartupDuration time.Duration
	// How often the brake samples during the startup window. 50 ms: the
	// phone's start burst rose about 2.7 MB in 50 ms, where 250 ms let 13
	// MB pass between two samples. Non-positive: no window.
	StartupSampleInterval time.Duration
	// During the startup window, a process Go total at or above this share
	// of the Go soft limit engages the brake. 1: past its soft limit the
	// burst is outrunning the collector. Non-positive: the Go total never
	// engages it.
	StartupGoTotalEngageFraction float64
	// During the startup window, the share of the soft limit the Go total
	// must stay at or below to count as quiet. 7/8, the steady brake's gap of
	// an eighth of the 32-MiB budget (42 to 38 MiB).
	StartupGoTotalReleaseFraction float64
	// During the startup window, a footprint at or above this share of the
	// Go soft limit engages the brake, beside EngageByteCount. 9/8, 36 MiB at
	// the iOS tunnel's 32: the footprint ran 1-3 MiB above the Go total at
	// tunnel-started, so this catches memory beside the Go heap, and leaves
	// 14 MiB below the iOS kill where the steady threshold leaves 8.
	// Non-positive: only EngageByteCount.
	StartupFootprintEngageFraction float64
	// During the startup window, the share of the soft limit the footprint
	// must stay at or below to count as quiet. 1, an eighth below the line.
	StartupFootprintReleaseFraction float64

	// How often at most the root's measured headroom
	// (memory_brake_headroom.go) raises the root's admissible total. A sample
	// that lowers it applies at once, so a rise waits this long and a fall
	// none. 100 ms, two of the window's samples; after the window every
	// sample is further apart. Non-positive: every sample.
	HeadroomInterval time.Duration
	// The share of the Go soft limit the headroom leaves free below it, for
	// what grows outside the ledgers between two samples and the collector's
	// lag. 1/16, 2 MiB at 32. Outside [0, 1): no headroom cap, in the window
	// or after it.
	HeadroomMarginFraction float64
	// The least share of its total the headroom leaves the root, so the
	// window's flows keep moving however little room the process has. 1/2,
	// the steady brake's engaged share (RootFraction), 3.83 MiB of the
	// 7.67-MiB root at 32/32. The root holds about 1.5 MiB that never drains
	// (the 1-MiB peer pin store, the provider's local nat) and a 50-KiB
	// envelope per live send sequence, which may take at most half of it
	// (connect SendBufferSettings.SequenceMemoryMaxFraction): on the host's
	// startup flood with the phone's baseline, a floor of 1/8 moved no bytes,
	// 1/4 and 3/8 cut them by 80-90%, and 1/2 kept the window moving while
	// cutting the Go total's peak by 4.3-5 MiB. The exact head of a held
	// sequence and the run above it pass any cut up to the root's total
	// (connect TransferMemoryBudget). Outside (0, 1]: no floor but zero.
	HeadroomRootFloorFraction float64
	// The headroom's admissible total moves in steps of this share of the
	// root's total, rounded down, so a Go total that moves by a few KiB
	// does not resize the root, and wake the receivers that follow it
	// (connect TotalNotify), at every sample. 1/32, 245 KiB at 32/32.
	// Outside (0, 1]: any byte.
	HeadroomRootStepFraction float64

	// While the headroom holds the root at its floor, how often at most the
	// brake collects and returns the process's idle memory to end the cut
	// (memory_brake_headroom_return.go). 2 s: a download that has its root back
	// makes new garbage and is at the floor again within seconds.
	// Non-positive: never.
	HeadroomReturnInterval time.Duration
	// The wait doubles after a return whose room did not last
	// (HeadroomReturnMinRoomDuration), up to this. 30 s, twice a minute, as
	// FreeMemory's releases (freeMemorySettings.MinInterval). At or below
	// HeadroomReturnInterval: it does not double.
	HeadroomReturnMaxInterval time.Duration
	// How long after a return the root has to be off its floor for the next
	// one to come as soon. 500 ms, two samples and a quarter of the wait: near
	// a live heap of 12 MiB at 32 the room of a return lasted three quarters of
	// the wait and downloads ran 60 to 80% faster, near 15.7 it was gone by the
	// next sample. Non-positive: any return lets the next come as soon.
	HeadroomReturnMinRoomDuration time.Duration
}

func defaultMemoryBrakeSettings() *memoryBrakeSettings {
	return &memoryBrakeSettings{
		EngageByteCount:                 0,
		ReleaseByteCount:                0,
		ReleaseHold:                     10 * time.Second,
		SampleInterval:                  250 * time.Millisecond,
		RootFraction:                    0.5,
		RestoreStepCount:                4,
		RestoreStepInterval:             2 * time.Second,
		StartupDuration:                 30 * time.Second,
		StartupSampleInterval:           50 * time.Millisecond,
		StartupGoTotalEngageFraction:    1,
		StartupGoTotalReleaseFraction:   7.0 / 8.0,
		StartupFootprintEngageFraction:  9.0 / 8.0,
		StartupFootprintReleaseFraction: 1,
		HeadroomInterval:                100 * time.Millisecond,
		HeadroomMarginFraction:          1.0 / 16.0,
		HeadroomRootFloorFraction:       1.0 / 2.0,
		HeadroomRootStepFraction:        1.0 / 32.0,
		HeadroomReturnInterval:          2 * time.Second,
		HeadroomReturnMaxInterval:       30 * time.Second,
		HeadroomReturnMinRoomDuration:   500 * time.Millisecond,
	}
}

// Whether the steady brake is on: a footprint threshold and a sample
// interval.
func (self *memoryBrakeSettings) enabled() bool {
	return self != nil && 0 < self.SampleInterval && 0 < self.EngageByteCount
}

// Whether the brake has a startup window. It runs only while the process has
// a Go soft limit to size its lines from.
func (self *memoryBrakeSettings) startupEnabled() bool {
	return self != nil && 0 < self.StartupDuration && 0 < self.StartupSampleInterval
}

// Whether the brake caps the root at the measured headroom after its startup
// window: a margin to size the line from, and an interval to sample at. It
// runs only while the process has a Go soft limit that is the device's own
// (memoryBrake.capsAfterStartup).
func (self *memoryBrakeSettings) headroomEnabled() bool {
	return self != nil && 0 <= self.HeadroomMarginFraction && self.HeadroomMarginFraction < 1 && 0 < self.SampleInterval
}

// PhysicalFootprintSource reads the process's physical footprint, on iOS
// TASK_VM_INFO.phys_footprint, the ledger jetsam compares with the process's
// limit. Zero or negative means unavailable. The device's memory brake calls
// it from its own goroutine every memoryBrakeSettings.SampleInterval, and
// every StartupSampleInterval in its startup window: it must be cheap, and
// must not call back into the device.
type PhysicalFootprintSource interface {
	PhysicalFootprintByteCount() int64
}

type memoryBrakeState uint32

const (
	memoryBrakeReleased memoryBrakeState = iota
	memoryBrakeEngaged
	memoryBrakeRestoring
)

func (self memoryBrakeState) String() string {
	switch self {
	case memoryBrakeEngaged:
		return "engaged"
	case memoryBrakeRestoring:
		return "restoring"
	default:
		return "released"
	}
}

type memoryBrakeTransition uint8

const (
	memoryBrakeNoTransition memoryBrakeTransition = iota
	memoryBrakeEngage
	memoryBrakeRestoreStep
	memoryBrakeRelease
)

func (self memoryBrakeTransition) String() string {
	switch self {
	case memoryBrakeEngage:
		return "engage"
	case memoryBrakeRestoreStep:
		return "restore-step"
	case memoryBrakeRelease:
		return "release"
	default:
		return "none"
	}
}

// The brake keeps its last transitions for a host's diagnostics (the
// Android iOS surrogate's MemoryBrakeJson), so a run reads when it engaged
// and released rather than inferring it from the footprint. It changes
// state a few times a minute at most, and only a transition writes here.
const memoryBrakeEventCapacity = 64

// One transition of the brake: when it was, the footprint sample that made
// it, the process's Go total then (zero when it was not read: outside the
// startup window, where the headroom cap does not stay on after it), and the
// transfer root's total after it.
type memoryBrakeEvent struct {
	// 1 for the brake's first transition, and so on
	Sequence           int64  `json:"sequence"`
	Transition         string `json:"transition"`
	State              string `json:"state"`
	UnixMillis         int64  `json:"unix_millis"`
	FootprintByteCount int64  `json:"footprint_bytes"`
	GoTotalByteCount   int64  `json:"go_total_bytes"`
	RootByteCount      int64  `json:"root_bytes"`
	// the restore step this transition took (1 to RestoreStepCount), zero
	// for an engage
	RestoreStep int `json:"restore_step"`
	// whether the startup window's lines applied to the sample
	Startup bool `json:"startup"`
}

// The brake's state and history: its thresholds, the root's total now and
// in full, how often it engaged, took a restore step and released, and its
// last memoryBrakeEventCapacity transitions, oldest first. The startup
// window's and the headroom's part: whether the window is open, the soft
// limit and untracked memory of the last sample that read them, the
// headroom's cap on the root now (zero for none) and its lowest, in the
// window or after it. A device without a brake reports enabled false and
// nothing else.
type memoryBrakeReport struct {
	Enabled           bool               `json:"enabled"`
	State             string             `json:"state"`
	EngageByteCount   int64              `json:"engage_bytes"`
	ReleaseByteCount  int64              `json:"release_bytes"`
	RootByteCount     int64              `json:"root_bytes"`
	RootFullByteCount int64              `json:"root_full_bytes"`
	EngageCount       int64              `json:"engage_count"`
	RestoreStepCount  int64              `json:"restore_step_count"`
	ReleaseCount      int64              `json:"release_count"`
	TransitionCount   int64              `json:"transition_count"`
	DroppedEventCount int64              `json:"dropped_event_count"`
	Events            []memoryBrakeEvent `json:"events"`

	Startup                  bool  `json:"startup"`
	SoftLimitByteCount       int64 `json:"soft_limit_bytes"`
	UntrackedByteCount       int64 `json:"untracked_bytes"`
	HeadroomRootByteCount    int64 `json:"headroom_root_bytes"`
	HeadroomMinRootByteCount int64 `json:"headroom_min_root_bytes"`
	// how often the process's brakes returned its idle memory while the
	// headroom held a root at its floor, and what they returned
	// (memory_brake_headroom_return.go)
	HeadroomReturnCount     int64 `json:"headroom_return_count"`
	HeadroomReturnByteCount int64 `json:"headroom_returned_bytes"`
}

// One sample of the brake. Negative is unread.
type memoryBrakeSample struct {
	// the host's footprint; in the startup window the Go total where the
	// host gives none
	footprintByteCount ByteCount
	// the process's Go total (runtime/metrics: total less released heap)
	goTotalByteCount ByteCount
	// the process's Go soft limit; zero or negative: none
	softLimitByteCount ByteCount
}

// The lines a sample is compared with. A non-positive engage line is off,
// and its release line then does not hold the brake.
type memoryBrakeLines struct {
	footprintEngageByteCount  ByteCount
	footprintReleaseByteCount ByteCount
	goTotalEngageByteCount    ByteCount
	goTotalReleaseByteCount   ByteCount
	startup                   bool
}

// The brake's decisions, from samples and their times alone, so tests drive
// it with exact times. Not safe for concurrent use: the brake's goroutine
// owns it.
type memoryBrakeCore struct {
	settings *memoryBrakeSettings
	state    memoryBrakeState
	// when the current run of samples at or below the release threshold
	// began; zero while there is none
	quietTime time.Time
	// the restore steps taken, and when the last was
	restoreStep int
	restoreTime time.Time
}

// The footprint every sample must stay at or below to count as quiet, for
// the steady brake.
func (self *memoryBrakeCore) releaseByteCount() ByteCount {
	if 0 < self.settings.ReleaseByteCount {
		return self.settings.ReleaseByteCount
	}
	return self.settings.EngageByteCount - 1
}

// The steady brake's lines: its footprint thresholds, and no Go total.
func (self *memoryBrakeCore) steadyLines() memoryBrakeLines {
	if self.settings.EngageByteCount <= 0 {
		return memoryBrakeLines{}
	}
	return memoryBrakeLines{
		footprintEngageByteCount:  self.settings.EngageByteCount,
		footprintReleaseByteCount: self.releaseByteCount(),
	}
}

// The startup window's lines for a soft limit: each the lower of the steady
// threshold and the soft limit's share, and the Go total's.
func (self *memoryBrakeCore) startupLines(softLimitByteCount ByteCount) memoryBrakeLines {
	settings := self.settings
	share := func(fraction float64) ByteCount {
		if fraction <= 0 {
			return 0
		}
		return ByteCount(math.Ceil(float64(softLimitByteCount) * fraction))
	}
	lower := func(a ByteCount, b ByteCount) ByteCount {
		if a <= 0 {
			return b
		}
		if b <= 0 {
			return a
		}
		return min(a, b)
	}
	lines := self.steadyLines()
	lines.startup = true
	if engage := share(settings.StartupFootprintEngageFraction); 0 < engage {
		lines.footprintEngageByteCount = lower(lines.footprintEngageByteCount, engage)
		lines.footprintReleaseByteCount = lower(lines.footprintReleaseByteCount,
			min(engage-1, share(settings.StartupFootprintReleaseFraction)))
	}
	if engage := share(settings.StartupGoTotalEngageFraction); 0 < engage {
		lines.goTotalEngageByteCount = engage
		lines.goTotalReleaseByteCount = min(engage-1, share(settings.StartupGoTotalReleaseFraction))
	}
	return lines
}

// Takes one footprint sample at now (negative: none was read, which changes
// nothing) against the steady lines, and returns the transition it makes.
func (self *memoryBrakeCore) observe(now time.Time, byteCount ByteCount) memoryBrakeTransition {
	return self.observeSample(now, memoryBrakeSample{footprintByteCount: byteCount, goTotalByteCount: -1}, self.steadyLines())
}

// Takes one sample at now against lines, and returns the transition it
// makes. A sample with nothing read changes nothing.
func (self *memoryBrakeCore) observeSample(now time.Time, sample memoryBrakeSample, lines memoryBrakeLines) memoryBrakeTransition {
	if sample.footprintByteCount < 0 && sample.goTotalByteCount < 0 {
		return memoryBrakeNoTransition
	}
	settings := self.settings
	at := func(byteCount ByteCount, engage ByteCount) bool {
		return 0 < engage && 0 <= byteCount && engage <= byteCount
	}
	if at(sample.footprintByteCount, lines.footprintEngageByteCount) || at(sample.goTotalByteCount, lines.goTotalEngageByteCount) {
		self.quietTime = time.Time{}
		if self.state == memoryBrakeEngaged {
			return memoryBrakeNoTransition
		}
		self.state = memoryBrakeEngaged
		self.restoreStep = 0
		return memoryBrakeEngage
	}
	if self.state == memoryBrakeReleased {
		return memoryBrakeNoTransition
	}
	above := func(byteCount ByteCount, engage ByteCount, release ByteCount) bool {
		return 0 < engage && release < byteCount
	}
	if above(sample.footprintByteCount, lines.footprintEngageByteCount, lines.footprintReleaseByteCount) ||
		above(sample.goTotalByteCount, lines.goTotalEngageByteCount, lines.goTotalReleaseByteCount) {
		// between the two thresholds: neither engages again nor counts as quiet
		self.quietTime = time.Time{}
		return memoryBrakeNoTransition
	}
	if self.quietTime.IsZero() {
		self.quietTime = now
	}
	switch self.state {
	case memoryBrakeEngaged:
		if now.Sub(self.quietTime) < settings.ReleaseHold {
			return memoryBrakeNoTransition
		}
		self.state = memoryBrakeRestoring
		self.restoreStep = 0
		return self.takeRestoreStep(now)
	case memoryBrakeRestoring:
		// a step waits a whole interval of quiet, after the last step and
		// after any rise above the release threshold
		if now.Sub(self.restoreTime) < settings.RestoreStepInterval ||
			now.Sub(self.quietTime) < settings.RestoreStepInterval {
			return memoryBrakeNoTransition
		}
		return self.takeRestoreStep(now)
	}
	return memoryBrakeNoTransition
}

// One restore step, the last of which releases the brake.
func (self *memoryBrakeCore) takeRestoreStep(now time.Time) memoryBrakeTransition {
	self.restoreStep += 1
	self.restoreTime = now
	if max(1, self.settings.RestoreStepCount) <= self.restoreStep {
		self.state = memoryBrakeReleased
		self.restoreStep = 0
		self.quietTime = time.Time{}
		return memoryBrakeRelease
	}
	return memoryBrakeRestoreStep
}

// The share of its total the transfer root keeps now.
func (self *memoryBrakeCore) rootFraction() float64 {
	fraction := self.settings.RootFraction
	if fraction <= 0 || 1 < fraction {
		fraction = 1
	}
	switch self.state {
	case memoryBrakeEngaged:
		return fraction
	case memoryBrakeRestoring:
		stepCount := max(1, self.settings.RestoreStepCount)
		return fraction + (1-fraction)*float64(self.restoreStep)/float64(stepCount)
	default:
		return 1
	}
}

// One device's memory brake, over the device's transfer root. The device
// constructs it and runs it for its life; it is the only writer of the
// root's total. setSource is safe for concurrent use; the rest runs on the
// brake's goroutine.
type memoryBrake struct {
	settings *memoryBrakeSettings
	log      connect.Logger
	// the device's transfer root, and the total the brake restores
	root          *connect.TransferMemoryBudget
	rootByteCount ByteCount
	// the process's footprint gauges, which a sample also feeds
	recordFootprint func(int64)

	source atomic.Pointer[memoryBrakeSource]

	// the end of the startup window: the brake's construction and
	// StartupDuration
	startupEndTime time.Time
	// the process's Go total and Go soft limit (zero or negative: none);
	// readProcessMemory by default
	processMemory func() (totalByteCount ByteCount, softLimitByteCount ByteCount)
	// what the device's ledgers hold now, the root's included; nil counts
	// the root alone
	chargedByteCount func() ByteCount
	// whether the process's Go soft limit, at a sample's value, is the
	// device's own, so the headroom cap stays on after the startup window;
	// the device sets processMemoryLimitOwned. Nil: never, as in a process of
	// many devices.
	processMemoryLimitOwned func(softLimitByteCount ByteCount) bool
	// the device's measured memory backstop, read with the process's memory,
	// so it sees a crossing of its line between two admissions of new work;
	// nil for none
	backstop *connect.MemoryBackstop
	// test only: called on the brake's goroutine after each sample is applied
	testingSampled func(sample memoryBrakeSample, rootTotalByteCount ByteCount)
	// runtime/metrics storage for readProcessMemory, the brake goroutine's
	processMemorySamples [3]metrics.Sample

	core memoryBrakeCore
	// the soft limit of the last read, which decides the next interval
	softLimitByteCount ByteCount
	// the root's total as last set
	rootTotalByteCount ByteCount
	// the headroom's cap on the root, zero for none, and when it last
	// changed
	headroomByteCount  ByteCount
	headroomChangeTime time.Time
	// whether this brake is over each edge that empties the process's pools
	// (memory_brake_pool_trim.go)
	softLimitPoolTrimOver     bool
	headroomFloorPoolTrimOver bool

	// The return of idle memory at the cap's floor
	// (memory_brake_headroom_return.go): the process's returns, what one would
	// take off the Go total (readReturnableMemory by default) and the return
	// itself (runtime/debug.FreeOSMemory by default).
	headroomReturn   *memoryBrakeHeadroomReturn
	returnableMemory func() ByteCount
	returnMemory     func()
	// runtime/metrics storage for readReturnableMemory, the brake goroutine's
	returnableMemorySamples [3]metrics.Sample
	// whether the device's transfers wanted more root than its floor since this
	// brake's last return (noteHeadroomReturnDemand), and what the root had
	// taken in by an earlier sample
	headroomReturnDemand            bool
	headroomReturnReservedByteCount ByteCount
	headroomReturnReservedTime      time.Time
	// the last sample that left the cap a step or more above its floor
	headroomRoomTime time.Time

	state       atomic.Uint32
	engageCount atomic.Int64
	// the startup window's report values, written on the brake's goroutine
	startup                  atomic.Bool
	reportSoftLimitByteCount atomic.Int64
	untrackedByteCount       atomic.Int64
	reportHeadroomByteCount  atomic.Int64
	headroomMinByteCount     atomic.Int64

	// the transitions, written on the brake's goroutine and read by reports
	eventLock        sync.Mutex
	events           [memoryBrakeEventCapacity]memoryBrakeEvent
	transitionCount  int64
	restoreStepCount int64
	releaseCount     int64
}

type memoryBrakeSource struct {
	source PhysicalFootprintSource
}

// A brake for the device's transfer root, nil when the settings leave the
// steady brake, the startup window and the headroom cap off or the device has
// no root. The startup window begins now.
func newMemoryBrake(
	settings *memoryBrakeSettings,
	log connect.Logger,
	root *connect.TransferMemoryBudget,
	recordFootprint func(int64),
) *memoryBrake {
	if root == nil || !settings.enabled() && !settings.startupEnabled() && !settings.headroomEnabled() {
		return nil
	}
	rootByteCount := root.TotalByteCount()
	brake := &memoryBrake{
		settings:           settings,
		log:                log,
		root:               root,
		rootByteCount:      rootByteCount,
		recordFootprint:    recordFootprint,
		core:               memoryBrakeCore{settings: settings},
		rootTotalByteCount: rootByteCount,
	}
	if settings.startupEnabled() {
		brake.startupEndTime = time.Now().Add(settings.StartupDuration)
	}
	brake.processMemory = brake.readProcessMemory
	brake.processMemorySamples = [...]metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
		{Name: "/gc/gomemlimit:bytes"},
	}
	brake.headroomReturn = processMemoryBrakeHeadroomReturn
	brake.headroomReturnReservedByteCount, _ = root.Counts()
	brake.headroomReturnReservedTime = time.Now()
	brake.returnableMemory = brake.readReturnableMemory
	brake.returnMemory = debug.FreeOSMemory
	brake.returnableMemorySamples = [...]metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
	}
	return brake
}

func (self *memoryBrake) setSource(source PhysicalFootprintSource) {
	if self == nil {
		return
	}
	if source == nil {
		self.source.Store(nil)
		return
	}
	self.source.Store(&memoryBrakeSource{source: source})
}

// The process's Go total, the memory its Go soft limit governs, and that
// limit (zero when none is set), from runtime/metrics: no stop of the world
// and no allocation. Runs on the brake's goroutine.
func (self *memoryBrake) readProcessMemory() (totalByteCount ByteCount, softLimitByteCount ByteCount) {
	samples := self.processMemorySamples[:]
	metrics.Read(samples)
	value := func(i int) uint64 {
		if samples[i].Value.Kind() != metrics.KindUint64 {
			return 0
		}
		return samples[i].Value.Uint64()
	}
	total, released, limit := value(0), value(1), value(2)
	if total < released {
		total = released
	}
	totalByteCount = ByteCount(min(total-released, math.MaxInt64))
	if limit < math.MaxInt64 {
		softLimitByteCount = ByteCount(limit)
	}
	return totalByteCount, softLimitByteCount
}

// Whether the startup window's lines apply at now, for a soft limit.
func (self *memoryBrake) inStartup(now time.Time, softLimitByteCount ByteCount) bool {
	return self.settings.startupEnabled() && 0 < softLimitByteCount && now.Before(self.startupEndTime)
}

// The Go soft limit the app last handed the sdk (SetMemoryLimit), zero
// before it has.
var appMemoryLimitByteCount atomic.Int64

// Whether a process's Go soft limit, at softLimitByteCount, is its device's
// own: the limit in force is the one the app handed the sdk
// (SetMemoryLimit). The phone and desktop apps do, at process start, and run
// one device under it. A host of many devices sets the runtime's limit
// itself (runtime/debug.SetMemoryLimit): the hosted proxies, from their
// host's entry, and a provider swarm, from its summed targets; theirs is not
// any one device's. The device's memory brake keeps the root's headroom cap
// on after its startup window only where the limit is its own
// (memory_brake_headroom.go).
func processMemoryLimitOwned(softLimitByteCount ByteCount) bool {
	return 0 < softLimitByteCount && softLimitByteCount == ByteCount(appMemoryLimitByteCount.Load())
}

// Whether the headroom cap stays on after the startup window, for a soft
// limit: the process has one, and it is the device's own
// (memory_brake_headroom.go).
func (self *memoryBrake) capsAfterStartup(softLimitByteCount ByteCount) bool {
	return self.settings.headroomEnabled() && 0 < softLimitByteCount &&
		self.processMemoryLimitOwned != nil && self.processMemoryLimitOwned(softLimitByteCount)
}

// Samples and decides until ctx ends, or until the startup window has ended
// and nothing is left to watch: no steady brake, no soft limit of the
// device's own for the headroom cap, the brake released and the root's cap
// lifted. The wait between samples reuses one timer: a time.After per sample,
// four a second for the device's life, allocated a timer and its channel each
// time, about 260 bytes nothing charged
// (TestMemoryBoundScratchDeviceMemoryBrakeSampleIos).
func (self *memoryBrake) run(ctx context.Context) {
	defer self.leavePoolTrimEdges()
	if self.settings.startupEnabled() || self.settings.headroomEnabled() {
		_, self.softLimitByteCount = self.processMemory()
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		now := time.Now()
		interval := self.settings.SampleInterval
		switch {
		case self.inStartup(now, self.softLimitByteCount):
			interval = self.settings.StartupSampleInterval
		case self.settings.enabled():
		case self.capsAfterStartup(self.softLimitByteCount):
			// no steady brake: the headroom cap samples while the process
			// has a soft limit that is the device's own
		case self.core.state != memoryBrakeReleased || 0 < self.headroomByteCount ||
			self.settings.startupEnabled() && now.Before(self.startupEndTime):
			// no steady brake: a brake the window engaged still releases, its
			// cap still lifts, and a window waits for a soft limit
			if interval <= 0 {
				interval = self.settings.StartupSampleInterval
			}
		default:
			return
		}
		timer.Reset(interval)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			self.step(time.Now())
		}
	}
}

// Takes one sample at now and applies it. Runs on the brake's goroutine.
func (self *memoryBrake) step(now time.Time) {
	sample := memoryBrakeSample{footprintByteCount: -1, goTotalByteCount: -1}
	if self.settings.startupEnabled() && now.Before(self.startupEndTime) || self.capsAfterStartup(self.softLimitByteCount) ||
		self.core.state != memoryBrakeReleased {
		// in the window, for the headroom cap after it, and while a brake is
		// to release: a brake with no steady lines releases on any sample read
		sample.goTotalByteCount, sample.softLimitByteCount = self.processMemory()
		self.softLimitByteCount = sample.softLimitByteCount
		self.backstop.Over()
	}
	self.applySoftLimitPoolTrim(sample)
	startup := self.inStartup(now, sample.softLimitByteCount)
	sample.footprintByteCount = self.sample()
	if startup && sample.footprintByteCount < 0 {
		// no footprint from the host: the Go total stands in for it
		sample.footprintByteCount = sample.goTotalByteCount
	}
	self.apply(now, sample, startup)
	self.applyHeadroomReturn(now, sample)
}

// The footprint now, or -1 when the host gives none.
func (self *memoryBrake) sample() ByteCount {
	source := self.source.Load()
	if source == nil {
		return -1
	}
	byteCount := source.source.PhysicalFootprintByteCount()
	if byteCount <= 0 {
		return -1
	}
	if self.recordFootprint != nil {
		self.recordFootprint(byteCount)
	}
	return byteCount
}

// The footprint now, for a reader that is not the brake; false when the host
// gives none. Records nothing.
func (self *memoryBrake) footprint() (ByteCount, bool) {
	source := self.source.Load()
	if source == nil {
		return 0, false
	}
	byteCount := source.source.PhysicalFootprintByteCount()
	return max(0, byteCount), 0 < byteCount
}

// Applies one footprint sample against the steady lines. Runs on the
// brake's goroutine.
func (self *memoryBrake) observe(now time.Time, byteCount ByteCount) {
	self.apply(now, memoryBrakeSample{footprintByteCount: byteCount, goTotalByteCount: -1}, false)
}

// Applies one sample: the transition it makes, the headroom's cap, and the
// root's total from both. Runs on the brake's goroutine.
func (self *memoryBrake) apply(now time.Time, sample memoryBrakeSample, startup bool) {
	lines := self.core.steadyLines()
	if startup {
		lines = self.core.startupLines(sample.softLimitByteCount)
	}
	transition := self.core.observeSample(now, sample, lines)
	windowEnded := self.applyHeadroom(now, sample, startup)
	self.applyHeadroomFloorPoolTrim()
	if transition != memoryBrakeNoTransition {
		self.state.Store(uint32(self.core.state))
	}
	rootByteCount := ByteCount(math.Ceil(float64(self.rootByteCount) * self.core.rootFraction()))
	if 0 < self.headroomByteCount {
		rootByteCount = min(rootByteCount, self.headroomByteCount)
	}
	if rootByteCount != self.rootTotalByteCount || transition != memoryBrakeNoTransition {
		self.rootTotalByteCount = rootByteCount
		self.root.SetTotalByteCount(rootByteCount)
	}
	if windowEnded {
		self.log.Infof(
			"[memory]startup window ended lowest_headroom_root_bytes=%d engages=%d root_bytes=%d\n",
			self.headroomMinByteCount.Load(),
			self.engageCount.Load(),
			rootByteCount,
		)
	}
	if self.testingSampled != nil {
		self.testingSampled(sample, rootByteCount)
	}
	if transition == memoryBrakeNoTransition {
		return
	}
	event := self.recordTransition(transition, now, sample, rootByteCount, startup)
	// the extension's memory report counts it and writes itself
	// (memory_report.go)
	noteExtensionMemoryReportBrakeTransition(event)
	switch transition {
	case memoryBrakeEngage:
		self.engageCount.Add(1)
		self.log.Infof(
			"[memory]brake engaged phys_footprint_bytes=%d go_total_bytes=%d startup=%t root_bytes=%d\n",
			sample.footprintByteCount,
			sample.goTotalByteCount,
			startup,
			rootByteCount,
		)
	case memoryBrakeRestoreStep:
		self.log.Infof(
			"[memory]brake restoring step=%d/%d phys_footprint_bytes=%d root_bytes=%d\n",
			self.core.restoreStep,
			max(1, self.settings.RestoreStepCount),
			sample.footprintByteCount,
			rootByteCount,
		)
	case memoryBrakeRelease:
		self.log.Infof(
			"[memory]brake released phys_footprint_bytes=%d root_bytes=%d\n",
			sample.footprintByteCount,
			rootByteCount,
		)
	}
}

// Keeps one transition in the bounded history, and returns it. Runs on the
// brake's goroutine, after the transition's state and root total are set.
func (self *memoryBrake) recordTransition(
	transition memoryBrakeTransition,
	now time.Time,
	sample memoryBrakeSample,
	rootByteCount ByteCount,
	startup bool,
) memoryBrakeEvent {
	self.eventLock.Lock()
	defer self.eventLock.Unlock()
	self.transitionCount += 1
	switch transition {
	case memoryBrakeRestoreStep:
		self.restoreStepCount += 1
	case memoryBrakeRelease:
		self.restoreStepCount += 1
		self.releaseCount += 1
	}
	event := memoryBrakeEvent{
		Sequence:           self.transitionCount,
		Transition:         transition.String(),
		State:              self.core.state.String(),
		UnixMillis:         now.UnixMilli(),
		FootprintByteCount: sample.footprintByteCount,
		GoTotalByteCount:   max(0, sample.goTotalByteCount),
		RootByteCount:      rootByteCount,
		Startup:            startup,
	}
	if transition != memoryBrakeEngage {
		// the release is the last restore step; the core has reset its count
		event.RestoreStep = max(1, self.settings.RestoreStepCount)
		if transition == memoryBrakeRestoreStep {
			event.RestoreStep = self.core.restoreStep
		}
	}
	self.events[(self.transitionCount-1)%memoryBrakeEventCapacity] = event
	return event
}

// The brake's report (memoryBrakeReport). Safe for concurrent use; a nil
// brake, a device whose settings leave it off, reports enabled false.
func (self *memoryBrake) report() memoryBrakeReport {
	if self == nil {
		return memoryBrakeReport{State: "off", Events: []memoryBrakeEvent{}}
	}
	report := memoryBrakeReport{
		Enabled:                  true,
		State:                    memoryBrakeState(self.state.Load()).String(),
		EngageByteCount:          self.settings.EngageByteCount,
		ReleaseByteCount:         self.core.releaseByteCount(),
		RootByteCount:            self.root.TotalByteCount(),
		RootFullByteCount:        self.rootByteCount,
		EngageCount:              self.engageCount.Load(),
		Startup:                  self.startup.Load(),
		SoftLimitByteCount:       self.reportSoftLimitByteCount.Load(),
		UntrackedByteCount:       self.untrackedByteCount.Load(),
		HeadroomRootByteCount:    self.reportHeadroomByteCount.Load(),
		HeadroomMinRootByteCount: self.headroomMinByteCount.Load(),
		HeadroomReturnCount:      self.headroomReturn.returnCount.Load(),
		HeadroomReturnByteCount:  self.headroomReturn.returnByteCount.Load(),
	}
	self.eventLock.Lock()
	defer self.eventLock.Unlock()
	report.TransitionCount = self.transitionCount
	report.RestoreStepCount = self.restoreStepCount
	report.ReleaseCount = self.releaseCount
	kept := min(self.transitionCount, memoryBrakeEventCapacity)
	report.DroppedEventCount = self.transitionCount - kept
	report.Events = make([]memoryBrakeEvent, 0, kept)
	for sequence := self.transitionCount - kept + 1; sequence <= self.transitionCount; sequence += 1 {
		report.Events = append(report.Events, self.events[(sequence-1)%memoryBrakeEventCapacity])
	}
	return report
}

// The brake's state now: released, engaged or restoring, or off for a
// device without a brake. One atomic read.
func (self *memoryBrake) stateName() string {
	if self == nil {
		return "off"
	}
	return memoryBrakeState(self.state.Load()).String()
}

// The device's brake report as one JSON object (memoryBrakeReport), for the
// Android surrogate's diagnostics (MemoryBrakeJson).
func (self *DeviceLocal) memoryBrakeJson() string {
	encoded, err := json.Marshal(self.memoryBrake.report())
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// The brake's state and how often it has engaged, for diagnostics and tests.
func (self *memoryBrake) snapshot() (state memoryBrakeState, engageCount int64) {
	if self == nil {
		return memoryBrakeReleased, 0
	}
	return memoryBrakeState(self.state.Load()), self.engageCount.Load()
}

// SetPhysicalFootprintSource gives the device's memory brake the process's
// physical footprint to sample (memoryBrakeSettings.SampleInterval, and
// StartupSampleInterval in its startup window). The iOS packet tunnel passes
// its TASK_VM_INFO read once it has the device. Nil stops the samples, but
// in the startup window the Go total stands in for them. A device without a
// brake ignores it.
func (self *DeviceLocal) SetPhysicalFootprintSource(source PhysicalFootprintSource) {
	self.memoryBrake.setSource(source)
}
