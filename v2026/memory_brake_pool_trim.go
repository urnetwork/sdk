package sdk

// The memory brake's two edges that empty the process's pools (owner
// 2026-12-20, "Also on soft-limit"), beside the memory backstop's line
// (connect pool_retained.go):
//   - the Go total crosses the process's Go soft limit;
//   - the device's headroom cap (memory_brake_headroom.go) reaches its floor.
//
// The backstop's line, 25 MiB of heap objects and stacks at the iOS packet
// tunnel's 32/32, was never crossed at the Go total's peaks on the phones of
// 2026-12-20 (ab11: at most 24.34 MiB, at 0 of 89 peaks), while the pools held
// 0.23 to 1.85 MiB there. On the same traces, sampled every 250 ms as the brake
// samples, the Go total crossed the 32-MiB soft limit 66 times in 106 minutes
// of 16 sessions, and the cap sat at its floor in about four of five samples,
// reaching it about 73 times.
//
// Each edge is the process's, as the pools are: the first device's brake to
// go over empties the pools, and the edge arms again once no device's brake is
// over. So the devices of a hosted process, which read the same process,
// empty the pools once a crossing, not once each; while a brake stays over,
// the pools refill as traffic needs them and nothing empties them again. A
// brake is over only on the samples it reads: one that stops reading the
// process's memory, or ends, leaves the edge.
//
// The brake reads nothing more for them: the Go total and the soft limit are
// its sample's, the cap its own. A sample that moves no edge takes no lock.

import (
	"sync"
	"sync/atomic"

	"github.com/urnetwork/connect/v2026"
)

// One edge that empties the process's pools when the first brake goes over.
type memoryBrakePoolTrimEdge struct {
	name string

	stateLock sync.Mutex
	// the brakes over now
	overCount int

	// the crossings that emptied the pools, and the bytes the pools held then
	trimCount     atomic.Int64
	trimByteCount atomic.Int64
}

var (
	// the Go total over the process's Go soft limit
	memoryBrakeSoftLimitPoolTrim = &memoryBrakePoolTrimEdge{name: "soft_limit"}
	// the headroom cap at its floor
	memoryBrakeHeadroomFloorPoolTrim = &memoryBrakePoolTrimEdge{name: "headroom_floor"}
)

// Moves one brake's side of the edge, held in over, to next. When this makes
// the brake the process's first over, empties the pools and returns the bytes
// they held (connect PoolRetainedStats, less quic-go's, which has no call that
// empties them) and true. Called by the brake that owns over, on its
// goroutine.
func (self *memoryBrakePoolTrimEdge) set(over *bool, next bool) (trimmedByteCount ByteCount, trimmed bool) {
	if *over == next {
		return 0, false
	}
	*over = next
	self.stateLock.Lock()
	if next {
		self.overCount += 1
	} else {
		self.overCount -= 1
	}
	crossed := next && self.overCount == 1
	self.stateLock.Unlock()
	if !crossed {
		return 0, false
	}
	pools := connect.GetPoolRetainedStats()
	connect.ClearMessagePools()
	trimmedByteCount = pools.TotalByteCount() - pools.QuicFreeListByteCount
	self.trimCount.Add(1)
	self.trimByteCount.Add(int64(trimmedByteCount))
	return trimmedByteCount, true
}

// Moves the brake's side of the soft limit's edge for one sample: over when
// the sample read the process's memory and its Go total is past its Go soft
// limit. Runs on the brake's goroutine.
func (self *memoryBrake) applySoftLimitPoolTrim(sample memoryBrakeSample) {
	over := 0 < sample.softLimitByteCount && sample.softLimitByteCount < sample.goTotalByteCount
	if byteCount, trimmed := memoryBrakeSoftLimitPoolTrim.set(&self.softLimitPoolTrimOver, over); trimmed {
		self.log.Infof(
			"[memory]pools emptied on=%s go_total_bytes=%d soft_limit_bytes=%d pool_bytes=%d\n",
			memoryBrakeSoftLimitPoolTrim.name,
			sample.goTotalByteCount,
			sample.softLimitByteCount,
			byteCount,
		)
	}
}

// Moves the brake's side of the headroom floor's edge: over while the cap is
// at its floor. Runs on the brake's goroutine, after applyHeadroom.
func (self *memoryBrake) applyHeadroomFloorPoolTrim() {
	floor := memoryBrakeShareByteCount(self.rootByteCount, self.settings.HeadroomRootFloorFraction)
	over := 0 < self.headroomByteCount && self.headroomByteCount <= floor
	if byteCount, trimmed := memoryBrakeHeadroomFloorPoolTrim.set(&self.headroomFloorPoolTrimOver, over); trimmed {
		self.log.Infof(
			"[memory]pools emptied on=%s headroom_root_bytes=%d pool_bytes=%d\n",
			memoryBrakeHeadroomFloorPoolTrim.name,
			self.headroomByteCount,
			byteCount,
		)
	}
}

// Leaves both edges, for a brake that ends. Runs on the brake's goroutine.
func (self *memoryBrake) leavePoolTrimEdges() {
	memoryBrakeSoftLimitPoolTrim.set(&self.softLimitPoolTrimOver, false)
	memoryBrakeHeadroomFloorPoolTrim.set(&self.headroomFloorPoolTrimOver, false)
}
