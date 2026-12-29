//go:build android

// Android-only gomobile surface for the iOS surrogate's local route check (the
// debug app's storm samples and command statuses): the local route's nat
// flows, refusals and ledger. Like MemoryBrakeState it is not in the c abi or
// the iOS libraries.
package sdk

// The local route's nat of the device's connected multi client, one sample
// (DeviceLocal.LocalRouteNatStats, from localRouteNatStats). Flow counts are
// held now; peaks are the most held at once; refusals, evictions and drops are
// cumulative. All of them start over at each connect. The ledger is the
// device's nat ledger, shared with the fallback and exit nats.
type LocalRouteNatStats struct {
	// the device has a connected multi client; every other field is zero when
	// it does not
	Connected bool
	// the ledger has admitted the nat; false while it refuses it
	Admitted bool

	UdpFlowCount      int64
	TcpFlowCount      int64
	IcmpFlowCount     int64
	FlowCount         int64
	UdpPeakFlowCount  int64
	TcpPeakFlowCount  int64
	IcmpPeakFlowCount int64
	PeakFlowCount     int64

	// new flows the ledger refused
	UdpFlowLedgerRefusalCount  int64
	TcpFlowLedgerRefusalCount  int64
	IcmpFlowLedgerRefusalCount int64
	// egress packets the ledger refused
	PacketLedgerRefusalCount int64
	// of those refusals, the ones a parent (the transfer root) made while the
	// nat ledger had room
	ParentLedgerRefusalCount int64
	// egress packets dropped because their open flow's send queue was full,
	// its upstream not reading: the nat never waits on one flow, and a TCP
	// source resends what was dropped
	FlowQueueFullDropCount int64
	// open flows a flow cap closed to make room
	UdpFlowLimitEvictionCount  int64
	TcpFlowLimitEvictionCount  int64
	IcmpFlowLimitEvictionCount int64
	// packets the local route dropped while the nat was not admitted
	UnadmittedDropPacketCount int64

	LedgerUsedByteCount  int64
	LedgerTotalByteCount int64
}

// LocalRouteNatStats samples the local route's nat: its flows, peaks,
// refusals and ledger. Cheap enough for a 250 ms sampler: a brief stateLock and
// connect's atomics.
func (self *DeviceLocal) LocalRouteNatStats() *LocalRouteNatStats {
	natStats, connected := self.localRouteNatStats()
	if !connected {
		return &LocalRouteNatStats{}
	}
	return &LocalRouteNatStats{
		Connected:                  true,
		Admitted:                   natStats.Admitted,
		UdpFlowCount:               natStats.UdpFlowCount,
		TcpFlowCount:               natStats.TcpFlowCount,
		IcmpFlowCount:              natStats.IcmpFlowCount,
		FlowCount:                  natStats.FlowCount,
		UdpPeakFlowCount:           natStats.UdpPeakFlowCount,
		TcpPeakFlowCount:           natStats.TcpPeakFlowCount,
		IcmpPeakFlowCount:          natStats.IcmpPeakFlowCount,
		PeakFlowCount:              natStats.PeakFlowCount,
		UdpFlowLedgerRefusalCount:  int64(natStats.UdpFlowLedgerRefusalCount),
		TcpFlowLedgerRefusalCount:  int64(natStats.TcpFlowLedgerRefusalCount),
		IcmpFlowLedgerRefusalCount: int64(natStats.IcmpFlowLedgerRefusalCount),
		PacketLedgerRefusalCount:   int64(natStats.PacketLedgerRefusalCount),
		ParentLedgerRefusalCount:   int64(natStats.ParentLedgerRefusalCount),
		FlowQueueFullDropCount:     int64(natStats.FlowQueueFullDropCount),
		UdpFlowLimitEvictionCount:  int64(natStats.UdpFlowLimitEvictionCount),
		TcpFlowLimitEvictionCount:  int64(natStats.TcpFlowLimitEvictionCount),
		IcmpFlowLimitEvictionCount: int64(natStats.IcmpFlowLimitEvictionCount),
		UnadmittedDropPacketCount:  int64(natStats.UnadmittedDropPacketCount),
		LedgerUsedByteCount:        natStats.LedgerUsedByteCount,
		LedgerTotalByteCount:       natStats.LedgerTotalByteCount,
	}
}
