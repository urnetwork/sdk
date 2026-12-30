package sdk

// The memory brake on a device (memory_brake.go) over a long life: it samples
// the host's footprint at 4 Hz, whatever the footprint does, keeps a fixed
// state however often it engages and releases, and its goroutine is one of
// the device's lifecycle workers, which the device's close joins.
//
// TestMemoryBrakeEngagesAtTheFootprintThresholdShrinkingTheRoot pins the
// 4-Hz read over ten seconds and TestMemoryBrakeReleasesWithHysteresis one
// cycle; these tests drive hundreds of cycles over hours of the bubble's time
// and close a device under its brake.

import (
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Engage and release cycles, 10, 100 and 400 of them, each a burst past the
// iOS threshold and a quiet long enough to restore the root in its steps: the
// brake reads the footprint exactly four times a second of the bubble's time,
// engages once a cycle, leaves the root whole after each release, and holds
// its state in fixed fields (no slice, map or channel by value), so the cycles
// leave nothing behind.
func TestMemoryBoundMemoryBrakeSamplesAtFourHertzWithAFixedState(t *testing.T) {
	// the fields a value of a type holds that can grow after it is made: a
	// slice, a map or a channel, in it or in a struct or array it holds by
	// value. What it points to is another owner's, and is not followed.
	var growableFields func(fieldType reflect.Type, path string) []string
	growableFields = func(fieldType reflect.Type, path string) []string {
		switch fieldType.Kind() {
		case reflect.Slice, reflect.Map, reflect.Chan:
			return []string{path + " " + fieldType.String()}
		case reflect.Array:
			return growableFields(fieldType.Elem(), path+"[]")
		case reflect.Struct:
			fields := []string{}
			for i := range fieldType.NumField() {
				field := fieldType.Field(i)
				fields = append(fields, growableFields(field.Type, path+"."+field.Name)...)
			}
			return fields
		default:
			return nil
		}
	}
	if fields := growableFields(reflect.TypeFor[memoryBrake](), "memoryBrake"); len(fields) != 0 {
		t.Fatalf("the brake holds state that can grow: %v", fields)
	}

	synctest.Test(t, func(t *testing.T) {
		const rootByteCount = 8 * memoryBrakeTestMib
		root := connect.NewTransferMemoryBudget(rootByteCount)
		settings := memoryBrakeTestIosSettings()
		var recorded atomic.Int64
		brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, func(int64) {
			recorded.Add(1)
		})
		memoryBrakeTestNoSoftLimit(brake)
		source := &memoryBrakeTestSource{}
		source.byteCount.Store(30 * memoryBrakeTestMib)
		brake.setSource(source)
		memoryBrakeTestRun(t, brake)

		// a quiet that restores the root: the hold, then every step
		quiet := settings.ReleaseHold + time.Duration(settings.RestoreStepCount+1)*settings.RestoreStepInterval
		samplesPerSecond := int64(time.Second / settings.SampleInterval)
		elapsed := time.Duration(0)
		cycles := 0
		for _, count := range []int{10, 100, 400} {
			for cycles < count {
				source.byteCount.Store(settings.EngageByteCount + memoryBrakeTestMib)
				time.Sleep(time.Second)
				synctest.Wait()
				if got := root.TotalByteCount(); got != rootByteCount/2 {
					t.Fatalf("cycle %d: the burst left the root at %d, want %d", cycles, got, rootByteCount/2)
				}
				source.byteCount.Store(settings.ReleaseByteCount - memoryBrakeTestMib)
				time.Sleep(quiet)
				synctest.Wait()
				if got := root.TotalByteCount(); got != rootByteCount {
					t.Fatalf("cycle %d: the quiet left the root at %d, want it whole at %d", cycles, got, rootByteCount)
				}
				elapsed += time.Second + quiet
				cycles += 1
			}
			wantSamples := int64(elapsed/time.Second) * samplesPerSecond
			if got := source.readCount.Load(); got != wantSamples || recorded.Load() != wantSamples {
				t.Fatalf("after %d cycles (%s) the brake read %d samples and recorded %d, want %d (4 Hz)",
					cycles, elapsed, got, recorded.Load(), wantSamples)
			}
			if state, engageCount := brake.snapshot(); state != memoryBrakeReleased || engageCount != int64(cycles) {
				t.Fatalf("after %d cycles the brake is %s after %d engages", cycles, state, engageCount)
			}
		}
		t.Logf("%d cycles over %s: %d samples at 4 Hz, the root whole after each", cycles, elapsed, source.readCount.Load())
	})
}

// A device on the iOS policy runs its brake on a lifecycle goroutine from its
// constructor, and its close joins it: once the device has joined no
// goroutine is in the brake's loop. In a fresh process, so no other test's
// device counts.
func TestMemoryBoundMemoryBrakeGoroutineJoinsOnDeviceClose(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	brakeRunning := func() int {
		buffer := make([]byte, 4*1024*1024)
		stacks := string(buffer[:runtime.Stack(buffer, true)])
		return strings.Count(stacks, "(*memoryBrake).run(")
	}
	before := brakeRunning()

	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(28*memoryBrakeTestMib, "android", true)
	settings.DisableLogging = true
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "memory-bound-brake", "test", "0",
		fixture.instanceId, settings, connect.NewId(), true,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	if device.memoryBrake == nil {
		t.Fatal("the iOS policy built no brake")
	}
	source := &memoryBrakeTestSource{reads: make(chan struct{})}
	source.byteCount.Store(30 * memoryBrakeTestMib)
	device.SetPhysicalFootprintSource(source)
	// a read is the brake's loop running
	select {
	case <-source.reads:
	case <-time.After(30 * time.Second):
		t.Fatal("the device's brake never read the footprint")
	}
	if got := brakeRunning(); got != before+1 {
		t.Fatalf("%d brake loops run with the device, want %d", got, before+1)
	}
	// the brake may be in a read when the device closes; let it return
	go func() {
		for range source.reads {
		}
	}()

	if !device.WaitForClose(30_000) {
		t.Fatal("the device did not join")
	}
	if got := brakeRunning(); got != before {
		t.Fatalf("%d brake loops run after the device joined, want %d", got, before)
	}
	// a send now would panic: nothing is left to read the footprint
	close(source.reads)
}
