// Exercises synchronous socket-TUN delivery from the device's receive callbacks.
package sdk

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// Both owners receive their own packets while other observers retain the original burst.
func TestSocketTunReceivesDeviceBurstsAndSingletons(t *testing.T) {
	device := newPacketBatchTestDevice(nil)
	device.ctx, device.cancel = context.WithCancel(t.Context())
	device.log = connect.NewNoopLogger()
	defer device.cancel()
	defer func() {
		device.sockets.closeAndWait()
		device.tunnelOnlySockets.closeAndWait()
		if len(device.receivePacketsCallbacks.Get()) != 0 {
			t.Error("closing the socket TUNs retained a burst callback")
		}
	}()

	source := connect.SourceId(connect.NewId())
	var expectedPackets [][]byte
	var batchObservers []string
	var observedPackets int
	observe := func(name string) connect.ReceivePacketsFunction {
		return func(gotSource connect.TransferPath, mode protocol.ProvideMode, path *connect.IpPath, packets [][]byte) {
			batchObservers = append(batchObservers, name)
			if gotSource != source || mode != protocol.ProvideMode_Network || path != nil ||
				!slices.EqualFunc(packets, expectedPackets, bytes.Equal) {
				t.Errorf("%s observer received changed burst or metadata", name)
			}
		}
	}
	defer device.AddReceivePacketsCallback(observe("before"))()
	tun, err := device.socketTun()
	if err != nil {
		t.Fatal(err)
	}
	otherTun, err := device.tunnelOnlySocketTun()
	if err != nil {
		t.Fatal(err)
	}
	if len(device.receivePacketsCallbacks.Get()) != 3 || len(device.receiveCallbacks.Get()) != 0 {
		t.Fatal("both socket TUNs did not subscribe to the device's burst callback")
	}
	defer device.AddReceivePacketsCallback(observe("after"))()
	defer device.AddReceivePacketCallback(func(gotSource connect.TransferPath, mode protocol.ProvideMode, path *connect.IpPath, packet []byte) {
		if gotSource != source || mode != protocol.ProvideMode_Network || path != nil || len(batchObservers) != 2 ||
			len(expectedPackets) <= observedPackets || !bytes.Equal(packet, expectedPackets[observedPackets]) {
			t.Error("singular observer received changed packet or metadata")
		}
		observedPackets++
	})()

	var ipv4Address, ipv6Address netip.Addr
	for _, address := range tun.LocalAddresses() {
		if address.Is4() {
			ipv4Address = address
		} else if address.Is6() {
			ipv6Address = address
		}
	}
	if !ipv4Address.IsValid() || !ipv6Address.IsValid() {
		t.Fatal("the socket TUN did not acquire both address families")
	}
	var otherIpv4Address netip.Addr
	for _, address := range otherTun.LocalAddresses() {
		if address.Is4() {
			otherIpv4Address = address
			break
		}
	}
	if !otherIpv4Address.IsValid() || otherIpv4Address == ipv4Address {
		t.Fatal("the tunnel-only TUN did not acquire a distinct IPv4 address")
	}
	listen := func(tun *connect.Tun, address netip.Addr) net.PacketConn {
		socket, err := tun.ListenUDP(&net.UDPAddr{IP: net.IP(address.AsSlice())})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { socket.Close() })
		return socket
	}
	ipv4Socket, ipv6Socket := listen(tun, ipv4Address), listen(tun, ipv6Address)
	otherSocket := listen(otherTun, otherIpv4Address)
	ipv4Port := ipv4Socket.LocalAddr().(*net.UDPAddr).Port
	ipv6Port := ipv6Socket.LocalAddr().(*net.UDPAddr).Port
	otherPort := otherSocket.LocalAddr().(*net.UDPAddr).Port
	firstIp := tun.Stats().IP.PacketsReceived.Value()
	firstOtherIp := otherTun.Stats().IP.PacketsReceived.Value()

	deliver := func(packets [][]byte, single bool) {
		t.Helper()
		expectedPackets = packets
		batchObservers, observedPackets = nil, 0
		roots := make([][]byte, 0, len(packets))
		for _, packet := range packets {
			roots = append(roots, connect.MessagePoolCopy(packet))
		}
		input := slices.Clone(roots)
		if single {
			device.receive(source, protocol.ProvideMode_Network, nil, input[0])
		} else {
			device.receivePackets(source, protocol.ProvideMode_Network, nil, input)
		}
		if !slices.Equal(batchObservers, []string{"before", "after"}) || observedPackets != len(packets) ||
			!slices.EqualFunc(input, packets, bytes.Equal) {
			t.Error("the socket callback changed observer order or the original packet slice")
		}
		for index, packet := range roots {
			unchanged := bytes.Equal(packet, packets[index])
			if !connect.MessagePoolReturn(packet) || !unchanged {
				t.Error("the callback retained or modified a borrowed packet")
			}
		}
	}
	foreign := socketTunTestDatagram(t, netip.MustParseAddr("203.0.113.100"), ipv4Port, "foreign")
	deliver([][]byte{foreign}, false)
	deliver([][]byte{
		socketTunTestDatagram(t, ipv4Address, ipv4Port, "first v4"),
		socketTunTestDatagram(t, ipv4Address, ipv4Port, "second v4"),
		socketTunTestDatagram(t, otherIpv4Address, otherPort, "first other"),
		foreign,
		socketTunTestDatagram(t, ipv6Address, ipv6Port, "first v6"),
		{0x45},
		socketTunTestDatagram(t, otherIpv4Address, otherPort, "second other"),
	}, false)
	// This gapped set exceeds the fixed scratch and retains the old run boundaries.
	large := make([][]byte, 0, socketTunReceiveScratchPacketCount+2)
	ipv4Payloads := []string{"first v4", "second v4"}
	for index := range socketTunReceiveScratchPacketCount + 1 {
		if index == socketTunReceiveScratchPacketCount {
			large = append(large, socketTunTestDatagram(t, otherIpv4Address, otherPort, "third other"))
		}
		payload := fmt.Sprintf("large v4 %d", index)
		ipv4Payloads = append(ipv4Payloads, payload)
		large = append(large, socketTunTestDatagram(t, ipv4Address, ipv4Port, payload))
	}
	deliver(large, false)
	deliver([][]byte{socketTunTestDatagram(t, ipv6Address, ipv6Port, "second v6")}, true)
	if got := tun.Stats().IP.PacketsReceived.Value() - firstIp; got != uint64(len(ipv4Payloads)+2) {
		t.Errorf("the normal TUN received %d IP packets", got)
	}
	if got := otherTun.Stats().IP.PacketsReceived.Value() - firstOtherIp; got != 3 {
		t.Errorf("the tunnel-only TUN received %d IP packets", got)
	}

	check := func(socket net.PacketConn, payloads ...string) {
		if err := socket.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var payloadBytes [64]byte
		for _, payload := range payloads {
			n, _, err := socket.ReadFrom(payloadBytes[:])
			if err != nil || string(payloadBytes[:n]) != payload {
				t.Fatalf("socket received %q, want %q: %v", payloadBytes[:n], payload, err)
			}
		}
	}
	check(ipv4Socket, ipv4Payloads...)
	check(ipv6Socket, "first v6", "second v6")
	check(otherSocket, "first other", "second other", "third other")
}

// Serializes a UDP datagram to the fixture's socket address and port.
func socketTunTestDatagram(t *testing.T, address netip.Addr, port int, payload string) []byte {
	t.Helper()
	var ip interface {
		gopacket.NetworkLayer
		gopacket.SerializableLayer
	}
	if address.Is4() {
		ip = &layers.IPv4{
			Version: 4, TTL: 64, Protocol: layers.IPProtocolUDP,
			SrcIP: net.IPv4(192, 0, 2, 90), DstIP: net.IP(address.AsSlice()),
		}
	} else {
		ip = &layers.IPv6{
			Version: 6, HopLimit: 64, NextHeader: layers.IPProtocolUDP,
			SrcIP: net.ParseIP("2001:db8::90"), DstIP: net.IP(address.AsSlice()),
		}
	}
	udp := &layers.UDP{SrcPort: 40000, DstPort: layers.UDPPort(port)}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	buffer := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buffer, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, ip, udp, gopacket.Payload(payload)); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
