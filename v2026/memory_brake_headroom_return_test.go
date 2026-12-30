package sdk

// The memory brake returns the process's idle memory while the headroom cap
// holds the root at its floor (memory_brake_headroom_return.go). Root cause:
// the cap is sized from the Go total, which also counts dead objects and idle
// spans, and the runtime keeps those up to 95% of the soft limit, past the
// cap's line at 15/16 of it. So a phone that had used its memory once rested
// between the two lines with its root at the floor, half, and its downloads
// slow or stopped for up to 90 s, while the memory it still used left room for
// the whole root.

import (
	"runtime"
	"runtime/debug"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Takes byteCount through the root in 256-KiB pieces, none of which stays, as
// a download does.
func memoryBrakeHeadroomReturnTestDownload(t *testing.T, root *connect.TransferMemoryBudget, byteCount ByteCount) {
	t.Helper()
	const pieceByteCount = 256 * 1024
	for taken := ByteCount(0); taken < byteCount; taken += pieceByteCount {
		if !root.TryReserve(pieceByteCount) {
			t.Fatalf("the root did not admit a piece, with %d of %d held", root.UsedByteCount(), root.TotalByteCount())
		}
		root.Release(pieceByteCount)
	}
}

// The real runtime at the 32-MiB soft limit, with the root holding the 1.5 MiB
// a device's never drains and a live heap that leaves room for the whole root,
// a Go total of about 21 MiB. Dead objects take the Go total to 29.5 MiB: the
// next sample cuts the root to its floor, at once, as before. Nothing the
// process uses holds it there, so the sample after it finds the root whole. The
// same once more with the dead objects collected and their spans not returned,
// which the runtime leaves at 29.5 MiB, under its own line of 30.4. Before, both
// held the root at its floor at every sample for as long as the test looked.
func TestMemoryBrakeHeadroomCapEndsWhereOnlyIdleMemoryHoldsTheRoot(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	const mib = memoryBrakeTestMib
	debug.SetMemoryLimit(32 * mib)
	// the test makes the garbage and says when it is collected
	debug.SetGCPercent(-1)
	const nominal = memoryBrakeHeadroomSteadyTestRootByteCount
	settings := memoryBrakeTestIosSettings()
	root := connect.NewTransferMemoryBudget(nominal)
	if !root.TryReserve(3 * mib / 2) {
		t.Fatal("the root did not admit what it holds for good")
	}
	brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
	memoryBrakeOwnsTheProcessMemoryLimit(brake, 32*mib)
	// as run reads it before its first sample
	_, brake.softLimitByteCount = brake.processMemory()
	floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)

	live := [][]byte{}
	fill := func(untilGoTotal ByteCount, keep bool) {
		for {
			if goTotal, _ := brake.readProcessMemory(); untilGoTotal <= goTotal {
				return
			}
			for range 8 {
				block := make([]byte, 16*1024)
				if keep {
					live = append(live, block)
				}
			}
		}
	}
	// past the startup window
	now := time.Now().Add(settings.StartupDuration + time.Minute)
	sample := func() ByteCount {
		now = now.Add(settings.SampleInterval)
		brake.step(now)
		return root.TotalByteCount()
	}

	fill(21*mib, true)
	debug.FreeOSMemory()
	if got := sample(); got != nominal {
		goTotal, _ := brake.readProcessMemory()
		t.Fatalf("with the live heap alone, a Go total of %d, the root's total is %d, want it whole at %d", goTotal, got, nominal)
	}
	for _, c := range []struct {
		name      string
		collected bool
	}{
		{name: "dead objects", collected: false},
		{name: "collected objects whose spans are not returned", collected: true},
	} {
		now = now.Add(time.Minute)
		sample()
		fill(59*mib/2, false)
		if c.collected {
			runtime.GC()
		}
		memoryBrakeHeadroomReturnTestDownload(t, root, floor)
		goTotal, _ := brake.readProcessMemory()
		if got := sample(); got != floor {
			t.Fatalf("%s: at a Go total of %d the root's total is %d, want it cut to its floor %d at once", c.name, goTotal, got, floor)
		}
		if got := sample(); got != nominal {
			count := 1
			for ; got == floor && count < 40; count += 1 {
				got = sample()
			}
			restedGoTotal, _ := brake.readProcessMemory()
			t.Fatalf("%s: %d samples after the cut the root's total is %d of %d, at a Go total of %d; the live heap alone leaves room for all of it",
				c.name, count, got, nominal, restedGoTotal)
		}
	}
	runtime.KeepAlive(live)
}

