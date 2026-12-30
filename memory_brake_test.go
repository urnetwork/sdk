package sdk

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

const memoryBrakeTestMib = 1024 * 1024

// A host footprint the test sets, counting the brake's reads. Each read also
// signals reads, when set, so a test can order itself after the brake's
// decision on the read before.
type memoryBrakeTestSource struct {
	byteCount atomic.Int64
	readCount atomic.Int64
	reads     chan struct{}
}

func (self *memoryBrakeTestSource) PhysicalFootprintByteCount() int64 {
	self.readCount.Add(1)
	if self.reads != nil {
		self.reads <- struct{}{}
	}
	return self.byteCount.Load()
}

// The iOS tunnel's brake settings (applyIosDeviceLocalSettings).
func memoryBrakeTestIosSettings() *memoryBrakeSettings {
	settings := DefaultLowMemoryDeviceLocalSettings()
	applyIosDeviceLocalSettings(settings)
	return settings.memoryBrake
}

// Has the brake read a process with no Go soft limit, whatever GOMEMLIMIT the tests were started with: under a limit the
// first 30 s are the startup window, which samples 20 times a second (memory_brake_startup_test.go) and not at the steady
// 4 Hz. The process's memory is still read, at its cost.
func memoryBrakeTestNoSoftLimit(brake *memoryBrake) {
	processMemory := brake.processMemory
	brake.processMemory = func() (ByteCount, ByteCount) {
		totalByteCount, _ := processMemory()
		return totalByteCount, 0
	}
}

// Runs the brake in the test's bubble until the test ends.
func memoryBrakeTestRun(t *testing.T, brake *memoryBrake) {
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
}

// A sampled footprint at the iOS threshold engages the brake on that sample:
// the transfer root drops to half its total. The samples are the host's
// footprint read at 4 Hz, never ReadMemStats; below the threshold, or with
// no sample to read, the brake does nothing, and a footprint that stays high
// does not engage it again. Before the brake nothing watched the footprint,
// and the root stayed whole up to the kill.
func TestMemoryBrakeEngagesAtTheFootprintThresholdShrinkingTheRoot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const rootByteCount = 16 * memoryBrakeTestMib
		root := connect.NewTransferMemoryBudget(rootByteCount)
		settings := memoryBrakeTestIosSettings()
		brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
		if brake == nil {
			t.Fatal("the iOS settings built no brake")
		}
		memoryBrakeTestNoSoftLimit(brake)
		memoryBrakeTestRun(t, brake)

		// no source yet: nothing to read, nothing changes
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if got := root.TotalByteCount(); got != rootByteCount {
			t.Fatalf("with no footprint to read the root total is %d, want %d", got, rootByteCount)
		}

		source := &memoryBrakeTestSource{}
		source.byteCount.Store(41 * memoryBrakeTestMib)
		brake.setSource(source)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := source.readCount.Load(); got != 40 {
			t.Fatalf("the brake read the footprint %d times in 10 s, want 40 (4 Hz)", got)
		}
		if got := root.TotalByteCount(); got != rootByteCount {
			t.Fatalf("below the threshold the root total is %d, want %d", got, rootByteCount)
		}

		source.byteCount.Store(42 * memoryBrakeTestMib)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		if got := root.TotalByteCount(); got != rootByteCount/2 {
			t.Fatalf("at the threshold the root total is %d, want %d", got, rootByteCount/2)
		}
		if state, engageCount := brake.snapshot(); state != memoryBrakeEngaged || engageCount != 1 {
			t.Fatalf("the brake is %s after %d engages, want engaged after 1", state, engageCount)
		}

		source.byteCount.Store(45 * memoryBrakeTestMib)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if _, engageCount := brake.snapshot(); engageCount != 1 || root.TotalByteCount() != rootByteCount/2 {
			t.Fatalf("a footprint that stayed high engaged %d times with the root at %d, want once at %d",
				engageCount, root.TotalByteCount(), rootByteCount/2)
		}
	})
}

