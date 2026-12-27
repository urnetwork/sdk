package sdk

import (
	"strings"
	"testing"
)

// The iOS extension's [memory] line carries the runtime's own memory beside
// the heap, which the runtime reserve is sized from: goroutine stacks, the
// collector's metadata (GCSys), the runtime's other metadata (OtherSys), span
// structures, the heap's unused span space and GOMAXPROCS, from the sample's
// one statistics read. The fields the line had keep their names and values.
// Before, the line carried only the totals, so a TestFlight log could not
// tell stacks from metadata from slack.
func TestExtensionMemoryLineCarriesTheRuntimeMemoryBesideTheHeap(t *testing.T) {
	stats := &MemoryStats{
		TotalRuntimeByteCount: 31 * 1024 * 1024,
		HeapLiveByteCount:     14 * 1024 * 1024,
		HeapGoalByteCount:     16 * 1024 * 1024,
		MemoryLimitByteCount:  32 * 1024 * 1024,
		GoroutineCount:        412,
		PoolTakenCount:        9,
		PoolReturnedCount:     4,
		StackInuseByteCount:   5 * 1024 * 1024,
		GCSystemByteCount:     4 * 1024 * 1024,
		OtherSystemByteCount:  1536 * 1024,
		MSpanInuseByteCount:   384 * 1024,
		HeapInuseByteCount:    20 * 1024 * 1024,
		HeapAllocByteCount:    15 * 1024 * 1024,
	}
	line := extensionMemoryLine("pressure-before-free", stats, 38*1024*1024, 33*1024*1024, 41*1024*1024, 6, " pressure_skipped=7")
	fields := map[string]string{}
	for _, field := range strings.Fields(line)[1:] {
		key, value, _ := strings.Cut(field, "=")
		fields[key] = value
	}
	for key, want := range map[string]string{
		"event":                "pressure-before-free",
		"go_total_bytes":       "32505856",
		"go_heap_live_bytes":   "14680064",
		"go_heap_goal_bytes":   "16777216",
		"go_limit_bytes":       "33554432",
		"phys_footprint_bytes": "39845888",
		"go_peak_bytes":        "34603008",
		"phys_peak_bytes":      "42991616",
		"goroutines":           "412",
		"pool_held":            "5",
		"go_stack_bytes":       "5242880",
		"go_gc_sys_bytes":      "4194304",
		"go_other_sys_bytes":   "1572864",
		"go_mspan_bytes":       "393216",
		"go_heap_unused_bytes": "5242880",
		"gomaxprocs":           "6",
		"pressure_skipped":     "7",
	} {
		if got, ok := fields[key]; !ok || got != want {
			t.Errorf("the line has %s=%q, want %q: %s", key, got, want, line)
		}
	}
	if !strings.HasPrefix(line, "[memory] event=") || !strings.HasSuffix(line, " pressure_skipped=7") {
		t.Fatalf("the line lost its shape: %s", line)
	}
}
