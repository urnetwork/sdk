//go:build !sidecar_page

package sdk

// The extension's [memory] line (memory_stats_ios_extension.go), formatted
// here so tests outside the ios_extension build read it.

import (
	"fmt"
)

// The [memory] line of one sample: Go's runtime accounting, the kernel's
// phys_footprint, and the runtime's own memory beside the heap, which the
// device's runtime reserve covers (DeviceLocalSettings.RuntimeReserveByteCount):
// goroutine stacks, the collector's and the runtime's other metadata, span
// structures, the heap's unused span space, and the processors the runtime
// runs on, which the per-processor metadata grows with. Every value comes from
// the one statistics read the sample already makes. suffix is appended.
func extensionMemoryLine(
	event string,
	stats *MemoryStats,
	physicalFootprintByteCount int64,
	goPeakByteCount int64,
	physicalPeakByteCount int64,
	goMaxProcs int,
	suffix string,
) string {
	poolHeldCount := max(int64(0), stats.PoolTakenCount-stats.PoolReturnedCount)
	return fmt.Sprintf(
		"[memory] event=%s go_total_bytes=%d go_heap_live_bytes=%d go_heap_goal_bytes=%d go_limit_bytes=%d phys_footprint_bytes=%d go_peak_bytes=%d phys_peak_bytes=%d goroutines=%d pool_held=%d go_stack_bytes=%d go_gc_sys_bytes=%d go_other_sys_bytes=%d go_mspan_bytes=%d go_heap_unused_bytes=%d gomaxprocs=%d%s",
		event,
		stats.TotalRuntimeByteCount,
		stats.HeapLiveByteCount,
		stats.HeapGoalByteCount,
		stats.MemoryLimitByteCount,
		max(int64(0), physicalFootprintByteCount),
		goPeakByteCount,
		physicalPeakByteCount,
		stats.GoroutineCount,
		poolHeldCount,
		stats.StackInuseByteCount,
		stats.GCSystemByteCount,
		stats.OtherSystemByteCount,
		stats.MSpanInuseByteCount,
		max(int64(0), stats.HeapInuseByteCount-stats.HeapAllocByteCount),
		goMaxProcs,
		suffix,
	)
}