// The brake evicts nothing. An owner that holds more than the smaller root
// keeps it, the root admits nothing above its lower total, and as the
// transfer in flight delivers and releases, it goes on within the smaller
// root: only growth waits. Before the brake the root admitted the growth.
func TestMemoryBrakeLetsAnInFlightTransferContinueInsideTheSmallerRoot(t *testing.T) {
	const kib = 1024
	root := connect.NewTransferMemoryBudget(1000 * kib)
	client := connect.NewTransferMemoryBudgetWithParent(1000*kib, root)
	if !client.TryReserve(600 * kib) {
		t.Fatal("the transfer in flight could not reserve its first 600 KiB")
	}

	brake := newMemoryBrake(memoryBrakeTestIosSettings(), connect.NewNoopLogger(), root, nil)
	brake.observe(time.Now(), 43*memoryBrakeTestMib)

	if got := root.TotalByteCount(); got != 500*kib {
		t.Fatalf("the engaged root total is %d, want %d", got, 500*kib)
	}
	if got := root.UsedByteCount(); got != 600*kib {
		t.Fatalf("the engaged root holds %d, want the 600 KiB in flight kept", got)
	}
	if client.TryReserve(1) {
		t.Fatal("the engaged root admitted growth above its total")
	}

	// the transfer delivers 200 KiB and goes on with its next packets
	client.Release(200 * kib)
	for i := 0; i < 6; i += 1 {
		if !client.TryReserve(16 * kib) {
			t.Fatalf("the transfer in flight could not admit its packet %d inside the smaller root", i)
		}
	}
	if got := root.UsedByteCount(); got != 496*kib {
		t.Fatalf("the root holds %d after the transfer went on, want %d", got, 496*kib)
	}
	if client.TryReserve(16 * kib) {
		t.Fatal("the transfer grew past the smaller root")
	}
}

// Release has hysteresis. A footprint between the two thresholds holds the
// brake as it is; one at or below the release threshold must stay there for
// the whole release hold, and the root then returns in four equal steps, one
// per 2 s of quiet. A rise above the release threshold during the steps
// pauses them for a whole interval of quiet, and one at the engage threshold
// engages again from wherever they were.
func TestMemoryBrakeReleasesWithHysteresis(t *testing.T) {
	const rootByteCount = 8 * memoryBrakeTestMib
	root := connect.NewTransferMemoryBudget(rootByteCount)
	settings := memoryBrakeTestIosSettings()
	brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
	start := time.Unix(1_000_000, 0)
	at := func(offset time.Duration, byteCount ByteCount) {
		brake.observe(start.Add(offset), byteCount)
	}
	expect := func(when string, fraction float64) {
		t.Helper()
		if got, want := root.TotalByteCount(), ByteCount(float64(rootByteCount)*fraction); got != want {
			t.Fatalf("%s: the root total is %d, want %d (%.3f)", when, got, want, fraction)
		}
	}

	at(0, 42*memoryBrakeTestMib)
	expect("engaged", 0.5)

	// between the thresholds for a minute: still engaged
	for offset := time.Duration(0); offset <= time.Minute; offset += settings.SampleInterval {
		at(offset, 40*memoryBrakeTestMib)
	}
	expect("a minute between the thresholds", 0.5)

	// at the release threshold, one sample short of the hold: still engaged
	quiet := time.Minute + settings.SampleInterval
	for offset := quiet; offset < quiet+settings.ReleaseHold; offset += settings.SampleInterval {
		at(offset, 38*memoryBrakeTestMib)
	}
	expect("just short of the release hold", 0.5)

	// the hold met: the first of four steps
	at(quiet+settings.ReleaseHold, 38*memoryBrakeTestMib)
	expect("the first step", 0.625)
	step := quiet + settings.ReleaseHold
	at(step+settings.RestoreStepInterval-settings.SampleInterval, 30*memoryBrakeTestMib)
	expect("short of the step interval", 0.625)
	at(step+settings.RestoreStepInterval, 30*memoryBrakeTestMib)
	expect("the second step", 0.75)
	step += settings.RestoreStepInterval

	// a rise above the release threshold pauses the steps for a whole
	// interval of quiet after the first quiet sample that follows it
	at(step+time.Second, 39*memoryBrakeTestMib)
	quietAgain := step + settings.RestoreStepInterval
	at(quietAgain, 30*memoryBrakeTestMib)
	expect("paused by a rise", 0.75)
	at(quietAgain+settings.RestoreStepInterval-settings.SampleInterval, 30*memoryBrakeTestMib)
	expect("short of a step interval of quiet after the rise", 0.75)
	at(quietAgain+settings.RestoreStepInterval, 30*memoryBrakeTestMib)
	expect("a step interval of quiet after the rise", 0.875)
	step = quietAgain + settings.RestoreStepInterval

	// the engage threshold during the steps engages again
	at(step+time.Second, 43*memoryBrakeTestMib)
	expect("engaged again during the steps", 0.5)
	if _, engageCount := brake.snapshot(); engageCount != 2 {
		t.Fatalf("the brake engaged %d times, want 2", engageCount)
	}

	// and a full release returns the whole root
	quiet = step + 2*time.Second
	at(quiet, 30*memoryBrakeTestMib)
	at(quiet+settings.ReleaseHold, 30*memoryBrakeTestMib)
	for i := 1; i <= 3; i += 1 {
		at(quiet+settings.ReleaseHold+time.Duration(i)*settings.RestoreStepInterval, 30*memoryBrakeTestMib)
	}
	expect("released", 1)
	if state, _ := brake.snapshot(); state != memoryBrakeReleased {
		t.Fatalf("the brake is %s after its last step, want released", state)
	}
}

