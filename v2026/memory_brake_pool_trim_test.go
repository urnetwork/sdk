package sdk

// The memory brake empties the process's pools once when the Go total crosses
// the Go soft limit and once when the headroom cap reaches its floor (owner
// 2026-12-20, "Also on soft-limit"; memory_brake_pool_trim.go). Root cause:
// only the memory backstop's 25-MiB line of heap objects and stacks emptied
// them, and on the phones of 2026-12-20 it was never crossed, while the Go
// total passed the soft limit and the cap sat at its floor with the pools
// holding up to 1.85 MiB.
//
// Each test runs in a process of its own: the pools and the edges are the
// process's.

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The free buffers of 12288 bytes the tests fill the pools with: a class the
// test's own work does not touch.
const memoryBrakePoolTrimTestByteCount = 12288
const memoryBrakePoolTrimTestCount = 60

// The pools sized as the iOS packet tunnel sizes them, emptied, then given
// back the test's buffers.
func memoryBrakePoolTrimTestFill() {
	connect.ResizeMessagePoolsForMemoryBudget(iosPacketTunnelMemoryTargetByteCount)
	poolRetainedTestFill(memoryBrakePoolTrimTestByteCount, memoryBrakePoolTrimTestCount)
}

// Fails unless the pools hold want of the test's buffers free and the edges
// have emptied them softLimit and headroomFloor times.
func memoryBrakePoolTrimTestRequire(t *testing.T, when string, want int, softLimit int64, headroomFloor int64) {
	t.Helper()
	synctest.Wait()
	if free := poolRetainedTestFree(t, memoryBrakePoolTrimTestByteCount); free != want {
		t.Fatalf("MEMORY_BRAKE_POOL_TRIM: %s the pools hold %d free buffers, want %d", when, free, want)
	}
	if got := memoryBrakeSoftLimitPoolTrim.trimCount.Load(); got != softLimit {
		t.Fatalf("MEMORY_BRAKE_POOL_TRIM: %s the soft limit's edge emptied the pools %d times, want %d", when, got, softLimit)
	}
	if got := memoryBrakeHeadroomFloorPoolTrim.trimCount.Load(); got != headroomFloor {
		t.Fatalf("MEMORY_BRAKE_POOL_TRIM: %s the headroom floor's edge emptied the pools %d times, want %d", when, got, headroomFloor)
	}
}

// An iOS 32/32 brake over an 8-MiB root, in a process whose soft limit is
// the device's own, as on the phone, so it samples every 250 ms after its
// startup window. Runs in the caller's bubble from now; past its window
// after memoryBrakePoolTrimTestSettle.
func memoryBrakePoolTrimTestBrake(t *testing.T, process *memoryBrakeTestProcess) (*memoryBrake, *connect.TransferMemoryBudget, context.CancelFunc) {
	t.Helper()
	return memoryBrakePoolTrimTestBrakeWithRoot(t, process, 8*memoryBrakeTestMib)
}

// The same over a root of rootByteCount.
func memoryBrakePoolTrimTestBrakeWithRoot(
	t *testing.T,
	process *memoryBrakeTestProcess,
	rootByteCount ByteCount,
) (*memoryBrake, *connect.TransferMemoryBudget, context.CancelFunc) {
	t.Helper()
	root := connect.NewTransferMemoryBudget(rootByteCount)
	brake, _, _ := memoryBrakeStartupTestBrake(root, memoryBrakeTestIosSettings())
	brake.processMemory = process.read
	brake.processMemoryLimitOwned = func(ByteCount) bool { return true }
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
	return brake, root, cancel
}

// Waits out the startup window and a few samples after it.
func memoryBrakePoolTrimTestSettle() {
	time.Sleep(31 * time.Second)
	synctest.Wait()
}

// The Go total crosses the 32-MiB soft limit with the root holding its whole
// 8 MiB, so the headroom cap stays above its floor (5 MiB at a Go total of 33)
// and only the soft limit's edge moves. Under the soft limit the pools keep
// their buffers; the sample past it empties them; the samples that stay past
// it leave the refilled pools alone; a sample back under arms the edge, and
// the next crossing empties them again.
func TestMemoryBrakeEmptiesThePoolsWhenTheGoTotalCrossesTheSoftLimit(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		process := &memoryBrakeTestProcess{}
		process.softLimitByteCount.Store(32 * mib)
		process.goTotalByteCount.Store(16 * mib)
		brake, root, _ := memoryBrakePoolTrimTestBrake(t, process)
		if !root.TryReserve(8 * mib) {
			t.Fatal("the root did not admit its whole total")
		}
		memoryBrakePoolTrimTestSettle()
		memoryBrakePoolTrimTestFill()
		time.Sleep(time.Second)
		memoryBrakePoolTrimTestRequire(t, "under the soft limit", memoryBrakePoolTrimTestCount, 0, 0)

		for crossing := range 2 {
			process.goTotalByteCount.Store(33 * mib)
			time.Sleep(300 * time.Millisecond)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("after crossing %d", crossing), 0, int64(crossing+1), 0)
			if floor := memoryBrakeShareByteCount(brake.rootByteCount, brake.settings.HeadroomRootFloorFraction); brake.report().HeadroomRootByteCount <= floor {
				t.Fatalf("the headroom cap is at its floor %d: %+v", floor, brake.report())
			}
			memoryBrakePoolTrimTestFill()
			time.Sleep(2 * time.Second)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("8 samples over the soft limit after crossing %d", crossing), memoryBrakePoolTrimTestCount, int64(crossing+1), 0)
			process.goTotalByteCount.Store(31 * mib)
			time.Sleep(time.Second)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("back under the soft limit after crossing %d", crossing), memoryBrakePoolTrimTestCount, int64(crossing+1), 0)
		}
	})
}

