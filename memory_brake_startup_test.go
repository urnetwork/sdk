package sdk

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// A process's Go total and Go soft limit the test sets, in place of
// runtime/metrics, counting the brake's reads.
type memoryBrakeTestProcess struct {
	goTotalByteCount   atomic.Int64
	softLimitByteCount atomic.Int64
	readCount          atomic.Int64
}

func (self *memoryBrakeTestProcess) read() (ByteCount, ByteCount) {
	self.readCount.Add(1)
	return self.goTotalByteCount.Load(), self.softLimitByteCount.Load()
}

// A brake over root with the iOS tunnel's settings (applyIosDeviceLocalSettings),
// reading the test's process memory and footprint. Built in the caller's
// bubble, so its startup window begins now.
func memoryBrakeStartupTestBrake(root *connect.TransferMemoryBudget, settings *memoryBrakeSettings) (*memoryBrake, *memoryBrakeTestProcess, *memoryBrakeTestSource) {
	brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
	process := &memoryBrakeTestProcess{}
	brake.processMemory = process.read
	source := &memoryBrakeTestSource{}
	brake.setSource(source)
	return brake, process, source
}

// The first engage in the brake's history.
func memoryBrakeTestFirstEngage(t *testing.T, brake *memoryBrake) (memoryBrakeEvent, bool) {
	t.Helper()
	for _, event := range brake.report().Events {
		if event.Transition == memoryBrakeEngage.String() {
			return event, true
		}
	}
	return memoryBrakeEvent{}, false
}

// The phone's start burst (owner 2026-12-17: a Go total of 29-31 MB at
// tunnel-started, killed at 50 MB 0.2-0.4 s later, about 16 MB in 0.3 s): in
// the startup window the Go total rises from 28 MiB, past the 32-MiB soft
// limit 80 ms in, 16 MiB in 300 ms in 10-ms steps, with the host's footprint
// 2 MiB above it. The brake engages within one 50-ms startup sample of the
// crossing, on the Go total, while the footprint is still below every
// footprint line, and the root is cut. Before the window the brake sampled
// at 250 ms and engaged only at a 42-MiB footprint: 170 ms after the
// crossing, with the footprint 43 MiB and 7 MiB from the kill.
func TestMemoryBrakeStartupEngagesWithinOneSampleOfABurstPastTheSoftLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const rootByteCount = 8 * mib
		const softLimit = 32 * mib
		root := connect.NewTransferMemoryBudget(rootByteCount)
		settings := memoryBrakeTestIosSettings()
		brake, process, source := memoryBrakeStartupTestBrake(root, settings)
		process.softLimitByteCount.Store(softLimit)
		process.goTotalByteCount.Store(28 * mib)
		source.byteCount.Store(30 * mib)
		memoryBrakeTestRun(t, brake)

		time.Sleep(time.Second)
		synctest.Wait()
		if state, _ := brake.snapshot(); state != memoryBrakeReleased {
			t.Fatalf("below every line the brake is %s", state)
		}

		var crossed time.Time
		for step := 1; step <= 30; step += 1 {
			time.Sleep(10 * time.Millisecond)
			goTotal := ByteCount(28*mib + step*16*mib/30)
			process.goTotalByteCount.Store(goTotal)
			source.byteCount.Store(goTotal + 2*mib)
			if crossed.IsZero() && softLimit <= goTotal {
				crossed = time.Now()
			}
		}
		synctest.Wait()

		engage, ok := memoryBrakeTestFirstEngage(t, brake)
		if !ok {
			t.Fatalf("a burst to %d MiB in 300 ms did not engage the brake", (28*mib+16*mib)/mib)
		}
		if delay := engage.UnixMillis - crossed.UnixMilli(); delay < 0 || 50 < delay {
			t.Fatalf("the brake engaged %d ms after the Go total crossed the soft limit, want within one 50-ms sample (%+v)", delay, engage)
		}
		if !engage.Startup || engage.GoTotalByteCount < softLimit || 36*mib <= engage.FootprintByteCount ||
			rootByteCount/2 < engage.RootByteCount {
			t.Fatalf("the engage was not the startup window's Go total line cutting the root: %+v", engage)
		}
	})
}

