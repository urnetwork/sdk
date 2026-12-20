package sdk

import (
	"encoding/json"
	"runtime"
	"runtime/metrics"
	"sync"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestMobileMemoryRuntimeReaderConcurrent(t *testing.T) {
	reader := &mobileMemoryRuntimeReader{}
	budget := connect.DefaultPlatformTransportBudget()
	var workers sync.WaitGroup
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range 40 {
				var snapshot mobileMemoryRuntimeSnapshot
				reader.read(&snapshot, budget)
				if snapshot.totalByteCount <= 0 || snapshot.transportBudgetTotalByteCount <= 0 {
					t.Error("concurrent runtime reader returned an incomplete sample")
				}
			}
		}()
	}
	workers.Wait()
}

func TestMobileMemorySamplerIsBoundedOrderedAndDrainable(t *testing.T) {
	sampler := &mobileMemorySampler{}
	for i := 0; i < mobileMemorySampleCapacity+3; i += 1 {
		sampler.record(mobileMemorySample{UnixMillis: int64(i)})
	}
	batch := sampler.take()
	if got := len(batch.Samples); got != mobileMemorySampleCapacity {
		t.Fatalf("sample count = %d, want %d", got, mobileMemorySampleCapacity)
	}
	if batch.Dropped != 3 {
		t.Fatalf("dropped = %d, want 3", batch.Dropped)
	}
	if got := batch.Samples[0].UnixMillis; got != 3 {
		t.Fatalf("oldest retained sample = %d, want 3", got)
	}
	if got := batch.Samples[len(batch.Samples)-1].UnixMillis; got != mobileMemorySampleCapacity+2 {
		t.Fatalf("newest retained sample = %d, want %d", got, mobileMemorySampleCapacity+2)
	}
	empty := sampler.take()
	if len(empty.Samples) != 0 || empty.Dropped != 0 {
		t.Fatalf("second drain = %+v, want empty", empty)
	}
}

func TestMobileMemorySamplerRecordAllocatesNothing(t *testing.T) {
	sampler := &mobileMemorySampler{}
	sample := mobileMemorySample{GoTotalByteCount: 123}
	if allocations := testing.AllocsPerRun(1000, func() {
		sampler.record(sample)
	}); allocations != 0 {
		t.Fatalf("record allocations/run = %.2f, want 0", allocations)
	}
}