// With the root empty the cap reaches its floor at a Go total of 29 MiB,
// under the 32-MiB soft limit: the room under the soft limit less its 2-MiB
// margin is 1 MiB, less than half the root. The sample that takes the cap to
// its floor empties the pools; the samples that keep it there leave the
// refilled pools alone; a cap lifted off its floor arms the edge, and the next
// fall to the floor empties them again.
func TestMemoryBrakeEmptiesThePoolsWhenTheHeadroomCapReachesItsFloor(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		process := &memoryBrakeTestProcess{}
		process.softLimitByteCount.Store(32 * mib)
		process.goTotalByteCount.Store(16 * mib)
		brake, _, _ := memoryBrakePoolTrimTestBrake(t, process)
		floor := memoryBrakeShareByteCount(brake.rootByteCount, brake.settings.HeadroomRootFloorFraction)
		memoryBrakePoolTrimTestSettle()
		memoryBrakePoolTrimTestFill()
		time.Sleep(time.Second)
		memoryBrakePoolTrimTestRequire(t, "with no cap", memoryBrakePoolTrimTestCount, 0, 0)

		for crossing := range 2 {
			process.goTotalByteCount.Store(29 * mib)
			time.Sleep(300 * time.Millisecond)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("after fall %d", crossing), 0, 0, int64(crossing+1))
			if got := brake.report().HeadroomRootByteCount; got != floor {
				t.Fatalf("the headroom cap is %d, want its floor %d", got, floor)
			}
			memoryBrakePoolTrimTestFill()
			time.Sleep(2 * time.Second)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("8 samples at the floor after fall %d", crossing), memoryBrakePoolTrimTestCount, 0, int64(crossing+1))
			process.goTotalByteCount.Store(16 * mib)
			time.Sleep(time.Second)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("off the floor after fall %d", crossing), memoryBrakePoolTrimTestCount, 0, int64(crossing+1))
		}
	})
}

// The Go total that leaves an empty root of rootByteCount room for 16 of its
// steps and a half under the 32-MiB soft limit's line, 30 MiB: a headroom cap of
// 16 steps, the lowest it can take, 11 bytes above its floor at 32/32.
func memoryBrakePoolTrimTestSixteenStepsGoTotal(settings *memoryBrakeSettings, rootByteCount ByteCount) (goTotalByteCount ByteCount, capByteCount ByteCount) {
	step := memoryBrakeShareByteCount(rootByteCount, settings.HeadroomRootStepFraction)
	return 30*memoryBrakeTestMib - (16*step + step/2), 16 * step
}

// Fails unless the pools hold want of the test's buffers free, the headroom
// floor's edge has emptied them trimCount times since before, and the cap is
// capByteCount.
func memoryBrakePoolTrimTestCheck(t *testing.T, when string, brake *memoryBrake, before int64, want int, trimCount int64, capByteCount ByteCount) {
	t.Helper()
	synctest.Wait()
	if got := brake.report().HeadroomRootByteCount; got != capByteCount {
		t.Fatalf("MEMORY_BRAKE_POOL_TRIM: over a root of %d %s the cap is %d, want %d", brake.rootByteCount, when, got, capByteCount)
	}
	free, got := poolRetainedTestFree(t, memoryBrakePoolTrimTestByteCount), memoryBrakeHeadroomFloorPoolTrim.trimCount.Load()-before
	if free != want || got != trimCount {
		t.Errorf("MEMORY_BRAKE_POOL_TRIM: over a root of %d %s the pools hold %d free buffers after %d times emptied, want %d after %d",
			brake.rootByteCount, when, free, got, want, trimCount)
	}
}