// A process of a brake's own making: what it uses, what it holds idle, what a
// return takes for idle though it is in use, and the times of the returns.
type memoryBrakeHeadroomReturnTestProcess struct {
	brake *memoryBrake
	root  *connect.TransferMemoryBudget
	floor ByteCount
	step  ByteCount

	usedByteCount     ByteCount
	idleByteCount     ByteCount
	mistakenByteCount ByteCount
	// idle again refillDelay after each return
	refillByteCount ByteCount
	refillDelay     time.Duration

	now        time.Time
	start      time.Time
	returnTime time.Time
	returns    []time.Duration
	// the root's total at each return
	rootTotals []ByteCount
}

// An iOS 32/32 brake past its startup window over a root that holds 1.5 MiB,
// in a one-device process that uses usedByteCount and holds idleByteCount idle.
func newMemoryBrakeHeadroomReturnTestProcess(
	t *testing.T,
	usedByteCount ByteCount,
	idleByteCount ByteCount,
) *memoryBrakeHeadroomReturnTestProcess {
	t.Helper()
	return newMemoryBrakeHeadroomReturnTestProcessWithRoot(t, memoryBrakeHeadroomSteadyTestRootByteCount, usedByteCount, idleByteCount)
}

// The same over a root of rootByteCount.
func newMemoryBrakeHeadroomReturnTestProcessWithRoot(
	t *testing.T,
	rootByteCount ByteCount,
	usedByteCount ByteCount,
	idleByteCount ByteCount,
) *memoryBrakeHeadroomReturnTestProcess {
	t.Helper()
	const mib = memoryBrakeTestMib
	settings := memoryBrakeTestIosSettings()
	root := connect.NewTransferMemoryBudget(rootByteCount)
	if !root.TryReserve(3 * mib / 2) {
		t.Fatal("the root did not admit what it holds for good")
	}
	brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
	memoryBrakeOwnsTheProcessMemoryLimit(brake, 32*mib)
	start := time.Now().Add(settings.StartupDuration + time.Minute)
	process := &memoryBrakeHeadroomReturnTestProcess{
		brake:         brake,
		root:          root,
		floor:         memoryBrakeShareByteCount(brake.rootByteCount, settings.HeadroomRootFloorFraction),
		step:          memoryBrakeShareByteCount(brake.rootByteCount, settings.HeadroomRootStepFraction),
		usedByteCount: usedByteCount,
		idleByteCount: idleByteCount,
		now:           start,
		start:         start,
	}
	brake.headroomReturn = &memoryBrakeHeadroomReturn{}
	// a sample before the first
	brake.headroomReturnReservedTime = start.Add(-settings.SampleInterval)
	brake.processMemory = func() (ByteCount, ByteCount) {
		return process.usedByteCount + process.idleByteCount, 32 * mib
	}
	// as run reads it before its first sample
	_, brake.softLimitByteCount = brake.processMemory()
	brake.returnableMemory = func() ByteCount {
		return process.idleByteCount + process.mistakenByteCount
	}
	brake.returnMemory = func() {
		process.idleByteCount = 0
		process.returnTime = process.now
		process.returns = append(process.returns, process.now.Sub(process.start))
		process.rootTotals = append(process.rootTotals, root.TotalByteCount())
	}
	return process
}

