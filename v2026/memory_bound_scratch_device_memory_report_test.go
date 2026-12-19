package sdk

// The packet tunnel's memory monitor: the brake reading the footprint four
// times a second (memory_brake.go), the host's [memory] sample at each
// lifecycle event and every five seconds (RecordExtensionMemorySample: the
// runtime's stats, the line, the log and the report's event count), and the
// memory report written every minute and at a tunnel's start and stop
// (memory_report.go), whose first write after a start reads the previous
// process's report. None of it is charged; it is the monitor of the very
// budget that leaves it out.

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The brake on the iOS settings sampling a quiet footprint for 100 s of a
// synctest bubble's time, 400 samples: the bytes a sample allocates are at
// most what it is charged, which is nothing.
func TestMemoryBoundScratchDeviceMemoryBrakeSampleIos(t *testing.T) {
	scratchDeviceSkipUnbounded(t, "a memory brake sample (4 Hz), 10 runs: 272 to 286 bytes, its wait's timer; charged 0")
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		root := connect.NewTransferMemoryBudget(8 * memoryBrakeTestMib)
		settings := memoryBrakeTestIosSettings()
		// the device's recording, as newDeviceLocalWithOverridesForPlatform passes it
		brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, func(byteCount int64) {
			recordMobilePhysicalFootprint(byteCount)
		})
		source := &memoryBrakeTestSource{}
		source.byteCount.Store(30 * memoryBrakeTestMib)
		brake.setSource(source)
		memoryBrakeTestRun(t, brake)
		time.Sleep(10 * settings.SampleInterval)
		synctest.Wait()

		const count = 400
		readCount := source.readCount.Load()
		byteCount, objectCount := scratchDeviceAllocationsPerCall(1, func() {
			time.Sleep(count * settings.SampleInterval)
			synctest.Wait()
		})
		samples := source.readCount.Load() - readCount
		if samples != count {
			t.Fatalf("the brake took %d samples, want %d", samples, count)
		}
		t.Logf("a brake sample: %.0f bytes and %.2f objects", byteCount/count, objectCount/count)
		const chargedByteCount = 0
		if chargedByteCount < byteCount/count {
			t.Errorf("a brake sample allocates %.0f bytes, charged %d", byteCount/count, chargedByteCount)
		}
	})
}

// The work of the host's [memory] sample (RecordExtensionMemorySample, which
// only the ios_extension binding links): the runtime's stats, the line, its
// log and the report's count of the event, 200 times with a report running:
// the bytes a sample allocates are at most what it is charged, which is
// nothing.
func TestMemoryBoundScratchDeviceMemorySampleIos(t *testing.T) {
	scratchDeviceSkipUnbounded(t, "the host's [memory] sample (every 5 s and at each lifecycle event), 10 runs: 1.0 to 1.1 KiB and "+
		"a stop of the world; charged 0")
	if scratchDeviceInFreshProcess(t) {
		return
	}
	reporter := newExtensionMemoryReporter(defaultMemoryReportSettings(), t.TempDir(), nil, connect.DefaultLogger())
	activeExtensionMemoryReporter.Store(reporter)
	t.Cleanup(func() {
		activeExtensionMemoryReporter.Store(nil)
	})
	sample := func() {
		// as recordExtensionMemorySample composes them
		physicalPeakByteCount := recordMobilePhysicalFootprint(34 * 1024 * 1024)
		stats := GetMemoryStats()
		line := extensionMemoryLine("periodic", stats, 34*1024*1024, stats.TotalRuntimeByteCount, physicalPeakByteCount, runtime.GOMAXPROCS(0), "")
		connect.DefaultLogger().Infof("%s", line)
		reporter.noteEvent(time.Now(), "periodic", 34*1024*1024)
	}
	sample()
	const count = 200
	byteCount, objectCount := scratchDeviceAllocationsPerCall(count, sample)
	t.Logf("a [memory] sample: %.0f bytes and %.1f objects", byteCount, objectCount)
	const chargedByteCount = 0
	if chargedByteCount < byteCount {
		t.Errorf("a [memory] sample allocates %.0f bytes, charged %d", byteCount, chargedByteCount)
	}
}

