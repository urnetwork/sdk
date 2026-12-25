package sdk

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// Independent devices assign the same tun address in each family. Providers
// never read it, since packets leave from the tunnel nat's entries (connect
// tunnel_nat.go), but apps carry it in their payloads, where no nat reaches,
// and there an address drawn per device would mark the device.
func TestDeviceLocalTunnelAddressesAreSharedByEveryDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// four independent devices through the real constructor: a host octet
	// drawn per device from 253 values repeats across all four only once in
	// 253^3, and an 80-bit draw never does
	devices := []*DeviceLocal{}
	for range 4 {
		device, _ := testing_newBlockDevice(ctx, t, false)
		defer device.Close()
		devices = append(devices, device)
	}
	// each family reports on its own, so a per-device draw in either shows
	first := devices[0]
	for _, device := range devices[1:] {
		if device.TunnelLocalAddressIpv6() != first.TunnelLocalAddressIpv6() {
			t.Errorf("ipv6 tun addresses differ across devices: %s and %s", first.TunnelLocalAddressIpv6(), device.TunnelLocalAddressIpv6())
		}
		if device.TunnelLocalAddress() != first.TunnelLocalAddress() {
			t.Errorf("ipv4 tun addresses differ across devices: %s and %s", first.TunnelLocalAddress(), device.TunnelLocalAddress())
		}
	}

	// still a unique-local host address in the tunnel's /48
	addressIpv6, err := netip.ParseAddr(first.TunnelLocalAddressIpv6())
	if err != nil {
		t.Fatal(err)
	}
	if !addressIpv6.Is6() || addressIpv6.Is4In6() || !addressIpv6.IsPrivate() || !tunnelLocalIpv6Prefix.Contains(addressIpv6) {
		t.Fatalf("ipv6 tun address %s is not a unique-local address in %s", addressIpv6, tunnelLocalIpv6Prefix)
	}
	interfaceId := addressIpv6.As16()
	zeroInterfaceId := true
	for _, b := range interfaceId[8:16] {
		if b != 0 {
			zeroInterfaceId = false
			break
		}
	}
	if zeroInterfaceId {
		t.Fatalf("ipv6 tun address %s is the subnet-router anycast address", addressIpv6)
	}
	if GetTunnelLocalPrefixLengthIpv6() != 64 {
		t.Fatalf("ipv6 tun prefix length = %d, want 64", GetTunnelLocalPrefixLengthIpv6())
	}

	// still an rfc1918 10/8 lease that is not a network, router or broadcast
	// address
	addressIpv4, err := netip.ParseAddr(first.TunnelLocalAddress())
	if err != nil {
		t.Fatal(err)
	}
	if !addressIpv4.Is4() || !netip.MustParsePrefix("10.0.0.0/8").Contains(addressIpv4) {
		t.Fatalf("ipv4 tun address %s is outside 10.0.0.0/8", addressIpv4)
	}
	if host := addressIpv4.As4()[3]; host == 0 || host == 1 || host == 255 {
		t.Fatalf("ipv4 tun address %s is not a host lease", addressIpv4)
	}
}

// A packet a provider received: its source, and its udp payload.
type tunnelAddressTestReceipt struct {
	label         string
	sourceAddress netip.Addr
}

// The multi client's qualification probes claim fixed sources, the same on
// every device (connect ip_remote_multi_client_probe.go): no tun sends them.
var tunnelAddressTestProbeSources = map[netip.Addr]bool{
	netip.MustParseAddr("198.18.0.1"): true,
	netip.MustParseAddr("2001:2::1"):  true,
}

// Public destinations the security policy passes: an ipv4 documentation
// host, and for ipv6, whose documentation block it refuses, a host in the
// unrouted orchid v2 block (ip_security_public.go).
var (
	tunnelAddressTestRemoteIpv4 = netip.MustParseAddr("203.0.113.7")
	tunnelAddressTestRemoteIpv6 = netip.MustParseAddr("2001:20::7")
)

// The lans the devices of a test sit on.
var tunnelAddressTestLans = []netip.Prefix{
	netip.MustParsePrefix("192.168.1.0/24"),
	netip.MustParsePrefix("10.0.0.0/24"),
	netip.MustParsePrefix("172.16.5.0/24"),
}

