package sdk

import (
	"runtime"
	"runtime/metrics"
	"testing"

	"github.com/urnetwork/connect"
)

func TestMemoryStatsAllocatorAccounting(t *testing.T) {
	stats := GetMemoryStats()
	if stats.HeapAllocByteCount <= 0 {
		t.Fatalf("HeapAllocByteCount = %d, want positive", stats.HeapAllocByteCount)
	}
	if stats.HeapInuseByteCount < stats.HeapAllocByteCount {
		t.Fatalf(
			"HeapInuseByteCount = %d, below HeapAllocByteCount = %d",
			stats.HeapInuseByteCount,
			stats.HeapAllocByteCount,
		)
	}
	if stats.MallocCount < stats.FreeCount {
		t.Fatalf("MallocCount = %d, below FreeCount = %d", stats.MallocCount, stats.FreeCount)
	}
	if stats.HeapObjectCount != stats.MallocCount-stats.FreeCount {
		t.Fatalf(
			"HeapObjectCount = %d, want mallocs-frees = %d",
			stats.HeapObjectCount,
			stats.MallocCount-stats.FreeCount,
		)
	}
}

func TestMobileMemoryRuntimeSnapshotUsesCallerStorageWithoutAllocation(t *testing.T) {
	var reader mobileMemoryRuntimeReader
	var snapshot mobileMemoryRuntimeSnapshot
	reader.read(&snapshot, nil)
	if allocations := profiledAllocsPerRun(t, 25, func() {
		reader.read(&snapshot, nil)
	}); allocations != 0 {
		t.Fatalf("mobile runtime snapshot allocations/run = %.2f, want 0", allocations)
	}
}

func TestRuntimeTotalByteCountDoesNotAllocate(t *testing.T) {
	runtimeTotalByteCount()
	if allocations := profiledAllocsPerRun(t, 25, func() {
		_ = runtimeTotalByteCount()
	}); allocations != 0 {
		t.Fatalf("runtimeTotalByteCount allocations/run = %.2f, want 0", allocations)
	}
}

func TestPhysicalFootprintRecorderTracksLatestAndPeak(t *testing.T) {
	previousCurrent := mobilePhysicalFootprintCurrent.Load()
	previousPeak := mobilePhysicalFootprintPeak.Load()
	previousPressureArmed := mobilePhysicalPressureArmed.Load()
	previousPressureCount := mobilePhysicalPressureCount.Load()
	t.Cleanup(func() {
		mobilePhysicalFootprintCurrent.Store(previousCurrent)
		mobilePhysicalFootprintPeak.Store(previousPeak)
		mobilePhysicalPressureArmed.Store(previousPressureArmed)
		mobilePhysicalPressureCount.Store(previousPressureCount)
	})
	mobilePhysicalFootprintCurrent.Store(0)
	mobilePhysicalFootprintPeak.Store(0)

	if peak := recordMobilePhysicalFootprint(100); peak != 100 {
		t.Fatalf("first peak = %d, want 100", peak)
	}
	if peak := recordMobilePhysicalFootprint(60); peak != 100 {
		t.Fatalf("lower-sample peak = %d, want 100", peak)
	}
	if current := mobilePhysicalFootprintCurrent.Load(); current != 60 {
		t.Fatalf("latest footprint = %d, want 60", current)
	}
	if peak := recordMobilePhysicalFootprint(-1); peak != 100 {
		t.Fatalf("negative-sample peak = %d, want 100", peak)
	}
	if current := mobilePhysicalFootprintCurrent.Load(); current != 0 {
		t.Fatalf("negative sample was not clamped: %d", current)
	}
	if allocations := profiledAllocsPerRun(t, 1000, func() {
		recordMobilePhysicalFootprint(60)
	}); allocations != 0 {
		t.Fatalf("physical footprint recorder allocations/run = %.2f, want 0", allocations)
	}
}

func TestTrimMemoryDecaysPoolsWithoutShrinkingCapacity(t *testing.T) {
	// The retained free-list bytes are process-wide.
	if runIsolatedLoadTest(t) {
		return
	}
	const mib = int64(1024 * 1024)
	connect.ResizeMessagePools(4*mib, 2*mib)
	connect.ClearMessagePools()
	t.Cleanup(func() {
		connect.ClearMessagePools()
		connect.ResizeMessagePools(
			connect.InitialMessagePoolByteCount/2,
			connect.InitialMessagePoolByteCount/2,
		)
	})

	// Resize splits the 4-MiB packet budget into 1 MiB of 256-byte small
	// roots and 3 MiB of 2-KiB full roots. Fill both classes so this test still
	// exercises decay from the entire configured packet budget.
	const (
		smallPacketSize = 80
		fullPacketSize  = 2048
	)
	messages := make([][]byte, mib/256+3*mib/fullPacketSize)
	for i := int64(0); i < mib/256; i += 1 {
		messages[i] = MessagePoolGetRaw(smallPacketSize)
	}
	for i := mib / 256; i < int64(len(messages)); i += 1 {
		messages[i] = MessagePoolGetRaw(fullPacketSize)
	}
	for _, message := range messages {
		MessagePoolReturn(message)
	}
	before := GetMemoryStats()
	if before.PacketPoolRetainedByteCount != 4*mib {
		t.Fatalf(
			"packet pool retained %d bytes before trim, want %d",
			before.PacketPoolRetainedByteCount,
			4*mib,
		)
	}

	TrimMemory()
	after := GetMemoryStats()
	if after.PacketPoolRetainedByteCount != mib {
		t.Fatalf(
			"packet pool retained %d bytes after trim, want %d",
			after.PacketPoolRetainedByteCount,
			mib,
		)
	}
	if after.PoolCapacityByteCount != before.PoolCapacityByteCount {
		t.Fatalf(
			"pool capacity changed from %d to %d",
			before.PoolCapacityByteCount,
			after.PoolCapacityByteCount,
		)
	}
}

