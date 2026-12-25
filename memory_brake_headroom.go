//go:build !sidecar_page

package sdk

// The root's measured headroom cap: the transfer root sized to the room the
// process has under its Go soft limit, in the startup window (owner
// 2026-12-17) and, in a process whose soft limit is the device's own, after
// it (owner 2026-12-19, "measured cap always on", in one-device processes).
//
// The device's ledgers are sized from its memory target as if the target
// were all the process had to hold, but the process's Go total also carries
// memory no ledger charges: the rest of the network space, the api and its DoH
// resolvers, goroutine stacks, the flow table. On the
// owner's phone that untracked memory was about 26 MiB of a 32-MiB Go soft
// limit when the tunnel started, and when the window connected and the held
// flows came in, the root (7.67 MiB at 32/32) filled on top of it, past the
// soft limit and on to the kill. After the start it stays: on the phones of
// 2026-12-19 a Go total above 32 MiB was about 16.5 MiB of live heap, 6.3 of
// span slack, 6.2 of runtime metadata and 4.1 of stacks, with no free memory
// or garbage left, the collector's goal at the live heap and about 37
// collections a second, and the live heap followed the root's charge
// (about 10.9 MiB + 0.88 of it). Only about 4.8 MiB of the root fit under
// 32, and with the cap only in the window and the steady brake at a 42-MiB
// footprint, the phones sat at 34-37 MiB for minutes.
//
// On each sample that reads the process's memory, in the window and, where
// the device owns its process's soft limit, after it, the brake caps the
// root's admissible total at what the process has room for:
//
//	untracked = Go total - the device's ledgers' charged bytes
//	cap = soft limit - margin - untracked - the other ledgers' charged bytes
//	    = the root's charged bytes + (soft limit - margin - Go total)
//
// rounded down to a step and kept between a floor, half the root's total (the
// steady brake's cut, below which the window starves), and the root's total.
// The ledgers are the device's own: the transfer root, the dial ledger, the dns
// share and the carriers' budget, and with them what the process's pools hold
// free (connect GetPoolRetainedStats) and what the space's extender directory
// holds (connect ExtenderDirectory.HeldByteCount). The other ledgers' charges
// come off the cap because they hold real memory beside the root's, and may
// grow on their own;
// the root is the ledger that grows with the held flows. So the root may hold
// what it holds now and grow by the room left under the line, and the cap
// binds only while the Go total is within the root's unused share of the line:
// a process well under its soft limit is not capped. A cap below what
// the root holds evicts nothing: TransferMemoryBudget's live limit only refuses
// new data, owners keep what they hold and drain inside the lower total, the
// receivers' advertised windows follow the root's live share down so the peers
// send less instead of being refused, and the exact head of a held sequence and
// the run just above it (connect
// ReceiveBufferSettings.ReceiveHeadRunMaxByteCount) still reserve up to the
// root's nominal total, so a cut never pins a hold. The steady brake's cut is
// the same mechanism; the root's total is the lower of the two. A cap that
// rises sets the live limit up, which grants the budget's queued waiters and
// wakes its capacity waiters (connect TransferMemoryBudget.SetTotalByteCount),
// so a sender waiting on the root goes on.
//
// The cap is a function of the sample and of what the ledgers hold then: no
// state but the time of its last change carries from one sample to the next,
// so it never ratchets down.
// A phone that sits at its soft limit is capped while it sits there, and the
// cap releases as the memory frees. Where only memory nothing uses holds the
// cap at its floor, the brake returns that memory
// (memory_brake_headroom_return.go). A cap that falls applies at once; one that
// rises waits memoryBrakeSettings.HeadroomInterval after the last change. In
// the window the brake samples every StartupSampleInterval (50 ms), after it
// every SampleInterval (250 ms), with the steady brake's footprint read where
// there is one. A process without a Go soft limit has no line and no cap.
//
// After the window the cap is the device's only where the process's soft
// limit is: where the app handed the sdk the limit in force
// (SetMemoryLimit, processMemoryLimitOwned), as the phone and desktop apps
// do, and the process runs the one device under it. The difference is by who
// owns the process's limit, not by platform: the Go total the cap measures is
// the whole process's, so in a process of many devices (the hosted proxies,
// thousands of low-memory devices under one limit that the host sets itself
// and its processes sit at; a provider swarm) it is every device's at once,
// and a process sitting at its limit would hold every device's root at its
// floor, halving each one's downloads on long links, for as long as it sat
// there, with each device's brake sampling at 4 Hz for good, about 8% of a
// core for 2,000 devices. There each device caps its root in its window
// only, and a brake with nothing else to watch ends after it, as before
// (owner 2026-12-19).

import (
	"math"
	"time"
)

