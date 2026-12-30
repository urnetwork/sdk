package sdk

// An upload to an excluded site is offered no more than its nat's queue holds
// (connect TcpBufferSettings.WindowFitsQueue): by the fallback nat of a
// disconnected device and by the local nat of a connected one. The exit nat of
// a device that provides keeps its window, since its clients are far away.

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

func localRouteWindowTcpPacket(t *testing.T, tcp *layers.TCP, sourceIp net.IP, destinationIp net.IP, payload []byte) []byte {
	t.Helper()
	ip := &layers.IPv4{Version: 4, TTL: 64, Protocol: layers.IPProtocolTCP, SrcIP: sourceIp, DstIP: destinationIp}
	tcp.SetNetworkLayerForChecksum(ip)
	buffer := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buffer, gopacket.SerializeOptions{ComputeChecksums: true, FixLengths: true}, ip, tcp, gopacket.Payload(payload)); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// The site takes nothing at first, and the app sends all it is offered. Nothing
// of it is dropped, and the site gets it whole without a repeat. It runs in a
// fresh process: the device's gates read the process's memory.
func TestDeviceLocalUploadToAnExcludedSiteIsOfferedWhatItsQueueHolds(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	memoryBoundIosNatSetProcessTarget(t)
	anchorIp := net.IPv4(198, 51, 100, 1).To4()
	siteIp := net.IPv4(203, 0, 113, 12).To4()
	upstreams := newMemoryBoundIosNatReportingUpstreams(anchorIp.String(), 64)
	sites := make(chan net.Conn, 2)

	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(28*memoryBoundIosNatMib, "android", true)
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &testingDnsOwnerGenerator{}
	}
	settings.LocalDialContextSettings = &connect.DialContextSettings{DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
		if network[:3] != "tcp" {
			return upstreams.dial(ctx, network, address)
		}
		local, site := net.Pipe()
		sites <- site
		return local, nil
	}}
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "local-route-window", "test", "0",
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
	device.SetUpgradeMuxSettings(nil)
	hosts := NewStringList()
	hosts.Add("0.0.0.0/0")
	overrides := NewBlockActionOverrideList()
	overrides.Add(NewRouteLocallyOverride(NewId(), hosts))
	device.SetBlockActionOverrides(overrides)
	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()

	type synAck struct {
		port, window int
		ack          uint32
	}
	synAcks := make(chan synAck, 4)
	sub := device.AddReceivePacketCallback(func(_ connect.TransferPath, _ protocol.ProvideMode, _ *connect.IpPath, packet []byte) {
		if len(packet) < 40 || packet[0] != 0x45 || packet[9] != 6 || packet[33]&0x02 == 0 {
			return
		}
		select {
		case synAcks <- synAck{port: int(binary.BigEndian.Uint16(packet[22:])), window: int(binary.BigEndian.Uint16(packet[34:])), ack: binary.BigEndian.Uint32(packet[24:]) + 1}:
		default:
		}
	})
	defer sub()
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
	upload := func(route string, port int, natStats func() connect.LocalUserNatFlowStats) {
		t.Helper()
		send(localRouteWindowTcpPacket(t, &layers.TCP{SrcPort: layers.TCPPort(port), DstPort: 443, SYN: true, Seq: 100, Window: 65535}, tunIp, siteIp, nil))
		var offer synAck
		var site net.Conn
		for offer.port != port || site == nil {
			select {
			case offer = <-synAcks:
			case site = <-sites:
				defer site.Close()
			case <-time.After(30 * time.Second):
				t.Fatalf("%s: the flow did not open", route)
			}
		}
		sent := []byte{}
		for i := 0; len(sent)+1200 <= offer.window; i++ {
			payload := bytes.Repeat([]byte{byte(i)}, 1200)
			send(localRouteWindowTcpPacket(t, &layers.TCP{SrcPort: layers.TCPPort(port), DstPort: 443, ACK: true, Seq: 101 + uint32(len(sent)), Ack: offer.ack, Window: 65535}, tunIp, siteIp, payload))
			sent = append(sent, payload...)
		}
		barrier(route)
		if stats := natStats(); stats.FlowQueueFullDropCount != 0 || stats.PacketLedgerRefusalCount != 0 || len(sent) == 0 {
			t.Errorf("%s: the app sent the %d bytes it was offered, and the nat dropped %d packets at the flow's queue and %d at its ledger, want 0 and 0",
				route, len(sent), stats.FlowQueueFullDropCount, stats.PacketLedgerRefusalCount)
			return
		}
		site.SetReadDeadline(time.Now().Add(30 * time.Second))
		received := make([]byte, len(sent))
		if n, err := io.ReadFull(site, received); err != nil || !bytes.Equal(received, sent) {
			t.Errorf("%s: the site read %d of the %d bytes sent, in order %t: %v", route, n, len(sent), bytes.HasPrefix(sent, received[:n]), err)
		}
	}
	upload("disconnected", 40001, func() connect.LocalUserNatFlowStats { return device.provider.LocalUserNat().FlowStats() })
	device.SetConnectLocation(testingStoredLocation("local-route-window"))
	upload("connected", 40002, func() connect.LocalUserNatFlowStats {
		stats, connected := device.localRouteNatStats()
		if !connected {
			t.Fatal("the connected device has no multi client")
		}
		return stats.LocalUserNatFlowStats
	})

	_, _, _, providerShareByteCount := deviceMemoryShares(settings)
	if exit := providerLocalUserNatSettingsForProfile(providerShareByteCount, settings.MemoryTargetByteCount, true, connect.NewNoopLogger()); exit.TcpBufferSettings.WindowFitsQueue {
		t.Error("the exit nat offers its far clients a window held to its queue")
	}
}