func TestAutomaticTrimSkipsForcedCollectionForTrivialRefill(t *testing.T) {
	// The retained free-list bytes and the forced collection count are
	// process-wide.
	if runIsolatedLoadTest(t) {
		return
	}
	const mib = int64(1024 * 1024)
	connect.ResizeMessagePools(4*mib, 2*mib)
	connect.ClearMessagePools()
	connect.WarmMessagePools()
	t.Cleanup(func() {
		connect.ClearMessagePools()
		connect.ResizeMessagePools(
			connect.InitialMessagePoolByteCount/2,
			connect.InitialMessagePoolByteCount/2,
		)
	})

	messages := make([][]byte, mib/2048+1)
	for i := range messages {
		messages[i] = MessagePoolGetRaw(2048)
	}
	for _, message := range messages {
		MessagePoolReturn(message)
	}
	before := GetMemoryStats()
	if got := trimMemory(false); got != 0 {
		t.Fatalf("automatic trivial trim reported %d bytes, want 0", got)
	}
	after := GetMemoryStats()
	if after.ForcedGCCycleCount != before.ForcedGCCycleCount {
		t.Fatalf(
			"forced GC count changed from %d to %d for a trivial refill",
			before.ForcedGCCycleCount,
			after.ForcedGCCycleCount,
		)
	}
	if after.PacketPoolRetainedByteCount != mib {
		t.Fatalf(
			"packet pool retained %d bytes after cheap prune, want %d",
			after.PacketPoolRetainedByteCount,
			mib,
		)
	}
}

// The non-GC stops of the world so far: runtime.ReadMemStats is one, a
// runtime/metrics read is none.
func runtimeNonGcStopCount(t *testing.T) uint64 {
	t.Helper()
	samples := []metrics.Sample{{Name: "/sched/pauses/total/other:seconds"}}
	metrics.Read(samples)
	if samples[0].Value.Kind() != metrics.KindFloat64Histogram {
		t.Fatal("the runtime does not report its non-GC stops of the world")
	}
	total := uint64(0)
	for _, count := range samples[0].Value.Float64Histogram().Counts {
		total += count
	}
	return total
}

// The storm sampler's 250 ms read stops the world zero times; GetMemoryStats,
// which it replaced, stops it once per call. A stop elsewhere in the process
// could land in one attempt; one inside the read would add 400 to each.
func TestRuntimeMemoryStatsNeverStopTheWorld(t *testing.T) {
	before := runtimeNonGcStopCount(t)
	for range 4 {
		GetMemoryStats()
	}
	if stops := runtimeNonGcStopCount(t) - before; stops < 4 {
		t.Fatalf("4 GetMemoryStats calls stopped the world %d times; the count cannot see ReadMemStats", stops)
	}
	for attempt := 1; ; attempt++ {
		before := runtimeNonGcStopCount(t)
		for range 400 {
			GetRuntimeMemoryStats()
		}
		stops := runtimeNonGcStopCount(t) - before
		if stops == 0 {
			break
		}
		if attempt == 3 {
			t.Fatalf("400 GetRuntimeMemoryStats calls stopped the world %d times", stops)
		}
	}
}

// The metrics-only read reports the detailed getter's total, live heap,
// stacks, goroutines, starting stack and limit, and allocates nothing.
func TestRuntimeMemoryStatsMatchMemoryStatsWithoutAllocation(t *testing.T) {
	runtime.GC()
	cycles := GetMemoryStats().GCCycleCount
	var stats RuntimeMemoryStats
	readRuntimeMemoryStats(&stats)
	detailed := GetMemoryStats()
	if stats.TotalRuntimeByteCount <= 0 || stats.HeapLiveByteCount <= 0 || stats.StackInuseByteCount <= 0 ||
		stats.GcScanStackByteCount <= 0 || stats.GoroutineCount <= 0 || stats.StackStartingByteCount <= 0 ||
		stats.MemoryLimitByteCount != detailed.MemoryLimitByteCount ||
		stats.StackStartingByteCount != detailed.StackStartingByteCount {
		t.Fatalf("runtime memory stats = %+v, detailed %+v", stats, detailed)
	}
	// with no collection between the reads, the live heap is the same GC's
	if detailed.GCCycleCount == cycles && stats.HeapLiveByteCount != detailed.HeapLiveByteCount {
		t.Fatalf("live heap = %d, detailed %d", stats.HeapLiveByteCount, detailed.HeapLiveByteCount)
	}
	if allocations := testing.AllocsPerRun(25, func() { readRuntimeMemoryStats(&stats) }); allocations != 0 {
		t.Fatalf("runtime memory stats allocations/run = %.2f, want 0", allocations)
	}
	if exported := GetRuntimeMemoryStats(); exported.TotalRuntimeByteCount <= 0 {
		t.Fatalf("exported runtime memory stats = %+v", exported)
	}
}