// A provider that reports the source address of every packet it is handed,
// as the provider of each slot of a window reads it, and echoes each udp
// datagram whose payload starts with "echo " to the address and port it came
// from.
func startTunnelAddressTestProvider(t *testing.T, ctx context.Context) (*connect.Client, <-chan tunnelAddressTestReceipt) {
	clientSettings := connect.DefaultClientSettings()
	clientSettings.SendBufferSettings.SequenceBufferSize = 0
	clientSettings.SendBufferSettings.AckBufferSize = 0
	clientSettings.ReceiveBufferSettings.SequenceBufferSize = 0
	clientSettings.ForwardBufferSettings.SequenceBufferSize = 0
	providerClient := connect.NewClient(ctx, connect.NewId(), connect.NewNoContractClientOob(), clientSettings)
	t.Cleanup(providerClient.Cancel)

	receipts := make(chan tunnelAddressTestReceipt, 4096)
	providerClient.AddReceiveCallback(func(source connect.TransferPath, frames []*protocol.Frame, peer connect.Peer) {
		for _, frame := range frames {
			message, err := connect.FromFrame(frame)
			if err != nil {
				continue
			}
			toProvider, ok := message.(*protocol.IpPacketToProvider)
			if !ok {
				continue
			}
			ipPath, payload, err := connect.ParseIpPathWithPayload(toProvider.IpPacket.PacketBytes)
			if err != nil {
				continue
			}
			sourceAddress, ok := netip.AddrFromSlice(ipPath.SourceIp)
			if !ok {
				continue
			}
			destinationAddress, _ := netip.AddrFromSlice(ipPath.DestinationIp)
			label := ""
			if ipPath.Protocol == connect.IpProtocolUdp {
				label = string(payload)
			}
			select {
			case receipts <- tunnelAddressTestReceipt{label: label, sourceAddress: sourceAddress.Unmap()}:
			default:
			}
			if !strings.HasPrefix(label, "echo ") {
				continue
			}
			echo := tunnelAddressTestUdp(
				netip.AddrPortFrom(destinationAddress.Unmap(), uint16(ipPath.DestinationPort)),
				netip.AddrPortFrom(sourceAddress.Unmap(), uint16(ipPath.SourcePort)),
				payload,
			)
			if echo == nil {
				continue
			}
			echoFrame, err := connect.ToFrame(&protocol.IpPacketFromProvider{
				IpPacket: &protocol.IpPacket{PacketBytes: echo},
			}, connect.DefaultProtocolVersion)
			if err != nil {
				continue
			}
			providerClient.SendWithTimeout(echoFrame, source.SourceId, func(err error) {}, -1)
		}
	})
	return providerClient, receipts
}

// The in-process generator of the delivery tests, with its one exit proven in
// both families so the window carries both.
type tunnelAddressTestGenerator struct {
	*muxSecurityGenerator
}

func (self *tunnelAddressTestGenerator) NextDestinations(count int, excludeDestinations []connect.MultiHopId, rankMode string) (map[connect.MultiHopId]connect.DestinationStats, error) {
	destinations, err := self.muxSecurityGenerator.NextDestinations(count, excludeDestinations, rankMode)
	for destination, stats := range destinations {
		stats.IpFamily = connect.IpFamilyDualstack
		destinations[destination] = stats
	}
	return destinations, err
}

// A device on lan whose window's one exit is the provider.
func newTunnelAddressTestDevice(t *testing.T, ctx context.Context, providerClient *connect.Client, lan netip.Prefix, clientId connect.Id) *DeviceLocal {
	t.Helper()
	device := newTunnelAddressTestIdleDevice(t, ctx, providerClient, lan, clientId)
	connectTunnelAddressTestDevice(device)
	return device
}

// Builds the device's window, whose one exit is the provider.
func connectTunnelAddressTestDevice(device *DeviceLocal) {
	// the in-process provider runs no end-to-end sessions, so the profile
	// turns the default post-quantum encryption off
	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto})
	device.SetConnectLocation(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
	device.SetRouteLocal(false)
}