// After its startup window the brake is the steady one, as before the
// window, with the headroom cap beside it: it samples the host's footprint
// at 4 Hz and the Go total with it, for the cap only; a Go total past the
// soft limit engages nothing, but the cap keeps the root at its floor; and
// the footprint thresholds are the iOS 42 and 38 MiB.
func TestMemoryBrakeAfterItsStartupWindowIsTheSteadyBrake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const rootByteCount = 8 * mib
		root := connect.NewTransferMemoryBudget(rootByteCount)
		settings := memoryBrakeTestIosSettings()
		brake, process, source := memoryBrakeStartupTestBrake(root, settings)
		process.softLimitByteCount.Store(32 * mib)
		// 1 MiB of room below the line and its margin: the cap is the floor
		process.goTotalByteCount.Store(29 * mib)
		source.byteCount.Store(31 * mib)
		memoryBrakeTestRun(t, brake)

		time.Sleep(time.Second)
		synctest.Wait()
		floor := memoryBrakeShareByteCount(rootByteCount, settings.HeadroomRootFloorFraction)
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("in the window the root's total is %d, want its floor %d", got, floor)
		}

		time.Sleep(settings.StartupDuration)
		synctest.Wait()
		report := brake.report()
		if report.Startup || report.HeadroomRootByteCount != floor || report.HeadroomMinRootByteCount != floor ||
			root.TotalByteCount() != floor {
			t.Fatalf("after the window the root is %d and the report %+v, want the cap at the floor %d", root.TotalByteCount(), report, floor)
		}

		process.goTotalByteCount.Store(40 * mib)
		source.byteCount.Store(41 * mib)
		processReads, footprintReads := process.readCount.Load(), source.readCount.Load()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := source.readCount.Load() - footprintReads; got != 40 {
			t.Fatalf("after the window the brake read the footprint %d times in 10 s, want 40 (4 Hz)", got)
		}
		if got := process.readCount.Load() - processReads; got != 40 {
			t.Fatalf("after the window the brake read the Go total %d times in 10 s, want 40 (4 Hz, for the cap)", got)
		}
		if state, engageCount := brake.snapshot(); state != memoryBrakeReleased || engageCount != 0 || root.TotalByteCount() != floor {
			t.Fatalf("a Go total past the soft limit after the window left the brake %s after %d engages, root %d, want released with the root at its cap %d",
				state, engageCount, root.TotalByteCount(), floor)
		}

		source.byteCount.Store(42 * mib)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		if state, engageCount := brake.snapshot(); state != memoryBrakeEngaged || engageCount != 1 || root.TotalByteCount() != rootByteCount/2 {
			t.Fatalf("a 42-MiB footprint after the window left the brake %s after %d engages, root %d", state, engageCount, root.TotalByteCount())
		}
		if report := brake.report(); report.EngageByteCount != 42*mib || report.ReleaseByteCount != 38*mib ||
			report.Events[0].Startup {
			t.Fatalf("after the window the brake reports %+v", report)
		}
	})
}

// A platform without a steady brake (every one but iOS) has the startup
// window and, after it, the headroom cap. A brake the window engaged releases
// after it, with the steady hysteresis, on samples no line holds. The cap
// keeps the root at its floor while the Go total stays past the soft limit,
// and grows it back whole when the Go total falls. The brake samples for the
// cap at 4 Hz while the process has a Go soft limit; once it has none, the
// brake's goroutine ends and reads nothing more, as a device of that
// platform had no brake before the window.
func TestMemoryBrakeWithoutASteadyBrakeReleasesAfterItsStartupWindowAndEndsWithoutASoftLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const rootByteCount = 16 * mib
		root := connect.NewTransferMemoryBudget(rootByteCount)
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(64*mib, "android").memoryBrake
		if settings.enabled() || !settings.startupEnabled() || !settings.headroomEnabled() {
			t.Fatalf("android's brake settings %+v, want the startup window and the headroom cap only", *settings)
		}
		brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
		process := &memoryBrakeTestProcess{}
		brake.processMemory = process.read
		process.softLimitByteCount.Store(64 * mib)
		process.goTotalByteCount.Store(65 * mib)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			brake.run(ctx)
		}()
		t.Cleanup(func() {
			cancel()
			<-done
		})

		time.Sleep(time.Second)
		synctest.Wait()
		engage, ok := memoryBrakeTestFirstEngage(t, brake)
		if !ok || !engage.Startup || engage.FootprintByteCount != 65*mib || rootByteCount/2 < root.TotalByteCount() {
			t.Fatalf("with no host footprint a Go total past the soft limit did not engage on it: %+v, root %d", engage, root.TotalByteCount())
		}

		// past the window, the release hold and the restore steps
		time.Sleep(settings.StartupDuration + settings.ReleaseHold + time.Duration(settings.RestoreStepCount)*settings.RestoreStepInterval)
		synctest.Wait()
		floor := memoryBrakeShareByteCount(rootByteCount, settings.HeadroomRootFloorFraction)
		if state, _ := brake.snapshot(); state != memoryBrakeReleased || root.TotalByteCount() != floor {
			t.Fatalf("after the window the brake is %s with the root at %d, want released with the root at its cap %d", state, root.TotalByteCount(), floor)
		}
		reads := process.readCount.Load()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := process.readCount.Load() - reads; got != 40 {
			t.Fatalf("after the window the brake read the Go total %d times in 10 s, want 40 (4 Hz, for the cap)", got)
		}

		process.goTotalByteCount.Store(32 * mib)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		if got := root.TotalByteCount(); got != rootByteCount {
			t.Fatalf("well under the soft limit the root's total is %d, want it whole at %d", got, rootByteCount)
		}

		// the process's soft limit is lifted: no line, no cap, nothing to watch
		process.softLimitByteCount.Store(0)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("the brake's goroutine did not end once its window was over, it had released and the process had no soft limit")
		}
		if state, _ := brake.snapshot(); state != memoryBrakeReleased || root.TotalByteCount() != rootByteCount {
			t.Fatalf("the ended brake is %s with the root at %d, want released and %d", state, root.TotalByteCount(), rootByteCount)
		}
		reads = process.readCount.Load()
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := process.readCount.Load(); got != reads {
			t.Fatalf("the ended brake read the Go total %d more times", got-reads)
		}
	})
}

