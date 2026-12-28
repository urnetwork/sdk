//go:build !sidecar_page

package sdk

// device_local_speed_memory.go -- the steps of a speed check pass beside a
// memory limit. The system ends the iOS packet tunnel, and the person's
// connection with it, when its footprint comes near 50 MiB (memory_brake.go).
// That is worse than a test without a result, so while the memory brake is
// engaged a test that the person asked for, Optimize's or the Advanced
// editor's, goes on in the smallest steps it can work with, and an automatic
// run of Optimize ends:
//
//   - Nothing of it runs beside another part of it: one exit is pinged at a
//     time, and the second tries (device_local_speed_second_try.go) follow one
//     another, each with its one connection.
//   - A download asks for the automatic run's 512 KiB, not 4 MiB. No buffer on
//     its way can hold more than what was asked for.
//   - Each step reads the footprint first. From speedStepMemoryByteCount on
//     none starts: the pass waits for the footprint to fall. Past limitTime
//     nothing starts any more, and the pass ends with what it measured.
//   - A round of pings can take longer than the run has left: one exit after
//     the other, 9 s for each that does not answer. It is given up at endTime
//     and says nothing.
//   - In the Advanced editor a provider that the pass had no memory for waits
//     again, as after a stop. It did not fail.

import (
	"context"
	"time"

	"github.com/urnetwork/connect"
)

// No step starts at or above this footprint. 46 MiB: halfway from the 42 at
// which the brake engages to the 50 at which the tunnel is ended, so a step
// that starts below it has 4 MiB for itself and all else that goes on. It is
// not measured on a phone yet: what a step takes there may move it.
const speedStepMemoryByteCount = ByteCount(46 * 1024 * 1024)

// What the device's memory allows a step.
type speedStepMemory struct {
	// the brake is engaged: the smallest step
	low bool
	// too close to the limit for any
	full bool
	// for the log
	footprintByteCount ByteCount
}

type speedStepGateSettings struct {
	// the download and the pings of a small step
	LowDownloadSettings *speedDownloadSettings
	LowPingSettings     *connect.ExitMeasureSettings
	// How often a step that waits reads the memory.
	PollInterval time.Duration
	// While memory is low, no step starts this long before the end of the test,
	// so that the last one is over in time and the test ends with what it
	// measured. A second try takes at most 12 s, 6 to connect and 6 to read.
	LastStepTimeout time.Duration
	// The last round of pings is given up this long before that end.
	EndMargin time.Duration
}

func defaultSpeedStepGateSettings() *speedStepGateSettings {
	return &speedStepGateSettings{
		LowDownloadSettings: defaultSmallSpeedDownloadSettings(),
		LowPingSettings: &connect.ExitMeasureSettings{
			SampleCount:   3,
			SampleTimeout: 3 * time.Second,
			Concurrency:   1,
		},
		PollInterval:    250 * time.Millisecond,
		LastStepTimeout: 15 * time.Second,
		EndMargin:       2 * time.Second,
	}
}

// The gate of a test that started at startTime and is over after timeout,
// positive. The device gives it the memory to read
// (DeviceLocal.armSpeedStepGate).
func newSpeedStepGate(settings *speedStepGateSettings, startTime time.Time, timeout time.Duration) *speedStepGate {
	return &speedStepGate{
		lowDownloadSettings: settings.LowDownloadSettings,
		lowPingSettings:     settings.LowPingSettings,
		pollInterval:        settings.PollInterval,
		limitTime:           startTime.Add(timeout - settings.LastStepTimeout),
		endTime:             startTime.Add(timeout - settings.EndMargin),
	}
}

// Asked before each step of a pass. A nil gate, or one that reads no memory,
// lets every step start as it is.
type speedStepGate struct {
	// reads the memory. nil on a device without a memory brake
	memory func() speedStepMemory
	log    connect.Logger
	// the download and the pings of a small step
	lowDownloadSettings *speedDownloadSettings
	lowPingSettings     *connect.ExitMeasureSettings
	// how often a step that waits reads the memory
	pollInterval time.Duration
	// while memory is low, no step starts from then on
	limitTime time.Time
	// a round of pings that still runs then is given up
	endTime time.Time
}

// Waits until a step may start. low asks for a small one; ok is false when
// none is to start any more.
func (self *speedStepGate) wait(ctx context.Context) (low bool, ok bool) {
	if self == nil || self.memory == nil {
		return false, true
	}
	waited := false
	for {
		memory := self.memory()
		switch {
		case !memory.low && !memory.full:
			return false, true
		case !time.Now().Before(self.limitTime):
			self.logStep("no_further_step", memory)
			return true, false
		case !memory.full:
			self.logStep("small_step", memory)
			return true, true
		}
		if !waited {
			waited = true
			self.logStep("waits", memory)
		}
		select {
		case <-ctx.Done():
			return true, false
		case <-time.After(self.pollInterval):
		}
	}
}

// The settings of the pass's next download, once memory allows it. ok is false
// when none is to start any more.
func (self *deviceSpeedCheckPass) nextDownload(ctx context.Context) (settings *speedDownloadSettings, ok bool) {
	low, ok := self.gate.wait(ctx)
	settings = self.downloadSettings
	if low {
		settings = self.gate.lowDownloadSettings
	}
	if ok {
		self.readsAtMost(settings)
	}
	return settings, ok
}

// A round of pings, nil for one that was given up: the exits it did not reach
// would read as if they did not answer.
func (self *speedStepGate) ping(
	ctx context.Context,
	ping func(ctx context.Context, settings *connect.ExitMeasureSettings) []*connect.ExitMeasurement,
	settings *connect.ExitMeasureSettings,
) []*connect.ExitMeasurement {
	if self == nil || self.memory == nil {
		return ping(ctx, settings)
	}
	pingCtx, cancel := context.WithDeadline(ctx, self.endTime)
	defer cancel()
	measurements := ping(pingCtx, settings)
	if pingCtx.Err() != nil {
		return nil
	}
	return measurements
}

// wait for a step that cannot wait: ok is false when it must not start now.
func (self *speedStepGate) read() (low bool, ok bool) {
	if self == nil || self.memory == nil {
		return false, true
	}
	memory := self.memory()
	return memory.low || memory.full, !memory.full
}

// One line for each step beside the limit, so the log of a phone says what a
// run costs there.
func (self *speedStepGate) logStep(action string, memory speedStepMemory) {
	if self.log != nil {
		self.log.Infof("[speed]memory %s footprint_bytes=%d\n", action, memory.footprintByteCount)
	}
}