// A device on lan that has built no window yet.
func newTunnelAddressTestIdleDevice(t *testing.T, ctx context.Context, providerClient *connect.Client, lan netip.Prefix, clientId connect.Id) *DeviceLocal {
	t.Helper()
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}
	generator := &tunnelAddressTestGenerator{
		muxSecurityGenerator: newMuxSecurityGenerator(providerClient),
	}
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.Verbose = false
	settings.AllowProvider = false
	settings.testingLocalIpv4Networks = func() []netip.Prefix {
		return []netip.Prefix{lan}
	}
	settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
		return generator
	}
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, clientId)
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	t.Cleanup(device.Close)
	return device
}

// A device chooses its tunnel address before it builds its provider, whose
// transports probe the address families as they start: the interface table
// read for the address then answers them (connect's
// TestTheTunnelAddressReadAnswersTheFirstProbe). Until 2026-12-18 the address
// came after the provider and raced its first probe, and most devices read the
// table twice.
func TestDeviceLocalChoosesItsTunnelAddressBeforeItsProvider(t *testing.T) {
	steps := []string{}
	device := scratchDeviceNewIosDevice(t, scratchDeviceNewSpace(t), scratchDeviceKeyMaterial(t), func(settings *DeviceLocalSettings) {
		settings.testingLocalIpv4Networks = func() []netip.Prefix {
			steps = append(steps, "address")
			return []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
		}
		settings.testingBeforeProviderConstruction = func() {
			steps = append(steps, "provider")
		}
	})
	if !slices.Equal(steps, []string{"address", "provider"}) {
		t.Fatalf("construction took %v, want the address and then the provider", steps)
	}
	if address := device.TunnelLocalAddress(); address != "10.0.1.150" {
		t.Fatalf("the tunnel address is %s", address)
	}
}

// A udp datagram, as a stack writes it; nil when it cannot be built.
func tunnelAddressTestUdp(source netip.AddrPort, destination netip.AddrPort, payload []byte) []byte {
	var ip interface {
		gopacket.NetworkLayer
		gopacket.SerializableLayer
	}
	if source.Addr().Is4() {
		ip = &layers.IPv4{
			Version:  4,
			TTL:      64,
			Flags:    layers.IPv4DontFragment,
			Protocol: layers.IPProtocolUDP,
			SrcIP:    net.IP(source.Addr().AsSlice()),
			DstIP:    net.IP(destination.Addr().AsSlice()),
		}
	} else {
		ip = &layers.IPv6{
			Version:    6,
			HopLimit:   64,
			NextHeader: layers.IPProtocolUDP,
			SrcIP:      net.IP(source.Addr().AsSlice()),
			DstIP:      net.IP(destination.Addr().AsSlice()),
		}
	}
	udp := &layers.UDP{SrcPort: layers.UDPPort(source.Port()), DstPort: layers.UDPPort(destination.Port())}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		return nil
	}
	buffer := gopacket.NewSerializeBuffer()
	options := gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}
	if err := gopacket.SerializeLayers(buffer, options, ip, udp, gopacket.Payload(payload)); err != nil {
		return nil
	}
	return append([]byte{}, buffer.Bytes()...)
}

// A datagram from a tun's address to the remote of its family.
func tunnelAddressTestDatagram(source netip.Addr, label string) []byte {
	remote := tunnelAddressTestRemoteIpv4
	if source.Is6() {
		remote = tunnelAddressTestRemoteIpv6
	}
	return tunnelAddressTestUdp(netip.AddrPortFrom(source, 40000), netip.AddrPortFrom(remote, 123), []byte(label))
}