// The share fraction of byteCount, rounded up; zero outside (0, 1].
func memoryBrakeShareByteCount(byteCount ByteCount, fraction float64) ByteCount {
	if fraction <= 0 || 1 < fraction || byteCount <= 0 {
		return 0
	}
	return ByteCount(math.Ceil(float64(byteCount) * fraction))
}

// The root's admissible total the headroom leaves for one sample, the root's
// total when there is no line to size it from. Records the sample's
// untracked memory for the report. Runs on the brake's goroutine.
func (self *memoryBrake) headroomRootByteCount(sample memoryBrakeSample) ByteCount {
	rootByteCount, untracked := self.headroomRootAtByteCount(sample.goTotalByteCount, sample.softLimitByteCount)
	if 0 <= untracked {
		self.untrackedByteCount.Store(untracked)
	}
	return rootByteCount
}

// The root's admissible total at a Go total under a Go soft limit, with what
// the ledgers hold now, and the untracked memory it leaves room for: the root's
// total and -1 when there is no line to size it from. Runs on the brake's
// goroutine.
func (self *memoryBrake) headroomRootAtByteCount(goTotal ByteCount, softLimit ByteCount) (rootByteCount ByteCount, untracked ByteCount) {
	settings := self.settings
	nominal := self.rootByteCount
	margin := settings.HeadroomMarginFraction
	if nominal <= 0 || softLimit <= 0 || goTotal < 0 || margin < 0 || 1 <= margin {
		return nominal, -1
	}
	rootCharged := self.root.UsedByteCount()
	charged := rootCharged
	if self.chargedByteCount != nil {
		charged = max(rootCharged, self.chargedByteCount())
	}
	untracked = max(0, goTotal-charged)
	room := softLimit - ByteCount(math.Ceil(float64(softLimit)*margin)) - untracked - (charged - rootCharged)
	if step := memoryBrakeShareByteCount(nominal, settings.HeadroomRootStepFraction); 0 < step && 0 < room {
		room = room / step * step
	}
	floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)
	return min(nominal, max(floor, room)), untracked
}

// Whether the headroom's cap is at its floor: less than a step above it. The
// cap is in whole steps, and the lowest one it can take ends some bytes above
// the floor, 11 at 32/32, which give the transfers no more than the floor does.
// Runs on the brake's goroutine.
func (self *memoryBrake) headroomCapAtFloor() bool {
	floor := memoryBrakeShareByteCount(self.rootByteCount, self.settings.HeadroomRootFloorFraction)
	step := max(1, memoryBrakeShareByteCount(self.rootByteCount, self.settings.HeadroomRootStepFraction))
	return 0 < self.headroomByteCount && self.headroomByteCount < floor+step
}

// Moves the headroom's cap for one sample, in the startup window and, where
// the process's soft limit is the device's own, after it: to the sample's
// headroom, a fall at once and a rise HeadroomInterval after the last change;
// off for a sample with no soft limit or no Go total, and after the window in
// a process whose limit is not the device's.
// Returns whether this sample ended a window that cut the root or engaged the
// brake, for its one log line. Runs on the brake's goroutine; apply sets the
// root's total from the cap.
func (self *memoryBrake) applyHeadroom(now time.Time, sample memoryBrakeSample, startup bool) (ended bool) {
	if startup {
		self.startup.Store(true)
	} else if self.startup.Swap(false) {
		ended = 0 < self.headroomMinByteCount.Load() || 0 < self.engageCount.Load()
	}
	nominal := self.rootByteCount
	next := ByteCount(0)
	if 0 < sample.softLimitByteCount && 0 <= sample.goTotalByteCount &&
		(startup || self.capsAfterStartup(sample.softLimitByteCount)) {
		self.reportSoftLimitByteCount.Store(sample.softLimitByteCount)
		next = self.headroomRootByteCount(sample)
		if nominal <= next {
			// the cap does not bind: none
			next = 0
		}
	}
	if next == self.headroomByteCount {
		return ended
	}
	effective := func(capByteCount ByteCount) ByteCount {
		if capByteCount <= 0 {
			return nominal
		}
		return capByteCount
	}
	if effective(self.headroomByteCount) < effective(next) &&
		!self.headroomChangeTime.IsZero() && now.Sub(self.headroomChangeTime) < self.settings.HeadroomInterval {
		// a rise waits its interval
		return ended
	}
	self.headroomByteCount = next
	self.headroomChangeTime = now
	self.reportHeadroomByteCount.Store(next)
	if 0 < next {
		if lowest := self.headroomMinByteCount.Load(); lowest <= 0 || next < lowest {
			self.headroomMinByteCount.Store(next)
		}
	}
	return ended
}
