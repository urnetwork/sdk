package sdk

// The memory brake's return of idle memory while the headroom cap holds the
// root at its floor (memory_brake_headroom.go).
//
// The cap is sized from the process's Go total, and the Go total also counts
// memory nothing uses: objects that are dead but not collected yet, and spans
// that are collected but not returned. The runtime keeps both up to lines of
// its own. On a phone it collects at a quarter over the live heap
// (gcPercentForPlatform), and under a soft limit it begins to return spans at
// 95% of the limit (runtime mgcscavenge.go, reduceExtraPercent), 30.4 MiB at
// 32, where the cap's line is 15/16 of it, 30.0. So a process that used its
// memory once comes to rest at 30.0 to 30.5 MiB, past the cap's line and short
// of the runtime's, whatever it still needs, and holds the root at its floor
// for as long as it rests there. On the Android phone of 2026-12-24 with the
// 32-MiB profile the root was at its floor, or less than a step above it, in 873
// of 1,993 five-second rows after the tunnel's start, and in 449 of those the
// dead objects and idle spans alone held it there.
//
// So a sample that leaves the cap at its floor, or less than a step above it,
// collects, and returns that memory to the system, where that gives the root
// back a step or more. The cut comes first, at once and as deep as it is
// without the return: the memory is past the line then, whatever it holds. The
// return only ends the cut sooner, and no line moves for it.
//
// A collection costs the phone 80 to 130 ms of cpu, so it runs only where it
// can help:
//   - the cap without the dead objects and idle spans is a step above its floor
//     or more. A process whose live memory alone is past the line stays as it
//     is: the runtime collects there already, and one more finds nothing;
//   - the device's transfers wanted more root than its floor since the last
//     return (noteHeadroomReturnDemand). To an idle device, and to a download
//     that fits beside what the root holds, the floor costs nothing, and
//     nothing collects for them;
//   - the last return in the process is HeadroomReturnInterval back, and twice
//     that and twice again, up to HeadroomReturnMaxInterval, after each one
//     whose room did not last (HeadroomReturnMinRoomDuration). What is dead is
//     an estimate that also counts objects made since the last collection and
//     still in use, so a return can bring less than it promised. And where the
//     live heap is near the line, it brings the root a step that the next
//     sample takes away again.
//
// It runs only where the process's soft limit is the device's own
// (processMemoryLimitOwned), in the startup window as after it: a collection is
// the whole process's, and in a process of many devices that is a heap this
// device has no part in sizing.
//
// It runs on the brake's goroutine, between two samples. The root is at its
// floor meanwhile, and no sample cuts it deeper.

import (
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"time"
)

// The returns of one process: when the next may run, and what they brought.
type memoryBrakeHeadroomReturn struct {
	stateLock sync.Mutex
	// the last return, and the least time from it to the next
	lastTime time.Time
	wait     time.Duration
	// whether the wait is set for how long the last return's room lasted
	judged bool

	returnCount     atomic.Int64
	returnByteCount atomic.Int64
}

// the process's: the heap and the spans a return empties are
var processMemoryBrakeHeadroomReturn = &memoryBrakeHeadroomReturn{}

// Whether a return may run at now, for a brake whose cap was last off its floor
// at roomTime. One that may is the last return from then on. The first request
// HeadroomReturnInterval after a return judges it: where the room it gave
// lasted, the wait is HeadroomReturnInterval, and where it did not, twice the
// one before.
func (self *memoryBrakeHeadroomReturn) admit(now time.Time, roomTime time.Time, settings *memoryBrakeSettings) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.lastTime.IsZero() {
		sinceLast := now.Sub(self.lastTime)
		if sinceLast < settings.HeadroomReturnInterval {
			return false
		}
		if !self.judged {
			self.judged = true
			if roomTime.Sub(self.lastTime) < settings.HeadroomReturnMinRoomDuration {
				self.wait = min(2*self.wait, settings.HeadroomReturnMaxInterval)
			} else {
				self.wait = settings.HeadroomReturnInterval
			}
		}
		if sinceLast < self.wait {
			return false
		}
	}
	self.lastTime = now
	self.wait = max(self.wait, settings.HeadroomReturnInterval)
	self.judged = false
	return true
}

