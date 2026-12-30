package sdk

import (
	"math/bits"
	"runtime/metrics"
	"testing"
)

// MemoryStats carries the stack a new goroutine starts with, so a host can
// tell from its samples whether the runtime it runs raises that size (the
// adaptive default) or keeps the minimum (a library linked with
// adaptivestackstart=0). It is the runtime's own metric: a power of two, at
// least the 2048-byte minimum.
func TestMemoryStatsReportsTheGoroutineStackStartingSize(t *testing.T) {
	samples := []metrics.Sample{{Name: "/gc/stack/starting-size:bytes"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindUint64 {
		t.Fatal("the runtime has no starting stack size metric")
	}
	want := int64(samples[0].Value.Uint64())
	got := GetMemoryStats().StackStartingByteCount
	if got != want || got < 2048 || bits.OnesCount64(uint64(got)) != 1 {
		t.Fatalf("MemoryStats.StackStartingByteCount = %d, want the runtime's %d, a power of two of at least 2048", got, want)
	}
}
