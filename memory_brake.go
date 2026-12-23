//go:build !sidecar_page

package sdk

// The memory brake: a footprint backstop (owner 2026-12-15).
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
// The sample is a cheap kernel read through the host: no ReadMemStats, and no
// log line. Only a change of the brake's state logs a line.

import (
	"context"
	"math"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// Tunes the device's memory brake. The defaults leave it off: a platform
// engages it with a footprint threshold (applyIosDeviceLocalSettings). The
// sdk's own, unexported, so neither the C ABI nor the mobile bindings carry it
// (the brake settings are Go-only, owner 2026-12-15); a host gives the brake
// only its footprint source (DeviceLocal.SetPhysicalFootprintSource).
type memoryBrakeSettings struct {
	// A sampled footprint at or above this engages the brake. Non-positive
	// turns the brake off.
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
	// How often the brake samples the footprint. 250 ms (4 Hz): a burst that
	// would cross the 8 MiB between the iOS threshold and the kill must
	// allocate it within one interval to get past the brake. Non-positive
	// turns the brake off.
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
}

func defaultMemoryBrakeSettings() *memoryBrakeSettings {
	return &memoryBrakeSettings{
		EngageByteCount:     0,
		ReleaseByteCount:    0,
		ReleaseHold:         10 * time.Second,
		SampleInterval:      250 * time.Millisecond,
		RootFraction:        0.5,
		RestoreStepCount:    4,
		RestoreStepInterval: 2 * time.Second,
	}
}

func (self *memoryBrakeSettings) enabled() bool {
	return self != nil && 0 < self.SampleInterval && 0 < self.EngageByteCount
}

// PhysicalFootprintSource reads the process's physical footprint, on iOS
// TASK_VM_INFO.phys_footprint, the ledger jetsam compares with the process's
// limit. Zero or negative means unavailable. The device's memory brake calls
// it from its own goroutine every memoryBrakeSettings.SampleInterval: it must
// be cheap, and must not call back into the device.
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

// The footprint every sample must stay at or below to count as quiet.
func (self *memoryBrakeCore) releaseByteCount() ByteCount {
	if 0 < self.settings.ReleaseByteCount {
		return self.settings.ReleaseByteCount
	}
	return self.settings.EngageByteCount - 1
}

// Takes one footprint sample at now (negative: none was read, which changes
// nothing) and returns the transition it makes.
func (self *memoryBrakeCore) observe(now time.Time, byteCount ByteCount) memoryBrakeTransition {
	if byteCount < 0 {
		return memoryBrakeNoTransition
	}
	settings := self.settings
	if 0 < settings.EngageByteCount && settings.EngageByteCount <= byteCount {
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
	if self.releaseByteCount() < byteCount {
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
// constructs it and runs it for its life. setSource is safe for concurrent
// use; the rest runs on the brake's goroutine.
type memoryBrake struct {
	settings *memoryBrakeSettings
	log      connect.Logger
	// the device's transfer root, and the total the brake restores
	root          *connect.TransferMemoryBudget
	rootByteCount ByteCount
	// the process's footprint gauges, which a sample also feeds
	recordFootprint func(int64)

	source atomic.Pointer[memoryBrakeSource]

	core memoryBrakeCore

	state       atomic.Uint32
	engageCount atomic.Int64
}

type memoryBrakeSource struct {
	source PhysicalFootprintSource
}

// A brake for the device's transfer root, nil when the settings leave it off
// or the device has no root.
func newMemoryBrake(
	settings *memoryBrakeSettings,
	log connect.Logger,
	root *connect.TransferMemoryBudget,
	recordFootprint func(int64),
) *memoryBrake {
	if !settings.enabled() || root == nil {
		return nil
	}
	return &memoryBrake{
		settings:        settings,
		log:             log,
		root:            root,
		rootByteCount:   root.TotalByteCount(),
		recordFootprint: recordFootprint,
		core:            memoryBrakeCore{settings: settings},
	}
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

// Samples and decides until ctx ends.
func (self *memoryBrake) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(self.settings.SampleInterval):
			self.observe(time.Now(), self.sample())
		}
	}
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

// Applies one sample. Runs on the brake's goroutine.
func (self *memoryBrake) observe(now time.Time, byteCount ByteCount) {
	transition := self.core.observe(now, byteCount)
	if transition == memoryBrakeNoTransition {
		return
	}
	self.state.Store(uint32(self.core.state))
	rootByteCount := ByteCount(math.Ceil(float64(self.rootByteCount) * self.core.rootFraction()))
	self.root.SetTotalByteCount(rootByteCount)
	switch transition {
	case memoryBrakeEngage:
		self.engageCount.Add(1)
		self.log.Infof(
			"[memory]brake engaged phys_footprint_bytes=%d root_bytes=%d\n",
			byteCount,
			rootByteCount,
		)
	case memoryBrakeRestoreStep:
		self.log.Infof(
			"[memory]brake restoring step=%d/%d phys_footprint_bytes=%d root_bytes=%d\n",
			self.core.restoreStep,
			max(1, self.settings.RestoreStepCount),
			byteCount,
			rootByteCount,
		)
	case memoryBrakeRelease:
		self.log.Infof(
			"[memory]brake released phys_footprint_bytes=%d root_bytes=%d\n",
			byteCount,
			rootByteCount,
		)
	}
}

// The brake's state and how often it has engaged, for diagnostics and tests.
func (self *memoryBrake) snapshot() (state memoryBrakeState, engageCount int64) {
	if self == nil {
		return memoryBrakeReleased, 0
	}
	return memoryBrakeState(self.state.Load()), self.engageCount.Load()
}

// SetPhysicalFootprintSource gives the device's memory brake the process's
// physical footprint to sample (memoryBrakeSettings.SampleInterval). The iOS
// packet tunnel passes its TASK_VM_INFO read once it has the device. Nil
// stops the samples. A device without a brake ignores it.
func (self *DeviceLocal) SetPhysicalFootprintSource(source PhysicalFootprintSource) {
	self.memoryBrake.setSource(source)
}