// Samples for duration, with downloadByteCount through the root before each.
func (self *memoryBrakeHeadroomReturnTestProcess) sample(t *testing.T, duration time.Duration, downloadByteCount ByteCount) {
	t.Helper()
	for end := self.now.Add(duration); self.now.Before(end); {
		if 0 < self.refillByteCount && self.refillDelay <= self.now.Sub(self.returnTime) {
			self.idleByteCount = self.refillByteCount
		}
		memoryBrakeHeadroomReturnTestDownload(t, self.root, downloadByteCount)
		self.brake.step(self.now)
		self.now = self.now.Add(self.brake.settings.SampleInterval)
	}
}

// The cut comes first: the return of a sample that takes the root to its floor
// finds it there, and the next sample has it whole. The report counts it.
func TestMemoryBrakeReturnsIdleMemoryAfterTheCut(t *testing.T) {
	const mib = memoryBrakeTestMib
	process := newMemoryBrakeHeadroomReturnTestProcess(t, 21*mib, 9*mib)
	interval := process.brake.settings.SampleInterval
	process.sample(t, interval, process.floor)
	if got := process.root.TotalByteCount(); got != process.floor || !slices.Equal(process.rootTotals, []ByteCount{process.floor}) {
		t.Fatalf("the first sample left the root's total at %d with returns at %v, want its floor %d and one return at it", got, process.rootTotals, process.floor)
	}
	process.sample(t, interval, 0)
	if got := process.root.TotalByteCount(); got != process.brake.rootByteCount || len(process.returns) != 1 {
		t.Fatalf("the sample after the return left the root's total at %d of %d after %d returns", got, process.brake.rootByteCount, len(process.returns))
	}
	if report := process.brake.report(); report.HeadroomReturnCount != 1 || report.HeadroomReturnByteCount != 9*mib {
		t.Fatalf("the brake reports %d returns of %d bytes, want 1 of %d", report.HeadroomReturnCount, report.HeadroomReturnByteCount, 9*mib)
	}
}

// Live memory past the line: an hour of samples with a fast download running and
// the root at its floor collects nothing, with nothing idle, and with idle
// memory that would not give the root a step back. A collection there would
// find nothing and run again and again.
func TestMemoryBrakeDoesNotCollectWhereLiveMemoryHoldsTheRootAtItsFloor(t *testing.T) {
	const mib = memoryBrakeTestMib
	for _, idleByteCount := range []ByteCount{0, mib} {
		process := newMemoryBrakeHeadroomReturnTestProcess(t, 33*mib, idleByteCount)
		process.sample(t, time.Hour, process.floor)
		if got := process.root.TotalByteCount(); got != process.floor || len(process.returns) != 0 {
			t.Fatalf("with %d idle beside a live 33 MiB, the root's total is %d (floor %d) after %d returns, want none", idleByteCount, got, process.floor, len(process.returns))
		}
	}
}

