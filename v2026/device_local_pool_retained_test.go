package sdk

// What the process's pools hold free is in the device's memory, and goes when
// the device's memory backstop trips (owner 2026-12-20, "Count, trim over
// line"; connect pool_retained.go). Each test runs in a process of its own: the
// pools are the process's.

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// An iOS packet tunnel device that does nothing on its own while a test
// reads it: no provider. The provider dials its carriers from the device's
// start and again after each failure, and each dial reserves in the dial
// ledger (400 KiB for an H1 dial) and the carriers' budget, counts in the dial
// ledger, and takes and gives back message pool buffers, so the device's
// totals and the pools move by up to 1.5 MiB between two reads; under -race,
// slower, the dials overlapped the reads of one test in four. Nothing else in
// the device moves its ledgers or the pools until the test asks.
func poolRetainedTestStillDevice(t *testing.T, configure func(settings *DeviceLocalSettings)) *DeviceLocal {
	t.Helper()
	return scratchDeviceNewIosDevice(t, scratchDeviceNewSpace(t), scratchDeviceKeyMaterial(t), func(settings *DeviceLocalSettings) {
		settings.AllowProvider = false
		if configure != nil {
			configure(settings)
		}
	})
}

// Sizes the message pools as the iOS packet tunnel does (SetMemoryLimit at 32
// MiB: 384 buffers of 2048 bytes and 80 of 12288), and empties them.
func poolRetainedTestSizePools() {
	connect.ResizeMessagePoolsForMemoryBudget(iosPacketTunnelMemoryTargetByteCount)
	connect.ClearMessagePools()
}

// Leaves count free buffers of byteCount bytes in the message pools, as
// traffic that had them in flight at once does.
func poolRetainedTestFill(byteCount int, count int) {
	messages := [][]byte{}
	for range count {
		messages = append(messages, connect.MessagePoolGet(byteCount))
	}
	for _, message := range messages {
		connect.MessagePoolReturn(message)
	}
}

// The free buffers of the message pools' class of byteCount bytes.
func poolRetainedTestFree(t *testing.T, byteCount int) int {
	t.Helper()
	for _, stats := range connect.GetMessagePoolClassStats() {
		if stats.Size == byteCount {
			return stats.Retained
		}
	}
	t.Fatalf("the message pools have no class of %d bytes", byteCount)
	return 0
}

// The device counts what the pools hold free: buffers traffic gives back move
// its memory total, its memory report's, the startup trace's ledger total and
// the charged bytes its memory brake's headroom takes as tracked, each by the
// buffers' bytes, and emptied pools move them back. Root cause: none of them
// counted the pools, which held 1.0 to 1.9 MiB on the phones of 2026-12-20 at
// the Go total's peaks, and the brake took them for the runtime's untracked
// memory.
func TestDeviceLocalCountsWhatThePoolsHoldFree(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	device := poolRetainedTestStillDevice(t, nil)
	if device.memoryBrake == nil || device.memoryBrake.chargedByteCount == nil {
		t.Fatal("the device has no memory brake reading its ledgers")
	}
	const pools = "pools, by their payload sizes"
	read := func() map[string]int64 {
		var report struct {
			Ledger struct {
				TotalByteCount int64 `json:"total_bytes"`
			} `json:"ledger"`
		}
		encoded, err := json.Marshal(memoryReport{Ledger: device.memoryReportView().Ledger})
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(encoded, &report); err != nil {
			t.Fatal(err)
		}
		var sample startupTraceDeviceSample
		device.startupTraceDeviceSample(&sample)
		return map[string]int64{
			"memory total":                  device.MemoryUsed().TotalByteCount,
			"memory report's total":         report.Ledger.TotalByteCount,
			"startup trace's ledger total":  sample.ledgerByteCount,
			"memory brake's charged memory": int64(device.memoryBrake.chargedByteCount()),
			pools:                           int64(connect.GetMessagePoolAggregateStats().RetainedByteCount),
		}
	}
	// the larger classes, which an idle device does not touch
	poolRetainedTestSizePools()
	empty := read()
	poolRetainedTestFill(2048, 300)
	poolRetainedTestFill(12288, 60)
	full := read()
	connect.ClearMessagePools()
	cleared := read()
	payloadByteCount := full[pools] - empty[pools]
	if payloadByteCount < 300*2048+60*12288 {
		t.Fatalf("the pools hold %d bytes of payloads, want at least the %d given back", payloadByteCount, 300*2048+60*12288)
	}
	for name := range full {
		if name == pools {
			continue
		}
		// a buffer's slot in the heap is up to an eighth past its payload,
		// and the lists have their arrays
		if moved := full[name] - empty[name]; moved < payloadByteCount || payloadByteCount*5/4 < moved {
			t.Errorf("DEVICE_MEMORY_MISSES_THE_POOLS: the device's %s moved by %d when the pools came to hold %d free", name, moved, payloadByteCount)
		}
		if moved := full[name] - cleared[name]; moved < payloadByteCount || payloadByteCount*5/4 < moved {
			t.Errorf("DEVICE_MEMORY_MISSES_THE_POOLS: the device's %s moved by %d when the pools let go of %d", name, moved, payloadByteCount)
		}
	}
}

// The device's memory brake reads the backstop with each of its samples, so a
// line crossed by work already admitted empties the pools, once a crossing,
// with no new flow, question, dial or request to ask it; and a reading back
// under the line is seen too and arms the next crossing. Root cause: only new
// work read the backstop, so a steady download crossed the line, and came back
// under it, unseen.
func TestDeviceLocalEmptiesThePoolsWhenTheBackstopTripsWithNoNewWork(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	const mib = memoryBrakeTestMib
	const line = 25 * mib
	process := &memoryBrakeTestProcess{}
	process.softLimitByteCount.Store(32 * mib)
	process.goTotalByteCount.Store(16 * mib)
	var reading atomic.Int64
	sampled := make(chan struct{})
	done := make(chan struct{})
	// no provider dials to read the backstop: only the brake reads it
	device := poolRetainedTestStillDevice(t, func(settings *DeviceLocalSettings) {
		settings.testingMemoryBackstopMeasure = func() ByteCount { return ByteCount(reading.Load()) }
		settings.testingProcessMemory = process.read
		settings.testingMemoryBrakeSampled = func(sample memoryBrakeSample, rootTotalByteCount ByteCount) {
			select {
			case sampled <- struct{}{}:
			case <-done:
			}
		}
	})
	defer close(done)
	if backstop := device.transferMemory.memoryBackstop(); backstop == nil || backstop.LineByteCount() != line {
		t.Fatalf("the device's backstop has a line of %d, want %d", backstop.LineByteCount(), int64(line))
	}
	// the brake's next two samples, so one whole one started after now
	sample := func() {
		for range 2 {
			<-sampled
		}
	}
	// a class an idle device does not touch
	const byteCount = 12288
	const count = 60
	require := func(when string, want int) {
		t.Helper()
		if free := poolRetainedTestFree(t, byteCount); free != want {
			t.Fatalf("DEVICE_BACKSTOP_TRIP_UNSEEN: %s the pools hold %d free buffers of %d bytes, want %d", when, free, byteCount, want)
		}
	}
	reading.Store(line)
	sample()
	poolRetainedTestSizePools()
	poolRetainedTestFill(byteCount, count)
	sample()
	require("at the line", count)
	for range 2 {
		reading.Store(line + 1)
		sample()
		require("after the crossing", 0)
		poolRetainedTestFill(byteCount, count)
		for range 3 {
			sample()
		}
		require("over the line after the crossing", count)
		reading.Store(line)
		sample()
		require("back at the line", count)
	}
}