// Whether a udp packet's checksums equal their full recomputation: gopacket
// rebuilds the packet from its decoded headers and must reproduce its bytes.
func tunnelAddressTestChecksumsValid(packet []byte) bool {
	firstLayer := layers.LayerTypeIPv4
	if 0 < len(packet) && packet[0]>>4 == 6 {
		firstLayer = layers.LayerTypeIPv6
	}
	decoded := gopacket.NewPacket(packet, firstLayer, gopacket.Default)
	var network gopacket.NetworkLayer
	var rebuilt []gopacket.SerializableLayer
	for _, layer := range decoded.Layers() {
		switch layer := layer.(type) {
		case *layers.IPv4:
			network = layer
			rebuilt = append(rebuilt, layer)
		case *layers.IPv6:
			network = layer
			rebuilt = append(rebuilt, layer)
		case *layers.UDP:
			if network == nil || layer.SetNetworkLayerForChecksum(network) != nil {
				return false
			}
			// the payload as bytes, whatever gopacket decodes it as
			rebuilt = append(rebuilt, layer, gopacket.Payload(layer.Payload))
		}
		if _, ok := layer.(*layers.UDP); ok {
			break
		}
	}
	if len(rebuilt) != 3 {
		return false
	}
	buffer := gopacket.NewSerializeBuffer()
	options := gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}
	if err := gopacket.SerializeLayers(buffer, options, rebuilt...); err != nil {
		return false
	}
	return bytes.Equal(buffer.Bytes(), packet)
}

// An echo a device delivered: where it was addressed, and whether its
// checksums equal their recomputation.
type tunnelAddressTestDelivery struct {
	destination netip.Addr
	valid       bool
}

// The echoes a device delivers, by label.
type tunnelAddressTestEchoes struct {
	stateLock sync.Mutex
	byLabel   map[string]tunnelAddressTestDelivery
}

func watchTunnelAddressTestEchoes(device *DeviceLocal) *tunnelAddressTestEchoes {
	echoes := &tunnelAddressTestEchoes{byLabel: map[string]tunnelAddressTestDelivery{}}
	device.AddReceivePacketCallback(func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		path, payload, err := connect.ParseIpPathWithPayload(packet)
		if err != nil || path.Protocol != connect.IpProtocolUdp || !bytes.HasPrefix(payload, []byte("echo ")) {
			return
		}
		destination, _ := netip.AddrFromSlice(path.DestinationIp)
		delivery := tunnelAddressTestDelivery{destination: destination.Unmap(), valid: tunnelAddressTestChecksumsValid(packet)}
		echoes.stateLock.Lock()
		defer echoes.stateLock.Unlock()
		echoes.byLabel[string(payload)] = delivery
	})
	return echoes
}

func (self *tunnelAddressTestEchoes) get(label string) (tunnelAddressTestDelivery, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delivery, ok := self.byLabel[label]
	return delivery, ok
}

// One labeled packet a test sends until it has what it waits for.
type tunnelAddressTestSend struct {
	label string
	// sends one fresh copy
	send func()
	// the address the echo must come back to; invalid for no echo
	echoTo netip.Addr
	// the echoes of the device that sent it
	echoes *tunnelAddressTestEchoes
	// a socket sent it, which must read the echo too
	socket bool
}

// Sends each packet again every 100ms until the provider has it and, for an
// echo, until the device delivered the echo and the socket that sent it, if one
// did, has read it. Returns the source each label reached the provider from, and
// fails the test when an address a provider received is not in the tunnel nat's
// list.
func runTunnelAddressTestSends(t *testing.T, receipts <-chan tunnelAddressTestReceipt, sends []*tunnelAddressTestSend) map[string]netip.Addr {
	t.Helper()
	received := map[string]netip.Addr{}
	done := func(send *tunnelAddressTestSend) bool {
		if _, ok := received[send.label]; !ok {
			return false
		}
		if !send.echoTo.IsValid() {
			return true
		}
		if _, ok := send.echoes.get(send.label); !ok {
			return false
		}
		if !send.socket {
			return true
		}
		_, ok := send.echoes.get("socket read " + send.label)
		return ok
	}
	allDone := func() bool {
		for _, send := range sends {
			if !done(send) {
				return false
			}
		}
		return true
	}
	foreign := map[netip.Addr]bool{}
	receive := func(receipt tunnelAddressTestReceipt) {
		if !connect.IsTunnelNatAddress(receipt.sourceAddress) && !tunnelAddressTestProbeSources[receipt.sourceAddress] && !foreign[receipt.sourceAddress] {
			foreign[receipt.sourceAddress] = true
			t.Errorf("a provider received a packet from %s, which is not in the tunnel nat's list", receipt.sourceAddress)
		}
		if receipt.label != "" {
			received[receipt.label] = receipt.sourceAddress
		}
	}
	resend := time.NewTicker(100 * time.Millisecond)
	defer resend.Stop()
	timeout := time.After(60 * time.Second)
	for _, send := range sends {
		send.send()
	}
	for !allDone() {
		select {
		case receipt := <-receipts:
			receive(receipt)
		case <-resend.C:
			for _, send := range sends {
				if !done(send) {
					send.send()
				}
			}
		case <-timeout:
			for _, send := range sends {
				if !done(send) {
					_, providerHasIt := received[send.label]
					_, delivered := send.echoes.get(send.label)
					t.Errorf("%s: the provider has it %t, the device delivered its echo %t, and it is not done: it never arrived, no echo came back or the socket did not read its echo", send.label, providerHasIt, delivered)
				}
			}
			t.FailNow()
		}
	}
	// what arrived meanwhile
	for {
		select {
		case receipt := <-receipts:
			receive(receipt)
		default:
			for _, send := range sends {
				if !send.echoTo.IsValid() {
					continue
				}
				delivery, _ := send.echoes.get(send.label)
				if delivery.destination != send.echoTo || !delivery.valid {
					t.Errorf("%s: echo delivered to %s (checksums valid %t), want %s", send.label, delivery.destination, delivery.valid, send.echoTo)
				}
			}
			return received
		}
	}
}