// What a return takes for idle may be in use, and near the line the room it
// gives is soon used again. While a download runs and no return's room lasts,
// the waits between them double from 2 s to 30 s and stay there: where it
// brings nothing, a mebibyte that is there again at the next sample, or all the
// root's room for one sample. One whose room lasts sets the wait back to 2 s.
func TestMemoryBrakeWaitsLongerAfterAReturnWhoseRoomDidNotLast(t *testing.T) {
	const mib = memoryBrakeTestMib
	for _, c := range []struct {
		name              string
		usedByteCount     ByteCount
		mistakenByteCount ByteCount
		refillByteCount   ByteCount
		refillDelay       time.Duration
	}{
		{name: "nothing", usedByteCount: 30 * mib, mistakenByteCount: 6 * mib},
		{name: "a mebibyte until the next sample", usedByteCount: 30 * mib, mistakenByteCount: 6 * mib, refillByteCount: mib},
		{name: "the root's room for one sample", usedByteCount: 21 * mib, refillByteCount: 9 * mib, refillDelay: 500 * time.Millisecond},
	} {
		process := newMemoryBrakeHeadroomReturnTestProcess(t, c.usedByteCount, 0)
		process.mistakenByteCount = c.mistakenByteCount
		process.refillByteCount, process.refillDelay = c.refillByteCount, c.refillDelay
		process.sample(t, 100*time.Second, process.floor)
		want := []time.Duration{0, 4 * time.Second, 12 * time.Second, 28 * time.Second, 58 * time.Second, 88 * time.Second}
		if !slices.Equal(process.returns, want) {
			t.Fatalf("with returns that bring %s they are at %v, want %v", c.name, process.returns, want)
		}

		// 118 s is the next, and from then on the room of each lasts a second
		process.returns = nil
		process.usedByteCount, process.mistakenByteCount = 21*mib, 0
		process.refillByteCount, process.refillDelay = 9*mib, time.Second
		process.sample(t, 25*time.Second, process.floor)
		want = []time.Duration{118 * time.Second, 120 * time.Second, 122 * time.Second, 124 * time.Second}
		if !slices.Equal(process.returns, want) {
			t.Fatalf("with returns whose room lasts a second after ones that bring %s they are at %v, want %v", c.name, process.returns, want)
		}
	}
}

// The roots of a device at 32/32: the iOS packet tunnel's, and the Android
// phone's with the 32-MiB profile.
var memoryBrakeHeadroomReturnTestRootByteCounts = []ByteCount{memoryBrakeHeadroomSteadyTestRootByteCount, 7514793}

// What a process that uses usedByteCount holds idle where the headroom leaves
// the root room for 16 steps and a half: a cap of 16, 11 bytes above its floor.
func (self *memoryBrakeHeadroomReturnTestProcess) idleAtSixteenStepsByteCount() ByteCount {
	const mib = memoryBrakeTestMib
	return 30*mib + self.root.UsedByteCount() - self.usedByteCount - (16*self.step + self.step/2)
}

// The cap is in whole steps, and the lowest it can take, 16 of 32, ends 11
// bytes above the floor. There the root is as short as at its floor: a download
// gets its root back at once too. Before, those 11 bytes passed for room, and
// the root stayed there for as long as the Go total did.
func TestMemoryBrakeReturnsIdleMemoryWhereTheRootIsLessThanAStepAboveItsFloor(t *testing.T) {
	const mib = memoryBrakeTestMib
	for _, rootByteCount := range memoryBrakeHeadroomReturnTestRootByteCounts {
		process := newMemoryBrakeHeadroomReturnTestProcessWithRoot(t, rootByteCount, 21*mib, 0)
		process.idleByteCount = process.idleAtSixteenStepsByteCount()
		interval := process.brake.settings.SampleInterval
		process.sample(t, interval, process.floor)
		if got := process.root.TotalByteCount(); got != 16*process.step || got != process.floor+11 {
			t.Fatalf("the first sample left the root's total at %d, want 16 steps of %d, 11 bytes above its floor %d", got, process.step, process.floor)
		}
		process.sample(t, interval, process.floor)
		if got := process.root.TotalByteCount(); got != rootByteCount || len(process.returns) != 1 {
			t.Errorf("the sample after the return left the root's total at %d of %d after %d returns, want it whole after 1",
				got, rootByteCount, len(process.returns))
		}
	}
}