// The memory report's write with its timeline full (120 points, two hours)
// for the session's iOS 32/32 device, as it writes at a tunnel's start, 50
// times; and the first write's read of a previous process's full report. The
// bytes each allocates are at most what it is charged, which is nothing.
func TestMemoryBoundScratchDeviceMemoryReportWriteIos(t *testing.T) {
	scratchDeviceSkipUnbounded(t, "the memory report, 10 runs: a write with a full timeline (every minute, and at a tunnel's start "+
		"and stop) 66 to 70 KiB; reading the previous process's report at the start 77 KiB; charged 0")
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	networkSpace := scratchDeviceNewSpace(t)
	device := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), nil)
	dir := t.TempDir()
	settings := defaultMemoryReportSettings()
	reporter := newExtensionMemoryReporter(settings, dir, nil, connect.NewNoopLogger())
	reporter.takePrevious()
	reporter.setDevice(time.Now(), device)
	for range settings.TimelineCapacity {
		reporter.noteFootprint(time.Now(), 34*1024*1024)
		reporter.write("periodic", true)
	}

	const count = 50
	before := scratchDeviceReadAllocProfile()
	for range count {
		reporter.write("tunnel-started", false)
	}
	after := scratchDeviceReadAllocProfile()
	writeSites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)),
		"github.com/urnetwork/sdk/v2026.(*extensionMemoryReporter).write")
	writeAllocBytes, writeAllocObjects, _ := scratchDeviceSitesSum(writeSites)
	writeByteCount := float64(writeAllocBytes) / count
	info, err := os.Stat(filepath.Join(dir, memoryReportFileName))
	if err != nil {
		t.Fatal(err)
	}

	// the next process's start reads this report
	before = scratchDeviceReadAllocProfile()
	for range count {
		previous, found := readMemoryReportPrevious(filepath.Join(dir, memoryReportFileName), settings.PreviousMaxByteCount, settings.QuickDeathWindow)
		if !found || !previous.Readable {
			t.Fatal("the previous report did not read")
		}
	}
	after = scratchDeviceReadAllocProfile()
	readSites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)),
		"github.com/urnetwork/sdk/v2026.readMemoryReportPrevious")
	readAllocBytes, _, _ := scratchDeviceSitesSum(readSites)
	readByteCount := float64(readAllocBytes) / count

	t.Logf("a report write with %d points (%d bytes of json): %s and %.0f objects; top call sites:\n%s",
		settings.TimelineCapacity, info.Size(), scratchDeviceKib(writeByteCount), float64(writeAllocObjects)/count,
		scratchDeviceTopCallSites(writeSites, 8))
	t.Logf("reading the previous report: %s; top call sites:\n%s",
		scratchDeviceKib(readByteCount), scratchDeviceTopCallSites(readSites, 6))
	const chargedByteCount = 0
	if chargedByteCount < writeByteCount {
		t.Errorf("a report write allocates %.0f bytes, charged %d", writeByteCount, chargedByteCount)
	}
	if chargedByteCount < readByteCount {
		t.Errorf("reading the previous report allocates %.0f bytes, charged %d", readByteCount, chargedByteCount)
	}
}

// The host's high-frequency footprint record (RecordExtensionPhysicalFootprint,
// up to 50 Hz) with a report running, and the device's own memory sample (one
// every 15 s, mobileMemorySampler), 1,000 and 200 times on the iOS 32/32
// device: each allocates nothing, so each fits the nothing it is charged.
func TestMemoryBoundScratchDeviceFootprintRecordAndMemorySamplerIos(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	networkSpace := scratchDeviceNewSpace(t)
	device := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), nil)
	reporter := newExtensionMemoryReporter(defaultMemoryReportSettings(), t.TempDir(), nil, connect.NewNoopLogger())
	activeExtensionMemoryReporter.Store(reporter)
	t.Cleanup(func() {
		activeExtensionMemoryReporter.Store(nil)
	})
	record := func() {
		recordMobilePhysicalFootprint(34 * 1024 * 1024)
	}
	sample := func() {
		device.memorySampler.record(device.memorySample())
	}
	record()
	sample()
	const recordCount = 1000
	const sampleCount = 200
	before := scratchDeviceReadAllocProfile()
	for range recordCount {
		record()
	}
	for range sampleCount {
		sample()
	}
	after := scratchDeviceReadAllocProfile()
	sites := scratchDeviceWithoutHelpers(after.since(before))
	recordSites := scratchDeviceSitesThrough(sites, "github.com/urnetwork/sdk/v2026.recordMobilePhysicalFootprint")
	sampleSites := scratchDeviceSitesThrough(sites,
		"github.com/urnetwork/sdk/v2026.(*DeviceLocal).memorySample",
		"github.com/urnetwork/sdk/v2026.(*mobileMemorySampler).record",
	)
	recordBytes, _, _ := scratchDeviceSitesSum(recordSites)
	sampleBytes, _, _ := scratchDeviceSitesSum(sampleSites)
	t.Logf("a footprint record: %.1f bytes; a memory sample: %.1f bytes; top call sites:\n%s",
		float64(recordBytes)/recordCount, float64(sampleBytes)/sampleCount,
		scratchDeviceTopCallSites(append(recordSites, sampleSites...), 8))
	if 0 < recordBytes {
		t.Errorf("%d footprint records allocate %d bytes, charged 0", recordCount, recordBytes)
	}
	if 0 < sampleBytes {
		t.Errorf("%d memory samples allocate %d bytes, charged 0", sampleCount, sampleBytes)
	}
}