// Sends a pooled copy of a packet through the device's go batch entry.
func tunnelAddressTestSendBatch(device *DeviceLocal, packet []byte) {
	device.SendPacketsNoCopy([][]byte{connect.MessagePoolCopy(packet)})
}

// Sends a packet through the device's packed native batch entry.
func tunnelAddressTestSendPacked(device *DeviceLocal, packet []byte) {
	packed := binary.BigEndian.AppendUint16(nil, uint16(len(packet)))
	device.SendPacketBatch(append(packed, packet...))
}

// Writes through a socket of the device until its echo comes back to it.
func tunnelAddressTestSocketSend(t *testing.T, ctx context.Context, device *DeviceLocal, address string, label string, echoes *tunnelAddressTestEchoes) *tunnelAddressTestSend {
	t.Helper()
	conn, err := device.DialContext(ctx, "udp", address)
	if err != nil {
		t.Fatalf("dial %s: %v", address, err)
	}
	t.Cleanup(func() { conn.Close() })
	local, err := netip.ParseAddrPort(conn.LocalAddr().String())
	if err != nil {
		t.Fatalf("socket address %s: %v", conn.LocalAddr(), err)
	}
	// the socket reads its echo only if the device restored its address
	go func() {
		buffer := make([]byte, 2048)
		for {
			n, err := conn.Read(buffer)
			if err != nil {
				return
			}
			if string(buffer[:n]) == label {
				echoes.stateLock.Lock()
				echoes.byLabel["socket read "+label] = tunnelAddressTestDelivery{}
				echoes.stateLock.Unlock()
			}
		}
	}()
	return &tunnelAddressTestSend{
		label: label,
		send: func() {
			conn.Write([]byte(label))
		},
		echoTo: local.Addr().Unmap(),
		echoes: echoes,
		socket: true,
	}
}

