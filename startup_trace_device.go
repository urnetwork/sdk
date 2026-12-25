//go:build !sidecar_page

package sdk

// The device's part of a startup trace sample (startup_trace.go).

import (
	"github.com/urnetwork/connect"
)

// Reads the device's ledgers and counters into sample. Never takes the
// device's stateLock, which a destination change holds while it builds its
// window, the start a trace watches: the send route is read lock-free, and the
// ledgers, the carrier budget and the h1 stats are the device's for its life.
// Each read takes at most its own owner's lock, one at a time.
func (self *DeviceLocal) startupTraceDeviceSample(sample *startupTraceDeviceSample) {
	sample.known = true
	sample.brake = self.memoryBrake.stateName()
	sample.appRpcCount = self.appRpcConnectionCount.Load()
	sample.appRpcAcceptedCount = self.appRpcAcceptedCount.Load()

	sample.dnsByteCount = int64(self.dnsMemoryTarget.Used())
	if self.platformTransportBudget != nil {
		stats := self.platformTransportBudget.Stats()
		sample.carrierByteCount = int64(stats.UsedByteCount)
		sample.carrierCount = int64(stats.UsedTransportCount)
		sample.h1PendingCount = int64(stats.PendingH1Count)
	}
	h1 := self.h1ConnectionStats.Snapshot()
	sample.h1LiveCount = h1.WebSocketConnectionCount + h1.H1PlusConnectionCount
	if backstop := self.transferMemory.memoryBackstop(); backstop != nil {
		stats := backstop.Stats()
		sample.backstopRefusedCount = stats.RefusedCount
		sample.backstopWaitedCount = stats.WaitedCount
	}
	// the applied blocker update, set at construction and read atomically
	blockerByteCount := int64(self.blockerUpdater.HeldByteCount())
	rpcQueueByteCount, _, _ := self.rpcQueueMemory.stats()
	// what is neither of the named ledgers below
	otherByteCount := blockerByteCount + rpcQueueByteCount + self.trafficWindowByteCount.Load() +
		self.memorySampler.byteCount() + int64(connect.GetPoolRetainedStats().TotalByteCount()+connect.UnownedApiMemoryByteCount()) +
		self.extenderDirectoryByteCount()
	if self.transferMemory != nil {
		// each ledger's admitted and counted memory, as MemoryUsed sums a
		// device with a transfer root
		sample.rootByteCount = int64(self.transferMemory.root.HeldByteCount())
		if dial := self.transferMemory.dialBudget(); dial != nil {
			sample.dialByteCount = int64(dial.HeldByteCount())
		}
		if flows := self.transferMemory.flowBudget(); flows != nil {
			sample.flowsByteCount = int64(flows.HeldByteCount())
		}
		sample.ledgerByteCount = sample.dnsByteCount + otherByteCount + sample.rootByteCount + sample.dialByteCount + sample.flowsByteCount + sample.carrierByteCount
	} else {
		sample.ledgerByteCount = sample.dnsByteCount + otherByteCount + sample.carrierByteCount
	}

	route := self.sendRoute.Load()
	if route == nil {
		return
	}
	if multi, ok := route.remoteUserNatClient.(*connect.RemoteUserNatMultiClient); ok {
		snapshot := multi.MemorySnapshot()
		sample.exitCount = int64(snapshot.QualityClientCount + snapshot.SpeedClientCount + snapshot.LimitedClientCount)
		sample.flowCount = int64(snapshot.FlowCount)
		sample.flowOpenedCount = int64(multi.ReliabilityMetrics().FlowsOpened)
	}
	if route.upgradeMux != nil {
		dns := route.upgradeMux.MemoryOwnerCensus()
		sample.dnsQuestionCount = dns.MuxInflight
		sample.dnsDohCount = dns.CacheInflight
	}
}
