//go:build !sidecar_page

package sdk

// The device's measured memory backstop (connect memory_backstop.go; owner
// 2026-12-17: "the budget can't work if it doesn't count the real memory
// usage", direction "both": every operation charged its measured cost, and a
// measured backstop behind the charges).
//
// Before the device admits new work it reads the process's heap objects plus
// goroutine stacks, and while they are over the backstop's line:
//   - a new flow's first packet and a new DNS question are dropped at the
//     device's packet entry (device_local_flow_opener.go), and their senders
//     retry;
//   - a carrier dial of its windows or its provider waits its turn in the
//     connect ledger, one at a time (connect transport_dial_memory.go);
//   - an API request of its strategy waits its turn in the connect ledger,
//     one at a time (connect ClientStrategy.SetMemoryBackstop).
//
// The reading that crosses the line also empties the process's pools of the
// buffers they hold free, once a crossing (owner 2026-12-20, "Count, trim over
// line"; connect pool_retained.go). The memory brake reads the backstop too,
// each time it reads the process's memory (every 50 ms in the startup window,
// every 250 ms after it where the process's soft limit is the device's own,
// memoryBrake.step), so a line crossed by traffic already admitted, and a
// reading back under it, are seen with no new work asking.
// The brake also empties the pools when the Go total crosses the soft limit
// and when its headroom cap reaches its floor (memory_brake_pool_trim.go).
//
// The line. The soft limit the device runs under is its Go total's budget,
// which the runtime reserve shares with the ledgers
// (DeviceLocalSettings.RuntimeReserveByteCount). The reserve holds three
// things: goroutine stacks, the runtime's metadata, and the heap's free and
// unused spans. The backstop reads the stacks with the heap objects, so the
// line is the soft limit less the reserve's part that is not stacks, a share
// of it (memoryBackstopSettings.ReserveNotStackFraction, a half):
//
//	line = soft limit - reserve * ReserveNotStackFraction
//
// At the iOS packet tunnel's 32/32 (soft limit 32 MiB, reserve 14 MiB) that is
// 25 MiB. The numbers behind it, at that profile:
//   - healthy steady state, under it: the surrogate phones' connected censuses
//     (connect MEMSTEADY.md) held 10.5-12.2 MiB of heap objects and 3.3 MiB of
//     stacks, 13.9-15.5 MiB, beside 11.5-14 MiB of the runtime's own classes
//     (span slack 5.0-5.9, free 1.0-1.4, metadata and the rest 6.1-6.7). With
//     those the soft limit's collection runs at about 32 - 13 = 19 MiB of heap
//     objects and stacks, so the garbage between two collections tops out
//     there, 6 MiB under the line, and a steady state never reaches it. The
//     host's startup harness without a ballast peaks at 16 MiB.
//   - the kill, well over it: iOS kills the extension at a 50-MB (47.7-MiB)
//     footprint, about a 45-MiB Go total with its 1-3 MiB of native memory,
//     or 31-33 MiB of heap objects and stacks beside those 12-14 MiB. The
//     line leaves 6-8 MiB for the work already admitted when it is crossed,
//     and for the collector to catch up, the runtime reserve's headroom.
//
// Every platform runs the same rule, sized from its budget: a device without
// a runtime reserve has its line at its soft limit, and one without a soft
// limit has no backstop. The soft limit is the device's
// (RuntimeSoftLimitByteCount), or else the process's at construction
// (SetMemoryLimit); a hosted proxy's process limit is in GiB, so its line is
// the process's, not its devices' 32-MiB targets.

import (
	"math"
	"runtime/debug"
	"time"

	"github.com/urnetwork/connect"
)

// Tunes the device's memory backstop. The sdk's own, unexported, like the
// brake's: neither the C ABI nor the mobile bindings carry it.
type memoryBackstopSettings struct {
	// The share of the runtime reserve the line leaves under the soft limit:
	// the reserve's part that is not goroutine stacks, which the backstop
	// does not read. A half: the reserve's 14 MiB at 32/32 held 4.9 MiB of
	// stacks connected and 7.5 at a switch's peak (applyIosDeviceLocalSettings).
	// Outside [0, 1]: a half.
	ReserveNotStackFraction float64
	// How long one reading stands for every admission (connect
	// MemoryBackstopSettings.MeasureInterval). 10 ms. Non-positive reads at
	// every admission.
	MeasureInterval time.Duration
	// How often a dial or an API request waiting on the backstop looks again
	// (connect MemoryBackstopSettings.WaitInterval). 50 ms.
	WaitInterval time.Duration
	// The log lines of what is dropped over the line
	// (device_local_flow_drop_log.go).
	DropLog flowDropLogSettings
	// Turns the backstop off. False.
	Disabled bool
}

func defaultMemoryBackstopSettings() *memoryBackstopSettings {
	return &memoryBackstopSettings{
		ReserveNotStackFraction: 0.5,
		MeasureInterval:         10 * time.Millisecond,
		WaitInterval:            50 * time.Millisecond,
		DropLog:                 defaultFlowDropLogSettings(),
	}
}

// The backstop's line for a device's settings, and a process soft limit to
// fall back on: 0 for no backstop.
func memoryBackstopLineByteCount(settings *DeviceLocalSettings, processSoftLimitByteCount ByteCount) ByteCount {
	backstop := settings.memoryBackstop
	if backstop == nil || backstop.Disabled {
		return 0
	}
	softLimit := ByteCount(settings.RuntimeSoftLimitByteCount)
	if softLimit <= 0 {
		softLimit = processSoftLimitByteCount
	}
	if softLimit <= 0 || softLimit == math.MaxInt64 {
		return 0
	}
	fraction := backstop.ReserveNotStackFraction
	if fraction < 0 || 1 < fraction {
		fraction = defaultMemoryBackstopSettings().ReserveNotStackFraction
	}
	reserve := max(0, ByteCount(settings.RuntimeReserveByteCount))
	line := softLimit - ByteCount(math.Ceil(float64(reserve)*fraction))
	return max(0, line)
}

// The device's backstop, nil for none.
func newDeviceMemoryBackstop(settings *DeviceLocalSettings) *connect.MemoryBackstop {
	line := memoryBackstopLineByteCount(settings, ByteCount(debug.SetMemoryLimit(-1)))
	if line <= 0 {
		return nil
	}
	backstopSettings := connect.DefaultMemoryBackstopSettings()
	backstopSettings.LineByteCount = line
	backstopSettings.MeasureInterval = settings.memoryBackstop.MeasureInterval
	backstopSettings.WaitInterval = settings.memoryBackstop.WaitInterval
	backstopSettings.Measure = settings.testingMemoryBackstopMeasure
	return connect.NewMemoryBackstop(backstopSettings)
}
