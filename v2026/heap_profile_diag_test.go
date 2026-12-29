package sdk

import (
	"encoding/json"
	"runtime"
	"testing"
)

// The capture's memory classes carry the stack bytes the last GC scanned
// beside the goroutines, so a goroutine profile by function can be read
// against them, and every class of the total still has its key.
func TestMemoryClassesJsonForDiagNamesTheStackScanBesideTheClasses(t *testing.T) {
	runtime.GC()
	var classes map[string]uint64
	if err := json.Unmarshal([]byte(MemoryClassesJsonForDiag()), &classes); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"total", "heap_objects", "heap_unused", "heap_free", "heap_released", "heap_stacks",
		"os-stacks", "metadata_mspan_inuse", "metadata_mspan_free", "metadata_mcache_inuse", "metadata_mcache_free",
		"metadata_other", "profiling_buckets", "other", "gc_heap_live", "gc_heap_objects", "gc_scan_stack",
		"sched_goroutines", "goroutines_count"} {
		if _, present := classes[key]; !present {
			t.Fatalf("memory classes lack %q: %v", key, classes)
		}
	}
	if classes["gc_scan_stack"] == 0 || classes["sched_goroutines"] == 0 {
		t.Fatalf("a collection scanned no stack: %v", classes)
	}
}
