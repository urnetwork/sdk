package sdk

// The unheld drop counts of packet stats: IPv4, IPv6, and neither. The one
// place TestDeviceLocalPacketStatsCountUnheldSourceDrops reads the fields, so
// that the proof that it fails without them can stand a bridge with zero
// counts in for this file and run it on a tree that has no such fields.
func tunnelNatDropStatsTestCounts(stats *PacketStats) [3]int64 {
	return [3]int64{
		stats.TunnelNatUnheldIpv4DropPacketCount,
		stats.TunnelNatUnheldIpv6DropPacketCount,
		stats.TunnelNatUnheldOtherDropPacketCount,
	}
}
