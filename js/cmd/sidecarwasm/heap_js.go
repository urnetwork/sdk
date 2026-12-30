//go:build js && wasm && (sidecar_http || sidecar_page)

// The Worker's heap budget (sidecar §18.4). Linear memory never shrinks, and the collector lets a heap double before
// its next cycle, so what one large save leaves behind stays with the tab. The runtime's soft memory limit counts what
// the runtime mapped and not the wasm's data, which is what the budget counts, and collects sooner as the heap nears
// it. A heap that needs more still gets it: above the budget the limit follows the heap, looked at after each cycle.
// A limit that stayed below what is live would start the next cycle at once, and where each cycle marks to its end
// before the program goes on (GODEBUG=gcstoptheworld=1, which a Worker's program starts with), the program would hardly
// get a turn.

package main

import (
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync/atomic"
)

type pageHeapSettings struct {
	// The heap's budget above the wasm's data; 0 or less leaves the runtime's own.
	ByteCount int64
	// What a heap beyond its budget may grow by before the next cycle, in percent of what is live.
	RoomPercent int64
}

func defaultPageHeapSettings() *pageHeapSettings {
	return &pageHeapSettings{ByteCount: 64 * 1024 * 1024, RoomPercent: 25}
}

// The runtime's numbers that pageHeap.follow reads, in this order.
var pageHeapMetricNames = [...]string{
	"/gc/heap/live:bytes",
	"/memory/classes/total:bytes",
	"/memory/classes/heap/released:bytes",
	"/memory/classes/heap/free:bytes",
	"/memory/classes/heap/objects:bytes",
}

// The program's heap, held to its settings.
type pageHeap struct {
	settings *pageHeapSettings
	released atomic.Bool

	// the finalizers' alone, which run one after another
	limitByteCount int64
	samples        []metrics.Sample
}

// What nothing holds, so that each cycle finds it.
type pageHeapCycle struct {
	heap *pageHeap
}

// Holds the program's heap to settings, until release gives it the limit back that it had.
func holdPageHeap(settings *pageHeapSettings) (release func()) {
	if settings.ByteCount <= 0 {
		return func() {}
	}
	heap := &pageHeap{
		settings:       settings,
		limitByteCount: settings.ByteCount,
		samples:        make([]metrics.Sample, len(pageHeapMetricNames)),
	}
	for i, name := range pageHeapMetricNames {
		heap.samples[i].Name = name
	}
	// The runtime makes its table of numbers at the first read, some fifty pieces of it, and under a limit that stands
	// below what is live each of them would start a cycle: the first look at a heap that needs more would wait for them all.
	metrics.Read(heap.samples)
	previousByteCount := debug.SetMemoryLimit(settings.ByteCount)
	heap.watch()
	return func() {
		heap.released.Store(true)
		debug.SetMemoryLimit(previousByteCount)
	}
}

// Follows the heap after the next cycle and each one behind it.
func (self *pageHeap) watch() {
	runtime.SetFinalizer(&pageHeapCycle{heap: self}, func(cycle *pageHeapCycle) {
		if cycle.heap.released.Load() {
			return
		}
		cycle.heap.follow()
		cycle.heap.watch()
	})
}

// Sets the limit for the heap as the last cycle left it.
func (self *pageHeap) follow() {
	metrics.Read(self.samples)
	byteCounts := [len(pageHeapMetricNames)]int64{}
	for i, sample := range self.samples {
		byteCounts[i] = int64(sample.Value.Uint64())
	}
	live, held, free, objects := byteCounts[0], byteCounts[1]-byteCounts[2], byteCounts[3], byteCounts[4]
	if limitByteCount := self.settings.limitByteCount(live, held, held-free-objects); limitByteCount != self.limitByteCount {
		self.limitByteCount = limitByteCount
		debug.SetMemoryLimit(limitByteCount)
	}
}

// The limit for a heap with live bytes in use, where the runtime holds held bytes in all, less what it gave back, and
// other bytes of them can't be objects: the budget, or the more that this heap needs. The runtime takes what it holds
// past its limit off the heap's next goal, so the limit is never less than that, and comes down as it gives memory back.
func (self *pageHeapSettings) limitByteCount(live int64, held int64, other int64) int64 {
	return max(self.ByteCount, held, other+live+live/100*self.RoomPercent)
}