// Only the iOS defaults engage the brake, with or without an explicit target,
// at 42 MiB with a release at 38 MiB. Android, macOS, the desktops and the
// hosted proxies' low-memory devices are unaffected unless their settings
// opt in.
func TestMemoryBrakeIsOnByDefaultOnlyOnIos(t *testing.T) {
	for _, c := range []struct {
		goos   string
		target ByteCount
		want   bool
	}{
		{goos: "ios", target: 0, want: true},
		{goos: "ios", target: 32 * memoryBrakeTestMib, want: true},
		{goos: "android", target: 64 * memoryBrakeTestMib, want: false},
		{goos: "android", target: 0, want: false},
		{goos: "darwin", target: 128 * memoryBrakeTestMib, want: false},
		{goos: "windows", target: 0, want: false},
		{goos: "linux", target: 0, want: false},
	} {
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(c.target, c.goos)
		if got := settings.memoryBrake.enabled(); got != c.want {
			t.Errorf("%s at %d: brake enabled=%t, want %t", c.goos, c.target, got, c.want)
			continue
		}
		if c.want && (settings.memoryBrake.EngageByteCount != 42*memoryBrakeTestMib ||
			settings.memoryBrake.ReleaseByteCount != 38*memoryBrakeTestMib) {
			t.Errorf("%s at %d: brake %+v, want 42/38 MiB", c.goos, c.target, *settings.memoryBrake)
		}
	}
	if DefaultLowMemoryDeviceLocalSettings().memoryBrake.enabled() {
		t.Error("the hosted proxies' low-memory settings engage the brake")
	}
}

// The device builds its brake over its own transfer root: a footprint the
// host reports at the threshold halves that root, and nothing else of the
// device changes. A device whose settings leave the brake, its startup window
// and its headroom cap off has none.
func TestDeviceLocalMemoryBrakeShrinksTheDevicesOwnRoot(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(32*memoryBrakeTestMib, "ios")
	settings.HostedIncompatible = true
	settings.AllowProvider = false
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	if device.memoryBrake == nil || device.transferMemory == nil {
		t.Fatal("the device built no memory brake over its transfer root")
	}
	if device.settings.memoryBrake == settings.memoryBrake {
		t.Fatal("the device kept the caller's brake settings")
	}
	root := device.transferMemory.root
	rootByteCount := root.TotalByteCount()
	carrierByteCount := device.platformTransportBudget.Stats().TotalByteCount
	dialByteCount := device.transferMemory.dialBudget().TotalByteCount()

	// the brake decides on its read before the next read returns
	source := &memoryBrakeTestSource{reads: make(chan struct{})}
	source.byteCount.Store(43 * memoryBrakeTestMib)
	device.SetPhysicalFootprintSource(source)
	for i := 0; i < 2; i += 1 {
		select {
		case <-source.reads:
		case <-time.After(10 * time.Second):
			t.Fatalf("the brake did not read the footprint (%d reads)", i)
		}
	}
	device.SetPhysicalFootprintSource(nil)
	go func() {
		for range source.reads {
		}
	}()

	if got, want := root.TotalByteCount(), (rootByteCount+1)/2; got != want {
		t.Fatalf("the device's root total is %d, want %d", got, want)
	}
	if device.platformTransportBudget.Stats().TotalByteCount != carrierByteCount ||
		device.transferMemory.dialBudget().TotalByteCount() != dialByteCount {
		t.Fatal("the brake changed the device's carriers or dial ledger")
	}

	plain := DefaultLowMemoryDeviceLocalSettings()
	plain.HostedIncompatible = true
	plain.AllowProvider = false
	plain.DisableLogging = true
	plain.memoryBrake.StartupDuration = 0
	plain.memoryBrake.HeadroomMarginFraction = 1
	unbraked := newSettingsOwnershipDevice(t, fixture, plain, true)
	if unbraked.memoryBrake != nil {
		t.Fatal("a device whose settings leave the brake, its startup window and its headroom cap off built one")
	}
	unbraked.SetPhysicalFootprintSource(source)
}