// What providers receive from the tunnels of devices, through the real send
// paths: the app tun of a device on each lan, by the singular, go batch and
// packed native entries, in both families; the sockets, in both families; a
// hosted device's ipv4-only tun and WireGuard peer; and a probe's tun. Every
// address a provider receives, these and the upgrade mux's own, is in the
// tunnel nat's list; a connection keeps its entry, whichever entry point its
// packets take; and each echo comes back to the tun's own address with its
// checksums whole. Before, providers read each tun's own address.
func TestDeviceLocalProvidersReceiveOnlyTunnelNatAddresses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	providerClient, receipts := startTunnelAddressTestProvider(t, ctx)

	sends := []*tunnelAddressTestSend{}
	// the labels of each device's tuns, by tun, to compare their entries
	tunLabels := []map[string][]string{}
	for i, lan := range tunnelAddressTestLans {
		device := newTunnelAddressTestDevice(t, ctx, providerClient, lan, connect.NewId())
		echoes := watchTunnelAddressTestEchoes(device)
		labels := map[string][]string{}
		tunLabels = append(tunLabels, labels)

		// the app's tun takes 10.a.b.150 on the first /24 its lan leaves free
		wantTunIpv4 := connect.TunnelLocalIpv4([]netip.Prefix{lan})
		tunIpv4 := netip.MustParseAddr(device.TunnelLocalAddress())
		if tunIpv4 != wantTunIpv4 {
			t.Fatalf("device on %s took tun address %s, want %s", lan, tunIpv4, wantTunIpv4)
		}
		tunIpv6 := netip.MustParseAddr(device.TunnelLocalAddressIpv6())
		appSend := func(tun string, source netip.Addr, entry string, sendPacket func([]byte)) {
			label := fmt.Sprintf("echo lan %d %s %s", i, tun, entry)
			packet := tunnelAddressTestDatagram(source, label)
			labels[tun] = append(labels[tun], label)
			sends = append(sends, &tunnelAddressTestSend{
				label:  label,
				send:   func() { sendPacket(packet) },
				echoTo: source,
				echoes: echoes,
			})
		}
		singular := func(packet []byte) { device.SendPacket(packet, int32(len(packet))) }
		batch := func(packet []byte) { tunnelAddressTestSendBatch(device, packet) }
		packed := func(packet []byte) { tunnelAddressTestSendPacked(device, packet) }
		appSend("app v4", tunIpv4, "singular", singular)
		appSend("app v4", tunIpv4, "batch", batch)
		appSend("app v4", tunIpv4, "packed", packed)
		appSend("app v6", tunIpv6, "singular", singular)
		appSend("app v6", tunIpv6, "batch", batch)
		appSend("app v6", tunIpv6, "packed", packed)

		// the sockets' private tun, in both families
		for _, address := range []string{"203.0.113.7:123", "[2001:20::7]:123"} {
			tun := "socket v4"
			if strings.HasPrefix(address, "[") {
				tun = "socket v6"
			}
			label := fmt.Sprintf("echo lan %d %s", i, tun)
			labels[tun] = append(labels[tun], label)
			sends = append(sends, tunnelAddressTestSocketSend(t, ctx, device, address, label, echoes))
		}

		if i == 1 {
			// a hosted device's ipv4-only tun, which takes TunnelLocalIpv4(nil),
			// clear of this device's app tun on 10.0.1.0/24, and its WireGuard
			// peer, an address of the server's peer pool
			hostedTun := connect.TunnelLocalIpv4(nil)
			peer := netip.MustParseAddr("10.73.41.9")
			for _, local := range []netip.Addr{hostedTun, peer} {
				unmap, err := device.MapTunnelNatAddresses([]netip.Addr{local})
				if err != nil {
					t.Fatalf("map %s: %v", local, err)
				}
				t.Cleanup(unmap)
			}
			appSend("hosted tun", hostedTun, "singular", singular)
			appSend("hosted peer", peer, "singular", singular)
		}
	}

	// a probe's tun, on a device of its own, with no echo: the probe's
	// receive filter dereferences the path of every delivery
	probeDevice := newTunnelAddressTestDevice(t, ctx, providerClient, tunnelAddressTestLans[0], connect.NewId())
	harness, err := newProbeHarness(ctx, probeDevice)
	if err != nil {
		t.Fatalf("probe harness: %v", err)
	}
	t.Cleanup(harness.close)
	probeLabels := map[string][]string{}
	for _, address := range []string{"203.0.113.7:123", "[2001:20::7]:123"} {
		conn, err := harness.tun.DialContext(ctx, "udp", address)
		if err != nil {
			t.Fatalf("probe dial %s: %v", address, err)
		}
		t.Cleanup(func() { conn.Close() })
		tun := "probe v4"
		if strings.HasPrefix(address, "[") {
			tun = "probe v6"
		}
		label := "probe " + tun
		probeLabels[tun] = append(probeLabels[tun], label)
		sends = append(sends, &tunnelAddressTestSend{
			label: label,
			send:  func() { conn.Write([]byte(label)) },
		})
	}
	appTunIpv4 := netip.MustParseAddr(probeDevice.TunnelLocalAddress())
	appLabel := "probe device app v4"
	appPacket := tunnelAddressTestDatagram(appTunIpv4, appLabel)
	probeLabels["app v4"] = []string{appLabel}
	sends = append(sends, &tunnelAddressTestSend{
		label: appLabel,
		send:  func() { probeDevice.SendPacket(appPacket, int32(len(appPacket))) },
	})
	tunLabels = append(tunLabels, probeLabels)

	received := runTunnelAddressTestSends(t, receipts, sends)

	// the labels of one tun share one connection, which keeps its entry
	// whichever entry point its packets take
	for i, labels := range tunLabels {
		for tun, tunLabels := range labels {
			entry := received[tunLabels[0]]
			for _, label := range tunLabels[1:] {
				if received[label] != entry {
					t.Errorf("device %d %s left from %s and %s", i, tun, entry, received[label])
				}
			}
		}
	}
}

