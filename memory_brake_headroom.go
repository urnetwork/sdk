package sdk

// The startup window's root cap: the transfer root sized to the measured
// headroom (owner 2026-12-17).
//
// The device's ledgers are sized from its memory target as if the target
// were all the process had to hold, but the process's Go total also carries
// memory no ledger charges: the network space, the api and its DoH
// resolvers, goroutine stacks, the message pools, the flow table. On the
// owner's phone that untracked memory was about 26 MiB of a 32-MiB Go soft
// limit when the tunnel started, and when the window connected and the held
// flows came in, the root (7.67 MiB at 32/32) filled on top of it, past the
// soft limit and on to the kill.
//
// For the startup window (memory_brake.go) the brake caps the root's
// admissible total at what the process has room for, on each sample:
//
//	untracked = Go total - the device's ledgers' charged bytes
//	cap = soft limit - margin - untracked - the other ledgers' charged bytes
//	    = the root's charged bytes + (soft limit - margin - Go total)
//
// rounded down to a step and kept between a floor, half the root's total (the
// steady brake's cut, below which the window starves), and the root's total.
// The ledgers are the device's own: the transfer root, the dial ledger, the dns
// share and the carriers' budget. The other ledgers' charges come off the cap
// because they hold real memory beside the root's, and may grow on their own;
// the root is the ledger that grows with the held flows. So the root may hold
// what it holds now and grow by the room left under the line. A cap below what
// the root holds evicts nothing: TransferMemoryBudget's live limit only refuses
// new data, owners keep what they hold and drain inside the lower total, the
// receivers' advertised windows follow the root's live share down so the peers
// send less instead of being refused, and the exact head of a held sequence and
// the run just above it (connect
// ReceiveBufferSettings.ReceiveHeadRunMaxByteCount) still reserve up to the
// root's nominal total, so a cut never pins a hold. The steady brake's cut is
// the same mechanism; the root's total is the lower of the two.
//
// A cap that falls applies at once; one that rises waits
// memoryBrakeSettings.HeadroomInterval after the last change. When the window
// ends the cap lifts and the root returns to its total (or the steady brake's
// share of it).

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
	settings := self.settings
	nominal := self.rootByteCount
	softLimit := sample.softLimitByteCount
	margin := settings.HeadroomMarginFraction
	if nominal <= 0 || softLimit <= 0 || sample.goTotalByteCount < 0 || margin < 0 || 1 <= margin {
		return nominal
	}
	rootCharged := self.root.UsedByteCount()
	charged := rootCharged
	if self.chargedByteCount != nil {
		charged = max(rootCharged, self.chargedByteCount())
	}
	untracked := max(0, sample.goTotalByteCount-charged)
	self.untrackedByteCount.Store(untracked)
	room := softLimit - ByteCount(math.Ceil(float64(softLimit)*margin)) - untracked - (charged - rootCharged)
	if step := memoryBrakeShareByteCount(nominal, settings.HeadroomRootStepFraction); 0 < step && 0 < room {
		room = room / step * step
	}
	floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)
	return min(nominal, max(floor, room))
}

// Moves the headroom's cap for one sample: in the startup window to the
// sample's headroom, a fall at once and a rise HeadroomInterval after the
// last change; outside it, off. Returns whether this sample ended a window
// that cut the root or engaged the brake, for its one log line. Runs on the
// brake's goroutine; apply sets the root's total from the cap.
func (self *memoryBrake) applyHeadroom(now time.Time, sample memoryBrakeSample, startup bool) (ended bool) {
	if !startup {
		wasStartup := self.startup.Swap(false)
		self.headroomByteCount = 0
		self.reportHeadroomByteCount.Store(0)
		return wasStartup && (0 < self.headroomMinByteCount.Load() || 0 < self.engageCount.Load())
	}
	self.startup.Store(true)
	self.reportSoftLimitByteCount.Store(sample.softLimitByteCount)
	nominal := self.rootByteCount
	next := self.headroomRootByteCount(sample)
	if nominal <= next {
		// the cap does not bind: none
		next = 0
	}
	if next == self.headroomByteCount {
		return false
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
		return false
	}
	self.headroomByteCount = next
	self.headroomChangeTime = now
	self.reportHeadroomByteCount.Store(next)
	if 0 < next {
		if lowest := self.headroomMinByteCount.Load(); lowest <= 0 || next < lowest {
			self.headroomMinByteCount.Store(next)
		}
	}
	return false
}