func TestTakeMemorySamplesJsonIsOneValidBatch(t *testing.T) {
	device := &DeviceLocal{memorySampler: &mobileMemorySampler{}}
	device.memorySampler.record(mobileMemorySample{
		GoTotalByteCount:                       42,
		PackHandoffSaturationCount:             7,
		PackHandoffDepthGrowCount:              3,
		PackHandoffDeepenedFlows:               2,
		PackHandoffAdaptiveMaxDepth:            96,
		PackHandoffAdaptiveMaxBytes:            192 * 1024,
		PlatformH1ReceiveQueueDropCount:        5,
		PlatformH1ReceiveQueueDropByteCount:    12 * 1024,
		PlatformH1ReceiveBackpressureCount:     7,
		PlatformH1ReceiveBackpressureByteCount: 24 * 1024,
		AckPendingResendPreemptCount:           11,
		ProviderPackHandoffDropCount:           13,
		ProviderPackHandoffDropByteCount:       17,
		ProviderPackHandoffWaitCount:           19,
		ProviderPackHandoffWaitSuccess:         23,
		ProviderPackHandoffMaxCount:            29,
		ProviderPackHandoffMaxByteCount:        31,
		ProviderAckRouteWriteCount:             37,
		ProviderAckRouteWriteBlockedCount:      41,
		ProviderAckRouteWriteErrorCount:        43,
		ProviderAckRouteWriteWaitNanos:         47,
		ProviderAckRouteWriteMaxWaitNanos:      53,
		ProviderInitialWriteCount:              59,
		ProviderInitialFrameCount:              61,
		ProviderInitialMessageByteCount:        67,
		ProviderTimeoutResendWriteCount:        71,
		ProviderAckPendingResendPreemptCount:   73,
		ProviderCarrierChangeWriteCount:        79,
		ProviderSelectiveGapWriteCount:         83,
		ProviderAckTailProbeWriteCount:         89,
		ProviderCumulativeProbeWriteCount:      97,
		ProviderRecoveryWriteErrorCount:        101,
	})
	var batch mobileMemorySampleBatch
	if err := json.Unmarshal([]byte(device.TakeMemorySamplesJson()), &batch); err != nil {
		t.Fatalf("decode sample batch: %v", err)
	}
	if batch.Schema != mobileMemorySampleSchema || len(batch.Samples) != 1 ||
		batch.Samples[0].GoTotalByteCount != 42 ||
		batch.Samples[0].PackHandoffSaturationCount != 7 ||
		batch.Samples[0].PackHandoffDepthGrowCount != 3 ||
		batch.Samples[0].PackHandoffDeepenedFlows != 2 ||
		batch.Samples[0].PackHandoffAdaptiveMaxDepth != 96 ||
		batch.Samples[0].PackHandoffAdaptiveMaxBytes != 192*1024 ||
		batch.Samples[0].PlatformH1ReceiveQueueDropCount != 5 ||
		batch.Samples[0].PlatformH1ReceiveQueueDropByteCount != 12*1024 ||
		batch.Samples[0].PlatformH1ReceiveBackpressureCount != 7 ||
		batch.Samples[0].PlatformH1ReceiveBackpressureByteCount != 24*1024 ||
		batch.Samples[0].AckPendingResendPreemptCount != 11 ||
		batch.Samples[0].ProviderPackHandoffDropCount != 13 ||
		batch.Samples[0].ProviderPackHandoffDropByteCount != 17 ||
		batch.Samples[0].ProviderPackHandoffWaitCount != 19 ||
		batch.Samples[0].ProviderPackHandoffWaitSuccess != 23 ||
		batch.Samples[0].ProviderPackHandoffMaxCount != 29 ||
		batch.Samples[0].ProviderPackHandoffMaxByteCount != 31 ||
		batch.Samples[0].ProviderAckRouteWriteCount != 37 ||
		batch.Samples[0].ProviderAckRouteWriteBlockedCount != 41 ||
		batch.Samples[0].ProviderAckRouteWriteErrorCount != 43 ||
		batch.Samples[0].ProviderAckRouteWriteWaitNanos != 47 ||
		batch.Samples[0].ProviderAckRouteWriteMaxWaitNanos != 53 ||
		batch.Samples[0].ProviderInitialWriteCount != 59 ||
		batch.Samples[0].ProviderInitialFrameCount != 61 ||
		batch.Samples[0].ProviderInitialMessageByteCount != 67 ||
		batch.Samples[0].ProviderTimeoutResendWriteCount != 71 ||
		batch.Samples[0].ProviderAckPendingResendPreemptCount != 73 ||
		batch.Samples[0].ProviderCarrierChangeWriteCount != 79 ||
		batch.Samples[0].ProviderSelectiveGapWriteCount != 83 ||
		batch.Samples[0].ProviderAckTailProbeWriteCount != 89 ||
		batch.Samples[0].ProviderCumulativeProbeWriteCount != 97 ||
		batch.Samples[0].ProviderRecoveryWriteErrorCount != 101 {
		t.Fatalf("sample batch = %+v", batch)
	}
}