// And it is no room that lasts: where each return lifts the root for one
// sample, the next finds it at 16 steps and the one after at its floor, the
// waits between the returns double from 2 s to 30 s. Before, those 11 bytes
// passed for room that lasted, and the process collected every 2 s.
func TestMemoryBrakeWaitsLongerWhereTheRootStaysLessThanAStepAboveItsFloor(t *testing.T) {
	const mib = memoryBrakeTestMib
	for _, rootByteCount := range memoryBrakeHeadroomReturnTestRootByteCounts {
		process := newMemoryBrakeHeadroomReturnTestProcessWithRoot(t, rootByteCount, 21*mib, 9*mib)
		interval := process.brake.settings.SampleInterval
		for process.now.Sub(process.start) < 100*time.Second {
			if 0 < len(process.returns) {
				switch process.now.Sub(process.returnTime) {
				case interval:
					process.idleByteCount = 0
				case 2 * interval:
					process.idleByteCount = process.idleAtSixteenStepsByteCount()
				default:
					process.idleByteCount = 9 * mib
				}
			}
			process.sample(t, interval, process.floor)
		}
		want := []time.Duration{0, 4 * time.Second, 12 * time.Second, 28 * time.Second, 58 * time.Second, 88 * time.Second}
		if !slices.Equal(process.returns, want) {
			t.Errorf("over a root of %d, with returns that lift it for one sample, they are at %v, want %v", rootByteCount, process.returns, want)
		}
	}
}

// A live heap so high that no return helps, with a download running: 31 MiB,
// where every return brings a mebibyte and leaves the root at its floor, and
// 27, where it gives the root three steps that the second sample after it takes
// away again. An hour collects no more often than waits that double from 2 s to
// 30 s allow, about twice a minute. A wait that asked only whether a return
// brought memory, or gave the root a step, would stay at 2 s: 1,800 full
// collections an hour, each of 80 to 130 ms on the phone, for nothing.
func TestMemoryBrakeCollectsTwiceAMinuteAtMostWhereNoReturnHelps(t *testing.T) {
	const mib = memoryBrakeTestMib
	const duration = time.Hour
	for _, c := range []struct {
		usedByteCount     ByteCount
		mistakenByteCount ByteCount
		refillByteCount   ByteCount
		refillDelay       time.Duration
	}{
		{usedByteCount: 31 * mib, mistakenByteCount: 8 * mib, refillByteCount: mib},
		{usedByteCount: 27 * mib, refillByteCount: 3 * mib, refillDelay: 500 * time.Millisecond},
	} {
		process := newMemoryBrakeHeadroomReturnTestProcess(t, c.usedByteCount, 0)
		process.mistakenByteCount = c.mistakenByteCount
		process.refillByteCount, process.refillDelay = c.refillByteCount, c.refillDelay
		process.sample(t, duration, process.floor)
		// the first at once, and one after each wait
		settings := process.brake.settings
		most := 1
		for wait, at := settings.HeadroomReturnInterval, time.Duration(0); ; most += 1 {
			wait = min(2*wait, settings.HeadroomReturnMaxInterval)
			if at += wait; duration <= at {
				break
			}
		}
		if len(process.returns) == 0 || most < len(process.returns) {
			t.Fatalf("at a live heap of %d an hour in which no return helps collected %d times, want 1 to %d",
				c.usedByteCount, len(process.returns), most)
		}
	}
}