// Devices built again and again spread over the list, and no id feeds the
// pick: sixteen devices of one client id, all on one lan, assign one tun
// address in each family, yet providers receive their connections from
// several entries, and each echo comes back to the tun's address. Sixteen picks land on 2 or
// fewer of 8 entries with probability about 28*(1/4)^16, 7e-9. Before, every
// device reached providers from the tun's one address.
func TestDeviceLocalDevicesOfOneClientIdSpreadOverTheList(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	providerClient, receipts := startTunnelAddressTestProvider(t, ctx)

	clientId := connect.NewId()
	sends := []*tunnelAddressTestSend{}
	for i := range 16 {
		device := newTunnelAddressTestDevice(t, ctx, providerClient, tunnelAddressTestLans[0], clientId)
		echoes := watchTunnelAddressTestEchoes(device)
		for _, source := range []netip.Addr{
			netip.MustParseAddr(device.TunnelLocalAddress()),
			netip.MustParseAddr(device.TunnelLocalAddressIpv6()),
		} {
			label := fmt.Sprintf("echo device %d %s", i, source)
			packet := tunnelAddressTestDatagram(source, label)
			sends = append(sends, &tunnelAddressTestSend{
				label:  label,
				send:   func() { device.SendPacket(packet, int32(len(packet))) },
				echoTo: source,
				echoes: echoes,
			})
		}
	}
	received := runTunnelAddressTestSends(t, receipts, sends)

	entries := map[bool]map[netip.Addr]bool{false: {}, true: {}}
	for _, entry := range received {
		entries[entry.Is6()][entry] = true
	}
	for ipv6, family := range entries {
		if len(family) < 3 {
			t.Errorf("16 devices reached providers from %d addresses (ipv6 %t), want 3 or more: %v", len(family), ipv6, family)
		}
	}
	t.Logf("16 devices took %d ipv4 and %d ipv6 entries", len(entries[false]), len(entries[true]))
}