func TestMobileDeviceMemorySampleHotPathDoesNotAllocate(t *testing.T) {
	settings := DefaultDeviceLocalSettings()
	resendQueueBudget := connect.NewTransferMemoryBudget(2048)
	if !resendQueueBudget.TryReserve(111) {
		t.Fatal("reserve test resend queue budget")
	}
	defer resendQueueBudget.Release(111)
	receiveQueueBudget := connect.NewTransferMemoryBudget(4096)
	if !receiveQueueBudget.TryReserve(222) {
		t.Fatal("reserve test receive queue budget")
	}
	defer receiveQueueBudget.Release(222)
	packQueueBudget := connect.NewTransferMemoryBudget(1024)
	if !packQueueBudget.TryReserve(321) {
		t.Fatal("reserve test pack queue budget")
	}
	defer packQueueBudget.Release(321)
	settings.ClientSettings.SendBufferSettings.ResendQueueBudget = resendQueueBudget
	settings.ClientSettings.ReceiveBufferSettings.ReceiveQueueBudget = receiveQueueBudget
	settings.ClientSettings.ReceiveBufferSettings.PackQueueBudget = packQueueBudget
	device := &DeviceLocal{
		settings:                      settings,
		dnsMemoryTarget:               connect.NewMemoryTarget(1024),
		memorySampler:                 &mobileMemorySampler{},
		platformTransportReceiveStats: &connect.PlatformTransportReceiveStats{},
	}
	device.mobilePacketPressureDropCount.Store(17)
	device.mobilePacketPressureDropBytes.Store(1700)
	device.mobilePacketPressureAckAdmits.Store(19)
	device.mobilePacketPressureAckDrops.Store(23)
	device.mobilePacketPressureOtherDrops.Store(29)
	sample := device.memorySample()
	if sample.PacketPressureDropCount != 17 ||
		sample.PacketPressureDropByteCount != 1700 ||
		sample.PacketPressureH1AckAdmitCount != 19 ||
		sample.PacketPressureAckDropCount != 23 ||
		sample.PacketPressureOtherDropCount != 29 {
		t.Fatalf("packet pressure sample = %+v", sample)
	}
	if sample.DeviceTrackedByteCount != 654 {
		t.Fatalf("tracked bytes = %d, want queue ownership 654", sample.DeviceTrackedByteCount)
	}
	if sample.GoHeapAllocByteCount <= 0 || sample.GoStackInuseByteCount <= 0 ||
		sample.GoHeapUnusedByteCount < 0 || sample.GoHeapFreeByteCount < 0 {
		t.Fatalf("allocator classes were not copied into the device sample: %+v", sample)
	}
	if sample.ResendQueueUsedByteCount != 111 || sample.ResendQueueCapacityByteCount != 2048 {
		t.Fatalf(
			"resend queue sample = (%d/%d), want (111/2048)",
			sample.ResendQueueUsedByteCount,
			sample.ResendQueueCapacityByteCount,
		)
	}
	if sample.ReceiveQueueUsedByteCount != 222 || sample.ReceiveQueueCapacityByteCount != 4096 {
		t.Fatalf(
			"receive queue sample = (%d/%d), want (222/4096)",
			sample.ReceiveQueueUsedByteCount,
			sample.ReceiveQueueCapacityByteCount,
		)
	}
	if sample.PackQueueUsedByteCount != 321 || sample.PackQueueCapacityByteCount != 1024 {
		t.Fatalf(
			"pack queue sample = (%d/%d), want (321/1024)",
			sample.PackQueueUsedByteCount,
			sample.PackQueueCapacityByteCount,
		)
	}
	if allocations := testing.AllocsPerRun(25, func() {
		_ = device.memorySample()
	}); allocations != 0 {
		t.Fatalf("device memory sample allocations/run = %.2f, want 0", allocations)
	}
}

func TestTakeMemorySamplesJsonHandlesNilDevice(t *testing.T) {
	var device *DeviceLocal
	var batch mobileMemorySampleBatch
	if err := json.Unmarshal([]byte(device.TakeMemorySamplesJson()), &batch); err != nil {
		t.Fatalf("decode nil-device sample batch: %v", err)
	}
	if batch.Schema != mobileMemorySampleSchema || len(batch.Samples) != 0 || batch.Dropped != 0 {
		t.Fatalf("nil-device sample batch = %+v", batch)
	}
}

// The memory classes the reader names, less the released heap, are the whole
// runtime total of the same read: the memory above the live heap (span slack,
// metadata, OS stacks, other) has a name in every sample.
func TestMobileMemoryRuntimeReaderNamesEveryClassOfTheTotal(t *testing.T) {
	reader := &mobileMemoryRuntimeReader{}
	var snapshot mobileMemoryRuntimeSnapshot
	// a collection gives the stack scan, the GC CPU and the live heap values
	runtime.GC()
	reader.read(&snapshot, nil)
	for i, sample := range reader.samples {
		if sample.Name != mobileMemoryRuntimeMetricNames[i] || sample.Value.Kind() == metrics.KindBad {
			t.Fatalf("unsupported runtime metric %d: %q", i, sample.Name)
		}
	}
	classes := snapshot.runtimeClasses
	named := snapshot.heapAllocByteCount + snapshot.heapUnusedByteCount + snapshot.heapFreeByteCount +
		snapshot.stackInuseByteCount + classes.osStackByteCount + classes.mspanInuseByteCount +
		classes.mspanFreeByteCount + classes.mcacheInuseByteCount + classes.mcacheFreeByteCount +
		classes.metadataOtherByteCount + classes.otherByteCount + snapshot.profilingBucketByteCount
	if named != snapshot.totalByteCount {
		t.Fatalf("named classes = %d, want the runtime total %d: %+v", named, snapshot.totalByteCount, snapshot)
	}
	if classes.mspanInuseByteCount <= 0 || classes.metadataOtherByteCount <= 0 || classes.otherByteCount <= 0 ||
		classes.heapObjectCount <= 0 || classes.gcScanStackByteCount <= 0 || classes.gcCpuNanos <= 0 ||
		classes.heapReleasedByteCount < 0 || classes.osStackByteCount < 0 || classes.gcLimiterLastEnabledCycle < 0 {
		t.Fatalf("runtime classes are missing after a collection: %+v", classes)
	}
}