// What a collection and a return of the idle spans would take off the Go
// total, from runtime/metrics: the heap's objects past those the last
// collection found live, and its free spans. The objects made since then and
// still in use count as dead. No stop of the world and no allocation. Runs on
// the brake's goroutine.
func (self *memoryBrake) readReturnableMemory() ByteCount {
	samples := self.returnableMemorySamples[:]
	metrics.Read(samples)
	value := func(i int) ByteCount {
		if samples[i].Value.Kind() != metrics.KindUint64 {
			return 0
		}
		return ByteCount(samples[i].Value.Uint64())
	}
	objects, live, free := value(0), value(1), value(2)
	return max(0, objects-live) + free
}

// Notes whether the device's transfers want more root than its floor, for one
// sample. They do where a sample at the floor finds less than a step of the
// root free: a transfer that asks for more waits. And they do where the root
// took in as much in a SampleInterval as it has free now: a download cut by
// its receive window asks the root for nothing it does not get, since its peer
// sends less, but what it may have in flight then sets its pace once that much
// arrives in about a round trip, for which SampleInterval stands. A slower
// download and an idle device's packets fit beside what the root holds, and its
// floor costs them nothing. A download that its window holds back over a round
// trip of about a second takes in less than that a sample: it is not seen, and
// stays at the floor. Four reads of the root's counters. Runs on the brake's
// goroutine at each sample.
func (self *memoryBrake) noteHeadroomReturnDemand(now time.Time, atFloor bool, stepByteCount ByteCount) {
	availableByteCount := self.root.Available()
	if atFloor && availableByteCount < stepByteCount {
		self.headroomReturnDemand = true
	}
	elapsed := now.Sub(self.headroomReturnReservedTime)
	if elapsed < self.settings.SampleInterval {
		// the startup window samples more often
		return
	}
	reservedByteCount, _ := self.root.Counts()
	// a late sample finds more taken in, not a faster download
	takenInByteCount := float64(reservedByteCount-self.headroomReturnReservedByteCount) *
		float64(self.settings.SampleInterval) / float64(max(1, elapsed))
	if atFloor && float64(availableByteCount) <= takenInByteCount {
		self.headroomReturnDemand = true
	}
	self.headroomReturnReservedByteCount, self.headroomReturnReservedTime = reservedByteCount, now
}

// Collects and returns the process's idle memory for one sample, once the
// sample's cut is applied, where the cap is at its floor and the return gives
// the root back a step or more. Runs on the brake's goroutine, after apply.
func (self *memoryBrake) applyHeadroomReturn(now time.Time, sample memoryBrakeSample) {
	settings := self.settings
	if settings.HeadroomReturnInterval <= 0 || !self.capsAfterStartup(sample.softLimitByteCount) {
		return
	}
	floor := memoryBrakeShareByteCount(self.rootByteCount, settings.HeadroomRootFloorFraction)
	step := max(1, memoryBrakeShareByteCount(self.rootByteCount, settings.HeadroomRootStepFraction))
	// less than a step above the floor is at it: the cap is in whole steps, and
	// the lowest one it can take ends some bytes above the floor
	atFloor := 0 < self.headroomByteCount && self.headroomByteCount < floor+step
	self.noteHeadroomReturnDemand(now, atFloor, step)
	if !atFloor {
		self.headroomRoomTime = now
		return
	}
	if !self.headroomReturnDemand {
		return
	}
	returnable := self.returnableMemory()
	if liftedByteCount, _ := self.headroomRootAtByteCount(
		max(0, sample.goTotalByteCount-returnable),
		sample.softLimitByteCount,
	); liftedByteCount < floor+step {
		return
	}
	if !self.headroomReturn.admit(now, self.headroomRoomTime, settings) {
		return
	}
	startTime := time.Now()
	self.returnMemory()
	totalByteCount, _ := self.processMemory()
	returned := max(0, sample.goTotalByteCount-totalByteCount)
	self.headroomReturn.returnCount.Add(1)
	self.headroomReturn.returnByteCount.Add(int64(returned))
	self.headroomReturnDemand = false
	self.log.Infof(
		"[memory]idle memory returned go_total_bytes=%d returned_bytes=%d returnable_bytes=%d headroom_root_bytes=%d duration_ms=%d\n",
		totalByteCount,
		returned,
		returnable,
		self.headroomByteCount,
		time.Since(startTime)/time.Millisecond,
	)
}