// A packet from an address the device's tunnel nat does not hold never
// reaches a provider, in either family, and the nat counts each by family:
// one from the lan's own addresses, which a weak-host OS routes into the tun
// for a socket bound to the Wi-Fi address, and one from a tun no mapping
// covers. A packet from the platform tun's address, sent after each, shows
// the window carried them. Before, both left unchanged and unscrubbed.
func TestDeviceLocalDropsUnheldSources(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	providerClient, receipts := startTunnelAddressTestProvider(t, ctx)
	device := newTunnelAddressTestDevice(t, ctx, providerClient, tunnelAddressTestLans[0], connect.NewId())

	unheld := map[string]func(){}
	for _, source := range []string{"192.168.1.23", "2001:db8:aaaa::1234"} {
		label := "unheld lan " + source
		packet := tunnelAddressTestDatagram(netip.MustParseAddr(source), label)
		unheld[label] = func() { device.SendPacket(packet, int32(len(packet))) }
	}
	// a tun whose packets reach the device as the probe's do, but unmapped
	tun, err := connect.CreateTun(ctx, connect.DefaultTunSettings())
	if err != nil {
		t.Fatal(err)
	}
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for {
			packet, err := tun.Read()
			if err != nil {
				return
			}
			device.SendPacket(packet, int32(len(packet)))
		}
	}()
	t.Cleanup(func() {
		tun.Close()
		<-pumpDone
	})
	for _, address := range []string{"203.0.113.7:123", "[2001:20::7]:123"} {
		conn, err := tun.DialContext(ctx, "udp", address)
		if err != nil {
			t.Fatalf("dial %s: %v", address, err)
		}
		t.Cleanup(func() { conn.Close() })
		label := "unheld tun " + address
		unheld[label] = func() { conn.Write([]byte(label)) }
	}

	ipv4Before, ipv6Before, _ := device.tunnelNat.UnheldSourceDropCounts()
	tunIpv4 := netip.MustParseAddr(device.TunnelLocalAddress())
	controls := 0
	round := 0
	send := func() {
		for _, send := range unheld {
			send()
		}
		packet := tunnelAddressTestDatagram(tunIpv4, fmt.Sprintf("control %d", round))
		device.SendPacket(packet, int32(len(packet)))
		round += 1
	}
	send()
	resend := time.NewTicker(50 * time.Millisecond)
	defer resend.Stop()
	timeout := time.After(60 * time.Second)
	// five rounds through the window: an unheld packet the nat passed would
	// have reached the provider with them
	for controls < 5 {
		select {
		case receipt := <-receipts:
			if strings.HasPrefix(receipt.label, "control ") {
				controls += 1
			} else if _, ok := unheld[receipt.label]; ok {
				t.Errorf("%s reached the provider from %s", receipt.label, receipt.sourceAddress)
			} else if !connect.IsTunnelNatAddress(receipt.sourceAddress) && !tunnelAddressTestProbeSources[receipt.sourceAddress] {
				t.Errorf("a provider received a packet from %s", receipt.sourceAddress)
			}
		case <-resend.C:
			send()
		case <-timeout:
			t.Fatalf("the provider received %d control packets of %d", controls, round)
		}
	}
	ipv4After, ipv6After, _ := device.tunnelNat.UnheldSourceDropCounts()
	if ipv4After <= ipv4Before || ipv6After <= ipv6Before {
		t.Errorf("unheld source drops went from %d to %d (ipv4) and %d to %d (ipv6), want both to rise", ipv4Before, ipv4After, ipv6Before, ipv6After)
	}
}

// The upgrade mux is held however many tuns the device's tunnel nat holds:
// holding a tun's addresses takes no entry, since each connection draws its
// own, so a window built after a host mapped sixteen tuns of each family still
// has its mux, held, and so does a rebuild. Before, each tun took one of eight
// entries per family, and a window built after the others took the last ran
// without its mux, and DNS to the mask stand-in failed until the next window.
func TestDeviceLocalUpgradeMuxWithManyTuns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	providerClient, _ := startTunnelAddressTestProvider(t, ctx)
	device := newTunnelAddressTestIdleDevice(t, ctx, providerClient, tunnelAddressTestLans[0], connect.NewId())

	const taken = 16
	for i := range taken {
		locals := []netip.Addr{
			netip.AddrFrom4([4]byte{192, 168, 1, byte(10 + i)}),
			netip.AddrFrom16([16]byte{0xfd, 0x75, 0x72, 0x6e, 0x65, 0x74, 0, 0, 0, 0, 0, 0, 0, 0, 2, byte(i)}),
		}
		unmap, err := device.MapTunnelNatAddresses(locals)
		if err != nil {
			t.Fatalf("hold tun %d of %d: %v", i, taken, err)
		}
		t.Cleanup(unmap)
	}

	// the window the device builds, and the window it rebuilds, each with a
	// mapped mux
	window := func(prior connect.UserNatClient) *connect.UpgradeMux {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			device.stateLock.Lock()
			remote := device.remoteUserNatClient
			upgradeMux := device.upgradeMux
			device.stateLock.Unlock()
			if remote != nil && remote != prior {
				if upgradeMux == nil {
					t.Fatalf("after other tuns took %d entries, the device built a window without an upgrade mux", taken)
				}
				for _, local := range upgradeMux.LocalAddresses() {
					if !device.tunnelNat.Holds(local) {
						t.Fatalf("the upgrade mux's %s is not held", local)
					}
				}
				return upgradeMux
			}
			if deadline.Before(time.Now()) {
				t.Fatalf("the device built no window")
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	connectTunnelAddressTestDevice(device)
	window(nil)
	device.stateLock.Lock()
	prior := device.remoteUserNatClient
	device.stateLock.Unlock()
	device.Reconnect(&ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}})
	window(prior)
}