// The floor costs an idle device nothing, nor a download that fits beside what
// the root holds: with 9 MiB to return, an hour of samples with nothing through
// the root collects nothing, and neither does an hour of a download at
// 2 MiB/s, also where a sample comes late. A download that takes in at each sample as much as the root has free
// gets its root back at once, and so does one that fills it.
func TestMemoryBrakeDoesNotCollectForAnIdleDevice(t *testing.T) {
	const mib = memoryBrakeTestMib
	for _, slowByteCount := range []ByteCount{0, mib / 2} {
		for _, fillsTheRoot := range []bool{false, true} {
			process := newMemoryBrakeHeadroomReturnTestProcess(t, 21*mib, 9*mib)
			interval := process.brake.settings.SampleInterval
			process.sample(t, time.Hour, slowByteCount)
			// and a sample that comes 2 s late, with all it took in by then
			process.now = process.now.Add(8 * interval)
			process.sample(t, interval, 9*slowByteCount)
			if got := process.root.TotalByteCount(); got != process.floor || len(process.returns) != 0 {
				t.Fatalf("with %d bytes a sample through it the root is at %d (floor %d) after %d returns, want none",
					slowByteCount, got, process.floor, len(process.returns))
			}
			free := process.root.Available()
			if fillsTheRoot {
				if !process.root.TryReserve(free) {
					t.Fatal("the root did not admit what it had free")
				}
				process.sample(t, interval, 0)
				process.root.Release(free)
			} else {
				process.sample(t, interval, free)
			}
			if len(process.returns) != 1 {
				t.Fatalf("a download that fills the root (%t) brought %d returns, want 1", fillsTheRoot, len(process.returns))
			}
			process.sample(t, interval, 0)
			if got := process.root.TotalByteCount(); got != process.brake.rootByteCount {
				t.Fatalf("after the return the download's root is at %d of %d", got, process.brake.rootByteCount)
			}
		}
	}
}

// The heap is the process's. A device in a process of many devices, whose soft
// limit is not its own, collects nothing for its root, in its startup window or
// after it, and two devices under a limit of their own (one replacing the
// other) keep the wait between them: the second's root had no room from the
// first's return, so it waits twice as long.
func TestMemoryBrakeCollectsForTheProcessNotForEachDevice(t *testing.T) {
	const mib = memoryBrakeTestMib
	hosted := newMemoryBrakeHeadroomReturnTestProcess(t, 21*mib, 9*mib)
	hosted.brake.processMemoryLimitOwned = func(ByteCount) bool { return false }
	hosted.now = hosted.brake.startupEndTime.Add(-time.Second)
	hosted.sample(t, time.Minute, hosted.floor)
	if len(hosted.returns) != 0 {
		t.Fatalf("a device in a process of many devices collected %d times", len(hosted.returns))
	}
	if report := hosted.brake.report(); report.HeadroomMinRootByteCount != hosted.floor {
		t.Fatalf("the hosted device's window did not take its root to the floor %d: %+v", hosted.floor, report)
	}

	first := newMemoryBrakeHeadroomReturnTestProcess(t, 21*mib, 9*mib)
	second := newMemoryBrakeHeadroomReturnTestProcess(t, 21*mib, 9*mib)
	second.now, second.start = first.now, first.start
	second.brake.headroomReturn = first.brake.headroomReturn
	for range 16 {
		first.sample(t, first.brake.settings.SampleInterval, first.floor)
		second.sample(t, second.brake.settings.SampleInterval, second.floor)
	}
	if len(first.returns) != 1 || len(second.returns) != 0 {
		t.Fatalf("within 4 s two devices of a process collected %d and %d times, want 1 and 0", len(first.returns), len(second.returns))
	}
	second.sample(t, second.brake.settings.SampleInterval, second.floor)
	if len(second.returns) != 1 {
		t.Fatalf("4 s after the first device's return the second collected %d times, want 1", len(second.returns))
	}
}

// A sample at the floor reads the runtime's metrics into the brake's own
// storage: it allocates nothing, though it asks for a return each time.
func TestMemoryBrakeSampleAtTheFloorAllocatesNothing(t *testing.T) {
	if raceEnabled {
		t.Skip("under -race a sample allocates; a sample is measured without -race")
	}
	const mib = memoryBrakeTestMib
	process := newMemoryBrakeHeadroomReturnTestProcess(t, 33*mib, 0)
	process.brake.returnableMemory = func() ByteCount {
		process.brake.readReturnableMemory()
		return 0
	}
	process.sample(t, time.Second, process.floor)
	if count := testing.AllocsPerRun(400, func() {
		process.now = process.now.Add(process.brake.settings.SampleInterval)
		process.brake.step(process.now)
	}); count != 0 {
		t.Errorf("a sample at the floor allocates %.1f times", count)
	}
}