// The cap is in whole steps, and the lowest it can take ends 11 bytes above
// its floor, over the iOS packet tunnel's root and over the Android phone's.
// The root is as short there as at the floor, so the pools are emptied there
// too, once. Before, those 11 bytes passed for room, and a process whose Go
// total rested there kept up to 1.85 MiB in its pools while its transfers had
// half a root.
func TestMemoryBrakeEmptiesThePoolsWhereTheHeadroomCapStopsLessThanAStepAboveItsFloor(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		for _, rootByteCount := range memoryBrakeHeadroomReturnTestRootByteCounts {
			const mib = memoryBrakeTestMib
			process := &memoryBrakeTestProcess{}
			process.softLimitByteCount.Store(32 * mib)
			process.goTotalByteCount.Store(16 * mib)
			brake, _, cancel := memoryBrakePoolTrimTestBrakeWithRoot(t, process, rootByteCount)
			goTotal, sixteenSteps := memoryBrakePoolTrimTestSixteenStepsGoTotal(brake.settings, rootByteCount)
			if floor := memoryBrakeShareByteCount(rootByteCount, brake.settings.HeadroomRootFloorFraction); sixteenSteps != floor+11 {
				t.Fatalf("16 steps of a root of %d are %d, want 11 bytes above its floor %d", rootByteCount, sixteenSteps, floor)
			}
			before := memoryBrakeHeadroomFloorPoolTrim.trimCount.Load()
			memoryBrakePoolTrimTestSettle()
			memoryBrakePoolTrimTestFill()
			memoryBrakePoolTrimTestCheck(t, "with no cap", brake, before, memoryBrakePoolTrimTestCount, 0, 0)

			process.goTotalByteCount.Store(goTotal)
			time.Sleep(300 * time.Millisecond)
			memoryBrakePoolTrimTestCheck(t, "with the cap at 16 steps", brake, before, 0, 1, sixteenSteps)
			memoryBrakePoolTrimTestFill()
			time.Sleep(2 * time.Second)
			memoryBrakePoolTrimTestCheck(t, "8 samples later", brake, before, memoryBrakePoolTrimTestCount, 1, sixteenSteps)
			// the device ends, and with it its side of the edge
			cancel()
			synctest.Wait()
		}
	})
}

// A cap that moves between its floor and 16 steps has not left its floor: the
// refilled pools are left alone, however often it does. Before, each way back
// to the floor emptied them again, and the traffic allocated its buffers anew.
func TestMemoryBrakeKeepsThePoolsWhileTheHeadroomCapStaysLessThanAStepAboveItsFloor(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		for _, rootByteCount := range memoryBrakeHeadroomReturnTestRootByteCounts {
			const mib = memoryBrakeTestMib
			process := &memoryBrakeTestProcess{}
			process.softLimitByteCount.Store(32 * mib)
			process.goTotalByteCount.Store(16 * mib)
			brake, _, cancel := memoryBrakePoolTrimTestBrakeWithRoot(t, process, rootByteCount)
			goTotal, sixteenSteps := memoryBrakePoolTrimTestSixteenStepsGoTotal(brake.settings, rootByteCount)
			floor := memoryBrakeShareByteCount(rootByteCount, brake.settings.HeadroomRootFloorFraction)
			before := memoryBrakeHeadroomFloorPoolTrim.trimCount.Load()
			memoryBrakePoolTrimTestSettle()
			process.goTotalByteCount.Store(29 * mib)
			time.Sleep(300 * time.Millisecond)
			memoryBrakePoolTrimTestFill()
			memoryBrakePoolTrimTestCheck(t, "at the floor", brake, before, memoryBrakePoolTrimTestCount, 1, floor)

			for range 4 {
				process.goTotalByteCount.Store(goTotal)
				time.Sleep(time.Second)
				memoryBrakePoolTrimTestCheck(t, "with the cap at 16 steps after its floor", brake, before, memoryBrakePoolTrimTestCount, 1, sixteenSteps)
				process.goTotalByteCount.Store(29 * mib)
				time.Sleep(time.Second)
				memoryBrakePoolTrimTestCheck(t, "back at the floor from 16 steps", brake, before, memoryBrakePoolTrimTestCount, 1, floor)
			}
			// the device ends, and with it its side of the edge
			cancel()
			synctest.Wait()
		}
	})
}

