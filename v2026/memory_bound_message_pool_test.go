package sdk

// The process message pools under the sdk's memory knob (SetMemoryLimit): the
// warm it does at startup and the free-list cap it sets. Both are process
// state, so each test runs in a fresh copy of the test binary
// (runIsolatedLoadTest), where no earlier test's buffers come back into the
// free lists while it counts.
//
// The pools cap what their free lists retain, never what consumers hold
// ("there is no in-flight cap here", connect message_pool.go): the device
// ledgers bound live owners (memory_bound_device_ledger_test.go). So the bound
// here is the retained bytes, against the share of the limit the pools may
// retain (setMessagePoolsForMemoryLimit, a sixteenth), and the outstanding
// count returning to where it was once every buffer is back.
//
// connect's TestResizeMessagePoolsForMemoryBudgetSplitsTheShare pins the
// split, and TestTrimMessagePoolsToWarmPreservesCapacity the trim.

import (
	"runtime/debug"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

const memoryBoundPoolMib = 1024 * 1024

// Puts back what SetMemoryLimit changed for the process.
func memoryBoundPoolRestore(t *testing.T) {
	previousLimit := debug.SetMemoryLimit(-1)
	t.Cleanup(func() {
		connect.SetMemoryBudget(0)
		SetMessagePoolMemoryTargets(connect.InitialMessagePoolByteCount/2, connect.InitialMessagePoolByteCount/2)
		debug.SetMemoryLimit(previousLimit)
	})
}

// The capacity and retained bytes of every class, and whether each class
// retains within its capacity.
func memoryBoundPoolClasses(t *testing.T) (capacityByteCount ByteCount, retainedByteCount ByteCount) {
	t.Helper()
	for _, class := range connect.GetMessagePoolClassStats() {
		if class.Capacity < class.Retained {
			t.Errorf("the %d-byte class retains %d buffers past its capacity %d", class.Size, class.Retained, class.Capacity)
		}
		capacityByteCount += ByteCount(class.Capacity * class.Size)
		retainedByteCount += ByteCount(class.Retained * class.Size)
	}
	return
}

// SetMemoryLimit warms the packet classes once: on this host the historical
// 1-MiB reuse set, which a repeated call (an app that sets its limit on every
// start of its tunnel) tops up to and never past. 64 calls retain what one
// does, inside the limit's share. The mobile branch warms its 256-KiB set the
// same way.
func TestMemoryBoundMessagePoolSetMemoryLimitWarmsOnce(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	memoryBoundPoolRestore(t)
	const limit = int64(32 * memoryBoundPoolMib)
	warmByteCount := ByteCount(memoryBoundPoolMib)
	if mobileRuntime() {
		warmByteCount = mobilePacketPoolWarmByteCount
	}

	connect.ClearMessagePools()
	SetMemoryLimit(limit)
	first := connect.GetMessagePoolAggregateStats()
	if first.PacketRetainedByteCount <= 0 || warmByteCount < first.PacketRetainedByteCount {
		t.Fatalf("one SetMemoryLimit warmed %d packet bytes, want up to the %d-byte warm", first.PacketRetainedByteCount, warmByteCount)
	}
	if first.LargeObjectRetainedByteCount != 0 {
		t.Fatalf("the warm retained %d large-object bytes, want the large classes cold", first.LargeObjectRetainedByteCount)
	}

	calls := 1
	for _, more := range []int{7, 56} {
		for range more {
			SetMemoryLimit(limit)
		}
		calls += more
		stats := connect.GetMessagePoolAggregateStats()
		if stats.PacketRetainedByteCount != first.PacketRetainedByteCount || stats.LargeObjectRetainedByteCount != 0 {
			t.Fatalf("%d SetMemoryLimit calls retain %d packet and %d large-object bytes, one call %d and 0",
				calls, stats.PacketRetainedByteCount, stats.LargeObjectRetainedByteCount, first.PacketRetainedByteCount)
		}
		capacityByteCount, _ := memoryBoundPoolClasses(t)
		if share := connect.MessagePoolMemoryBudgetShareByteCount(limit); share < capacityByteCount {
			t.Fatalf("after %d calls the classes may retain %d, past the limit's %d share", calls, capacityByteCount, share)
		}
	}
	t.Logf("%d SetMemoryLimit(%d) calls: %d packet bytes warm, the classes capped at %d",
		calls, limit, first.PacketRetainedByteCount, first.CapacityByteCount)

	// the mobile branch's warm, in the classes the same limit sizes on every
	// platform: the 256-KiB reuse set, however often
	connect.ClearMessagePools()
	for range 64 {
		connect.WarmMessagePoolsTo(mobilePacketPoolWarmByteCount)
	}
	if stats := connect.GetMessagePoolAggregateStats(); stats.PacketRetainedByteCount <= 0 ||
		mobilePacketPoolWarmByteCount < stats.PacketRetainedByteCount || stats.LargeObjectRetainedByteCount != 0 {
		t.Fatalf("64 mobile warms retain %d packet and %d large-object bytes, want up to %d and 0",
			stats.PacketRetainedByteCount, stats.LargeObjectRetainedByteCount, mobilePacketPoolWarmByteCount)
	}
}

// A burst far past the free lists' capacity leaves at most that capacity
// retained once every buffer is back, and the capacity is inside the limit's
// share, a sixteenth: at the iOS packet tunnel's 32-MiB limit (2 MiB), at 8
// MiB and at Android's 64 MiB, the same rule on every platform. Each class's
// capacity follows the limit: 64 MiB gives each twice 32 MiB's and 8 MiB a
// quarter (a buffer of rounding either way, and the one buffer a shard every
// class keeps). Each burst holds 1, 2 and 4 times every class's capacity at
// once (rounded up to whole rounds of its four shards); what is retained after
// each is the same, every class's capacity, the rest of the burst is dropped
// for the collector, and the outstanding count returns to where it was.
func TestMemoryBoundMessagePoolBurstRetainsAtMostTheCapacity(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	memoryBoundPoolRestore(t)
	classCapacities := map[int64]map[int]int{}
	for _, limit := range []int64{32 * memoryBoundPoolMib, 8 * memoryBoundPoolMib, 64 * memoryBoundPoolMib} {
		sizedByteCount := setMessagePoolsForMemoryLimit(limit)
		connect.ClearMessagePools()
		capacityByteCount, _ := memoryBoundPoolClasses(t)
		share := connect.MessagePoolMemoryBudgetShareByteCount(limit)
		if capacityByteCount != sizedByteCount || share < capacityByteCount {
			t.Fatalf("at %d the classes may retain %d (sized %d), past the limit's %d share", limit, capacityByteCount, sizedByteCount, share)
		}
		classes := connect.GetMessagePoolClassStats()
		classCapacities[limit] = map[int]int{}
		for _, class := range classes {
			if class.Capacity < 4 {
				t.Fatalf("at %d the %d-byte class keeps %d buffers, fewer than one a shard", limit, class.Size, class.Capacity)
			}
			classCapacities[limit][class.Size] = class.Capacity
		}

		var retainedAfter []ByteCount
		heldMax := 0
		for _, factor := range []int{1, 2, 4} {
			takenBefore, returnedBefore, _ := connect.MessagePoolCounts()
			droppedBefore := connect.GetMessagePoolAggregateStats().Dropped
			outstandingBefore := connect.MessagePoolPacketOutstandingCount()
			// a whole number of rounds over the four shards, so each shard
			// is filled whatever shard the takes start on
			held := [][]byte{}
			for _, class := range classes {
				for range factor * ((class.Capacity + 3) / 4 * 4) {
					held = append(held, connect.MessagePoolGet(class.Size))
				}
			}
			heldMax = max(heldMax, len(held))
			for _, buffer := range held {
				connect.MessagePoolReturn(buffer)
			}
			takenAfter, returnedAfter, _ := connect.MessagePoolCounts()
			if takenAfter-takenBefore != returnedAfter-returnedBefore ||
				connect.MessagePoolPacketOutstandingCount() != outstandingBefore {
				t.Fatalf("at %d, %dx burst: %d taken, %d returned, %d packets outstanding (before %d)", limit, factor,
					takenAfter-takenBefore, returnedAfter-returnedBefore, connect.MessagePoolPacketOutstandingCount(), outstandingBefore)
			}
			capacityAfter, retained := memoryBoundPoolClasses(t)
			if capacityAfter != capacityByteCount || capacityByteCount < retained {
				t.Fatalf("at %d, %dx burst: %d retained in a capacity of %d (was %d)", limit, factor, retained, capacityAfter, capacityByteCount)
			}
			heldCapacityCount := 0
			for _, class := range classes {
				heldCapacityCount += class.Capacity
			}
			if dropped := connect.GetMessagePoolAggregateStats().Dropped - droppedBefore; dropped != uint64(len(held)-heldCapacityCount) {
				t.Fatalf("at %d, %dx burst of %d buffers into %d of capacity dropped %d", limit, factor, len(held), heldCapacityCount, dropped)
			}
			retainedAfter = append(retainedAfter, retained)
		}
		for _, retained := range retainedAfter {
			if retained != capacityByteCount {
				t.Fatalf("at %d: the bursts retained %v, want each to leave exactly the %d capacity", limit, retainedAfter, capacityByteCount)
			}
		}
		t.Logf("at %d: bursts of up to %d buffers at once retain %v of a %d capacity (share %d), classes %v",
			limit, heldMax, retainedAfter, capacityByteCount, share, classCapacities[limit])
	}
	for size, capacity := range classCapacities[32*memoryBoundPoolMib] {
		if double := classCapacities[64*memoryBoundPoolMib][size]; double < 2*capacity-1 || 2*capacity+1 < double {
			t.Errorf("the %d-byte class keeps %d at 32 MiB and %d at 64 MiB, not twice", size, capacity, double)
		}
		if quarter := classCapacities[8*memoryBoundPoolMib][size]; quarter < capacity/4-1 || max(4, capacity/4+1) < quarter {
			t.Errorf("the %d-byte class keeps %d at 32 MiB and %d at 8 MiB, not a quarter", size, capacity, quarter)
		}
	}
}
