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
// here is the retained bytes, against the capacity the limit derives, and the
// outstanding count returning to where it was once every buffer is back.
//
// TestMessagePoolMemoryTargetsCapOnlyMobileReturnedBuffers pins the mobile
// and desktop targets themselves; connect's TestResizeMessagePoolsSplitsBudget
// and TestTrimMessagePoolsToWarmPreservesCapacity pin the split and the trim.

import (
	"runtime/debug"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

const memoryBoundPoolMib = 1024 * 1024

// The bytes every class may retain whatever the targets: the packet classes'
// 256-KiB floor and the 256-KiB floors of the 4- and 8-KiB classes (connect
// packetPoolFloorByteCount, largeObjectPoolFloorByteCount).
const memoryBoundPoolFloorByteCount = ByteCount(3 * 256 * 1024)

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
// does. The mobile branch warms its 256-KiB set the same way.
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
		packetTarget, largeTarget := messagePoolMemoryTargetsForPlatform(limit, mobileRuntime())
		if ByteCount(packetTarget+largeTarget)+memoryBoundPoolFloorByteCount < capacityByteCount {
			t.Fatalf("after %d calls the classes may retain %d, past the limit's targets %d + %d and the floors",
				calls, capacityByteCount, packetTarget, largeTarget)
		}
	}
	t.Logf("%d SetMemoryLimit(%d) calls: %d packet bytes warm, the classes capped at %d",
		calls, limit, first.PacketRetainedByteCount, first.CapacityByteCount)

	// the mobile branch's warm, on the mobile targets it selects first: the
	// 256-KiB reuse set inside the 256-KiB packet cap, however often
	packetTarget, largeTarget := messagePoolMemoryTargetsForPlatform(limit, true)
	SetMessagePoolMemoryTargets(packetTarget, largeTarget)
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
// retained once every buffer is back, at the mobile targets the iOS
// extension's 32-MiB limit selects (256 KiB of packets, 512 KiB of large
// objects) and at the desktop targets of an 8-MiB limit. Each burst holds 1, 2
// and 4 times every class's capacity at once (64 buffers at least, for a class
// that may retain none); what is retained after each is the same, every
// class's capacity, and the outstanding count returns to where it was.
func TestMemoryBoundMessagePoolBurstRetainsAtMostTheCapacity(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	memoryBoundPoolRestore(t)
	for _, c := range []struct {
		mobile bool
		limit  int64
	}{
		{mobile: true, limit: 32 * memoryBoundPoolMib},
		{mobile: false, limit: 8 * memoryBoundPoolMib},
	} {
		packetTarget, largeTarget := messagePoolMemoryTargetsForPlatform(c.limit, c.mobile)
		SetMessagePoolMemoryTargets(packetTarget, largeTarget)
		connect.ClearMessagePools()
		capacityByteCount, _ := memoryBoundPoolClasses(t)
		if ByteCount(packetTarget+largeTarget)+memoryBoundPoolFloorByteCount < capacityByteCount {
			t.Fatalf("mobile %t at %d: the classes may retain %d, past the targets %d + %d and the floors",
				c.mobile, c.limit, capacityByteCount, packetTarget, largeTarget)
		}
		classes := connect.GetMessagePoolClassStats()

		var retainedAfter []ByteCount
		heldMax := 0
		for _, factor := range []int{1, 2, 4} {
			takenBefore, returnedBefore, _ := connect.MessagePoolCounts()
			outstandingBefore := connect.MessagePoolPacketOutstandingCount()
			held := [][]byte{}
			for _, class := range classes {
				for range factor * max(class.Capacity, 64) {
					held = append(held, connect.MessagePoolGet(class.Size))
				}
			}
			heldMax = max(heldMax, len(held))
			for _, buffer := range held {
				connect.MessagePoolReturn(buffer)
			}
			held = nil
			takenAfter, returnedAfter, _ := connect.MessagePoolCounts()
			if takenAfter-takenBefore != returnedAfter-returnedBefore ||
				connect.MessagePoolPacketOutstandingCount() != outstandingBefore {
				t.Fatalf("mobile %t, %dx burst: %d taken, %d returned, %d packets outstanding (before %d)", c.mobile, factor,
					takenAfter-takenBefore, returnedAfter-returnedBefore, connect.MessagePoolPacketOutstandingCount(), outstandingBefore)
			}
			capacityAfter, retained := memoryBoundPoolClasses(t)
			if capacityAfter != capacityByteCount || capacityByteCount < retained {
				t.Fatalf("mobile %t, %dx burst: %d retained in a capacity of %d (was %d)", c.mobile, factor, retained, capacityAfter, capacityByteCount)
			}
			retainedAfter = append(retainedAfter, retained)
		}
		for _, retained := range retainedAfter {
			if retained != capacityByteCount {
				t.Fatalf("mobile %t: the bursts retained %v, want each to leave exactly the %d capacity", c.mobile, retainedAfter, capacityByteCount)
			}
		}
		t.Logf("mobile %t at %d: bursts of up to %d buffers at once retain %v of a %d capacity",
			c.mobile, c.limit, heldMax, retainedAfter, capacityByteCount)
	}
}