// A sample's class split reaches the drained JSON under its own names, in the
// unchanged schema 13 batch (older runners and apps check the schema).
func TestMobileMemorySampleCarriesTheClassSplitIntoJson(t *testing.T) {
	device := &DeviceLocal{
		settings:                      DefaultDeviceLocalSettings(),
		dnsMemoryTarget:               connect.NewMemoryTarget(1024),
		memorySampler:                 &mobileMemorySampler{},
		platformTransportReceiveStats: &connect.PlatformTransportReceiveStats{},
	}
	runtime.GC()
	sample := device.memorySample()
	device.memorySampler.record(sample)
	var decoded struct {
		Schema  int                `json:"schema"`
		Samples []map[string]int64 `json:"samples"`
	}
	if err := json.Unmarshal([]byte(device.TakeMemorySamplesJson()), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Schema != 13 || len(decoded.Samples) != 1 {
		t.Fatalf("unexpected sample batch: %+v", decoded)
	}
	row := decoded.Samples[0]
	for key, want := range map[string]int64{
		"go_heap_released_bytes":           sample.GoHeapReleasedByteCount,
		"go_os_stacks_bytes":               sample.GoOsStackByteCount,
		"go_mspan_inuse_bytes":             sample.GoMspanInuseByteCount,
		"go_mspan_free_bytes":              sample.GoMspanFreeByteCount,
		"go_mcache_inuse_bytes":            sample.GoMcacheInuseByteCount,
		"go_mcache_free_bytes":             sample.GoMcacheFreeByteCount,
		"go_metadata_other_bytes":          sample.GoMetadataOtherByteCount,
		"go_other_bytes":                   sample.GoOtherByteCount,
		"go_heap_objects":                  sample.GoHeapObjectCount,
		"go_gc_scan_stack_bytes":           sample.GoGcScanStackByteCount,
		"go_gc_cpu_nanos":                  sample.GoGcCpuNanos,
		"go_gc_limiter_last_enabled_cycle": sample.GoGcLimiterLastEnabledCycle,
	} {
		if got, present := row[key]; !present || got != want {
			t.Errorf("%s = %d (present %t), want %d", key, got, present, want)
		}
	}
	if sample.GoMspanInuseByteCount <= 0 || sample.GoHeapObjectCount <= 0 || sample.GoGcScanStackByteCount <= 0 ||
		sample.GoMetadataOtherByteCount <= 0 || sample.GoOtherByteCount <= 0 || sample.GoGcCpuNanos <= 0 {
		t.Fatalf("the device sample did not copy the runtime classes: %+v", sample)
	}
	named := sample.GoHeapAllocByteCount + sample.GoHeapUnusedByteCount + sample.GoHeapFreeByteCount +
		sample.GoStackInuseByteCount + sample.GoOsStackByteCount + sample.GoMspanInuseByteCount + sample.GoMspanFreeByteCount +
		sample.GoMcacheInuseByteCount + sample.GoMcacheFreeByteCount + sample.GoMetadataOtherByteCount +
		sample.GoOtherByteCount + sample.ProfilingBucketByteCount
	if named != sample.GoTotalByteCount {
		t.Fatalf("sample classes = %d, want go_total_bytes %d", named, sample.GoTotalByteCount)
	}
}

// A float seconds metric becomes whole nanoseconds; a missing or non-positive
// one is zero.
func TestMobileMetricNanosConvertsSecondsAndRejectsOtherKinds(t *testing.T) {
	samples := []metrics.Sample{{Name: "/cpu/classes/gc/total:cpu-seconds"}, {Name: "/gc/heap/live:bytes"}, {Name: "/not/a/metric:seconds"}}
	runtime.GC()
	metrics.Read(samples)
	if got := mobileMetricNanos(&samples[0]); got <= 0 || float64(got) > samples[0].Value.Float64()*1e9+1 {
		t.Fatalf("gc cpu nanos = %d for %v seconds", got, samples[0].Value.Float64())
	}
	if got := mobileMetricNanos(&samples[1]); got != 0 {
		t.Fatalf("a byte metric read as %d nanos, want 0", got)
	}
	if got := mobileMetricNanos(&samples[2]); got != 0 {
		t.Fatalf("an unknown metric read as %d nanos, want 0", got)
	}
}