// The devices of one process read the same process: their brakes cross
// together, and the first to cross empties the pools, at each edge; the edge
// arms again when every brake is back under.
func TestMemoryBrakesOfOneProcessEmptyThePoolsOnceACrossing(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		process := &memoryBrakeTestProcess{}
		process.softLimitByteCount.Store(32 * mib)
		process.goTotalByteCount.Store(16 * mib)
		roots := []*connect.TransferMemoryBudget{}
		for range 8 {
			_, root, _ := memoryBrakePoolTrimTestBrake(t, process)
			roots = append(roots, root)
		}
		memoryBrakePoolTrimTestSettle()
		memoryBrakePoolTrimTestFill()

		// every root empty: the caps fall to their floors at 29 MiB
		for fall := range 2 {
			process.goTotalByteCount.Store(29 * mib)
			time.Sleep(300 * time.Millisecond)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("after the 8 brakes' fall %d", fall), 0, 0, int64(fall+1))
			memoryBrakePoolTrimTestFill()
			time.Sleep(2 * time.Second)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("8 samples at the floors after fall %d", fall), memoryBrakePoolTrimTestCount, 0, int64(fall+1))
			process.goTotalByteCount.Store(16 * mib)
			time.Sleep(time.Second)
		}

		// every root full: past the soft limit the caps stay above their floors
		for _, root := range roots {
			if !root.TryReserve(8 * mib) {
				t.Fatal("a root did not admit its whole total")
			}
		}
		for crossing := range 2 {
			process.goTotalByteCount.Store(33 * mib)
			time.Sleep(300 * time.Millisecond)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("after the 8 brakes' crossing %d", crossing), 0, int64(crossing+1), 2)
			memoryBrakePoolTrimTestFill()
			time.Sleep(2 * time.Second)
			memoryBrakePoolTrimTestRequire(t, fmt.Sprintf("8 samples over after crossing %d", crossing), memoryBrakePoolTrimTestCount, int64(crossing+1), 2)
			process.goTotalByteCount.Store(31 * mib)
			time.Sleep(time.Second)
		}
	})
}

// A brake that ends over an edge leaves it: a device closed while the process
// is past its soft limit does not hold the edge for the process's other
// devices, whose next crossing empties the pools.
func TestMemoryBrakeThatEndsLeavesItsPoolTrimEdges(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		process := &memoryBrakeTestProcess{}
		process.softLimitByteCount.Store(32 * mib)
		process.goTotalByteCount.Store(16 * mib)
		_, root, cancel := memoryBrakePoolTrimTestBrake(t, process)
		if !root.TryReserve(8 * mib) {
			t.Fatal("the root did not admit its whole total")
		}
		memoryBrakePoolTrimTestSettle()
		process.goTotalByteCount.Store(33 * mib)
		time.Sleep(300 * time.Millisecond)
		memoryBrakePoolTrimTestRequire(t, "after the first device's crossing", 0, 1, 0)
		cancel()
		synctest.Wait()

		// the process is past its soft limit when the next device starts
		_, root, _ = memoryBrakePoolTrimTestBrake(t, process)
		if !root.TryReserve(8 * mib) {
			t.Fatal("the root did not admit its whole total")
		}
		memoryBrakePoolTrimTestFill()
		memoryBrakePoolTrimTestSettle()
		memoryBrakePoolTrimTestRequire(t, "after the closed device's brake ended and the next one sampled", 0, 2, 0)
	})
}

// The edges cost a sample nothing beyond what it reads: 400 samples past the
// soft limit with the cap at its floor, after the crossing, allocate nothing,
// as 400 under it do.
func TestMemoryBrakePoolTrimEdgesCostASampleNothing(t *testing.T) {
	if raceEnabled {
		t.Skip("under -race a sample allocates; a sample is measured without -race")
	}
	if scratchDeviceInFreshProcess(t) {
		return
	}
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		process := &memoryBrakeTestProcess{}
		process.softLimitByteCount.Store(32 * mib)
		process.goTotalByteCount.Store(16 * mib)
		brake, _, _ := memoryBrakePoolTrimTestBrake(t, process)
		memoryBrakePoolTrimTestSettle()
		for _, goTotal := range []ByteCount{16 * mib, 33 * mib} {
			process.goTotalByteCount.Store(goTotal)
			time.Sleep(time.Second)
			synctest.Wait()
			const count = 400
			readCount := process.readCount.Load()
			byteCount, _ := scratchDeviceAllocationsPerCall(1, func() {
				time.Sleep(count * brake.settings.SampleInterval)
				synctest.Wait()
			})
			if samples := process.readCount.Load() - readCount; samples != count {
				t.Fatalf("the brake took %d samples, want %d", samples, count)
			}
			t.Logf("a sample at a Go total of %d MiB: %.0f bytes", goTotal/mib, byteCount/count)
			if 0 < byteCount {
				t.Errorf("400 samples at a Go total of %d MiB allocate %.0f bytes", goTotal/mib, byteCount)
			}
		}
		if memoryBrakeSoftLimitPoolTrim.trimCount.Load() != 1 || memoryBrakeHeadroomFloorPoolTrim.trimCount.Load() != 1 {
			t.Fatalf("the edges emptied the pools %d and %d times, want once each",
				memoryBrakeSoftLimitPoolTrim.trimCount.Load(), memoryBrakeHeadroomFloorPoolTrim.trimCount.Load())
		}
	})
}
