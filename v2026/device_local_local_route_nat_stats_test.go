package sdk

// The device reads its local route's nat (localRouteNatStats): nothing while
// it has no multi client, then the connected multi client's local nat, which
// charges the device's nat ledger on the iOS policy: its flows and peak, a new
// flow that ledger refuses, and the ledger's use and limit.

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A device on the iOS policy at 28 MiB, its local route every destination over
// in-memory upstreams. Disconnected it reads no local route's nat. Connected,
// it reads the multi client's nat: admitted, its udp flow, and the device's
// nat ledger. With the nat ledger shrunk to less than a flow's claim, a new
// local flow is refused and counted as the nat ledger's refusal, not the
// transfer root's, while the open flow carries on. It runs in a fresh
// process: the device's gates read the process's memory, which in a process
// that ran other tests holds theirs, and with 24 MiB of it the device refused
// the anchor's first packet.
func TestDeviceLocalRouteNatStatsReadTheConnectedMultiClientsLocalNat(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	memoryBoundIosNatSetProcessTarget(t)
	anchorIp := net.IPv4(198, 51, 100, 1).To4()
	destinationIp := net.IPv4(203, 0, 113, 12).To4()
	upstreams := newMemoryBoundIosNatReportingUpstreams(anchorIp.String(), 64)

	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(28*memoryBoundIosNatMib, "android", true)
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &testingDnsOwnerGenerator{}
	}
	settings.LocalDialContextSettings = &connect.DialContextSettings{DialContext: upstreams.dial}
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "local-route-nat-stats", "test", "0",
		fixture.instanceId, settings, connect.NewId(), true,
	)
	if err != nil {
		t.Fatalf("build the device: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("join the device: %v", err)
		}
	})
	memory := device.transferMemory
	if memory == nil || memory.nat.TotalByteCount() <= 0 {
		t.Fatal("the iOS policy built no nat ledger")
	}

	if stats, connected := device.localRouteNatStats(); connected || stats != (connect.MultiClientLocalNatStats{}) {
		t.Fatalf("a disconnected device reads connected %t, %+v", connected, stats)
	}

	device.SetUpgradeMuxSettings(nil)
	hosts := NewStringList()
	hosts.Add("0.0.0.0/0")
	overrides := NewBlockActionOverrideList()
	overrides.Add(NewRouteLocallyOverride(NewId(), hosts))
	device.SetBlockActionOverrides(overrides)
	device.SetConnectLocation(testingStoredLocation("local-route-nat-stats"))

	stats, connected := device.localRouteNatStats()
	if !connected || !stats.Admitted || stats.FlowCount != 0 || stats.LedgerTotalByteCount != memory.nat.TotalByteCount() {
		t.Fatalf("a connected device reads connected %t, %+v; want admitted, no flows, the nat ledger's total %d",
			connected, stats, memory.nat.TotalByteCount())
	}

	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
	if tunIp == nil {
		t.Fatalf("the device's tun address %q is not IPv4", device.TunnelLocalAddress())
	}
	send := func(packet []byte) {
		t.Helper()
		if !device.SendPacket(packet, int32(len(packet))) {
			t.Fatal("the device did not take a packet")
		}
	}
	// a marker on the anchor flow: once it is read, the nat has handled every
	// packet before it, in order on its one send shard
	barrier := func(marker string) {
		t.Helper()
		send(craftIpv4Packet(connect.IpProtocolUdp, tunIp, 29999, anchorIp, 443, false, []byte(marker)))
		select {
		case got := <-upstreams.anchorPayloads:
			if got != marker {
				t.Fatalf("the anchor read %q, want %q", got, marker)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("the anchor did not read %q", marker)
		}
	}
	barrier("marker-1")
	stats, _ = device.localRouteNatStats()
	if stats.UdpFlowCount != 1 || stats.FlowCount != 1 || stats.PeakFlowCount != 1 {
		t.Fatalf("with the anchor open the nat reads udp flows %d, flows %d, peak %d; want 1, 1, 1",
			stats.UdpFlowCount, stats.FlowCount, stats.PeakFlowCount)
	}
	if stats.LedgerUsedByteCount <= 0 || stats.LedgerTotalByteCount < stats.LedgerUsedByteCount {
		t.Fatalf("the nat ledger reads %d of %d", stats.LedgerUsedByteCount, stats.LedgerTotalByteCount)
	}

	// room for the packets' claims and a udp flow's own state, not for its
	// own reader and send loop (about 35 KB), which a flow to an in-memory
	// upstream, that no shared reader can take, falls back to
	total := memory.nat.TotalByteCount()
	memory.nat.SetTotalByteCount(memory.nat.UsedByteCount() + 12*1024)
	send(craftIpv4Packet(connect.IpProtocolUdp, tunIp, 30001, destinationIp, 10001, false, []byte("ping")))
	barrier("marker-2")
	memory.nat.SetTotalByteCount(total)

	stats, _ = device.localRouteNatStats()
	if stats.UdpFlowLedgerRefusalCount != 1 || stats.ParentLedgerRefusalCount != 0 || stats.PacketLedgerRefusalCount != 0 {
		t.Fatalf("flow refusals %d, parent refusals %d, packet refusals %d; want 1, 0, 0",
			stats.UdpFlowLedgerRefusalCount, stats.ParentLedgerRefusalCount, stats.PacketLedgerRefusalCount)
	}
	if stats.UdpFlowCount != 1 || stats.PeakFlowCount != 1 || stats.UnadmittedDropPacketCount != 0 {
		t.Fatalf("after the refusal the nat reads udp flows %d, peak %d, unadmitted drops %d; want 1, 1, 0",
			stats.UdpFlowCount, stats.PeakFlowCount, stats.UnadmittedDropPacketCount)
	}
}