// A process without a Go soft limit has no startup window: the brake samples
// at 4 Hz from its start, as before, and caps nothing.
func TestMemoryBrakeWithoutASoftLimitHasNoStartupWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		root := connect.NewTransferMemoryBudget(8 * mib)
		brake, process, source := memoryBrakeStartupTestBrake(root, memoryBrakeTestIosSettings())
		process.goTotalByteCount.Store(60 * mib)
		source.byteCount.Store(41 * mib)
		memoryBrakeTestRun(t, brake)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := source.readCount.Load(); got != 40 {
			t.Fatalf("without a soft limit the brake read the footprint %d times in 10 s, want 40 (4 Hz)", got)
		}
		if state, _ := brake.snapshot(); state != memoryBrakeReleased || root.TotalByteCount() != 8*mib || brake.report().Startup {
			t.Fatalf("without a soft limit the brake is %s with the root at %d", state, root.TotalByteCount())
		}
	})
}

// The startup window and the headroom cap are the same on every platform, the
// hosted proxies' low-memory devices included, and their lines are shares of
// the process's Go soft limit: 32 MiB gives the iOS tunnel's lines, 64 MiB
// twice them. Only the steady footprint threshold is iOS's own.
func TestMemoryBrakeStartupWindowIsTheSameOnEveryPlatformSizedFromTheSoftLimit(t *testing.T) {
	const mib = memoryBrakeTestMib
	want := defaultMemoryBrakeSettings()
	check := func(name string, settings *memoryBrakeSettings) {
		if !settings.startupEnabled() || !settings.headroomEnabled() || settings.SampleInterval != want.SampleInterval ||
			settings.StartupDuration != want.StartupDuration || settings.StartupSampleInterval != want.StartupSampleInterval ||
			settings.StartupGoTotalEngageFraction != want.StartupGoTotalEngageFraction ||
			settings.StartupGoTotalReleaseFraction != want.StartupGoTotalReleaseFraction ||
			settings.StartupFootprintEngageFraction != want.StartupFootprintEngageFraction ||
			settings.StartupFootprintReleaseFraction != want.StartupFootprintReleaseFraction ||
			settings.HeadroomInterval != want.HeadroomInterval || settings.HeadroomMarginFraction != want.HeadroomMarginFraction ||
			settings.HeadroomRootFloorFraction != want.HeadroomRootFloorFraction ||
			settings.HeadroomRootStepFraction != want.HeadroomRootStepFraction {
			t.Errorf("%s: startup window %+v, want the defaults %+v", name, *settings, *want)
		}
	}
	for _, goos := range []string{"ios", "android", "darwin", "windows", "linux"} {
		for _, target := range []ByteCount{0, 32 * mib, 64 * mib} {
			check(goos, defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, goos).memoryBrake)
		}
	}
	check("hosted low memory", DefaultLowMemoryDeviceLocalSettings().memoryBrake)

	core := memoryBrakeCore{settings: memoryBrakeTestIosSettings()}
	if lines := core.startupLines(32 * mib); lines != (memoryBrakeLines{
		footprintEngageByteCount: 36 * mib, footprintReleaseByteCount: 32 * mib,
		goTotalEngageByteCount: 32 * mib, goTotalReleaseByteCount: 28 * mib, startup: true,
	}) {
		t.Errorf("iOS at a 32-MiB soft limit: startup lines %+v", lines)
	}
	android := memoryBrakeCore{settings: defaultDeviceLocalSettingsWithMemoryTargetForPlatform(64*mib, "android").memoryBrake}
	if lines := android.startupLines(64 * mib); lines != (memoryBrakeLines{
		footprintEngageByteCount: 72 * mib, footprintReleaseByteCount: 64 * mib,
		goTotalEngageByteCount: 64 * mib, goTotalReleaseByteCount: 56 * mib, startup: true,
	}) {
		t.Errorf("android at a 64-MiB soft limit: startup lines %+v", lines)
	}
	if lines := android.steadyLines(); lines != (memoryBrakeLines{}) {
		t.Errorf("android has steady lines %+v", lines)
	}
}
