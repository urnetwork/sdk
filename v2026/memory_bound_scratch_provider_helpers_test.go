package sdk

// Helpers of the provider and local-route scratch bounds
// (memory_bound_scratch_provider_test.go): the iOS packet tunnel's 32/32
// ledgers and the nats, providers and tunnel nat the sdk's own constructors
// build from them, allocation-free IPv4 packet builders and parsers, loopback
// peers whose replies a test holds at a barrier, and the runtime readings the
// bounds compare against the ledgers.
//
// Every value here is read by one test goroutine unless its comment says
// otherwise; the receive callbacks run on the nat's workers and hand the test
// fixed-size values over buffered channels, which allocate nothing.

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// How long a barrier wait may take before the test fails. A wait that ends
// sooner proves nothing by itself; every wait here ends on an event.
const providerScratchBarrierTimeout = 30 * time.Second

// Receives the barrier value ch announces, or fails the test.
func providerScratchWait[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(providerScratchBarrierTimeout):
		t.Fatalf("barrier %s did not arrive", what)
		var zero T
		return zero
	}
}

// The iOS packet tunnel's device memory at 32/32: its settings, as
// defaultDeviceLocalSettingsForPlatformPolicy("ios") gives them with the
// provider allowed, and the device's transfer ledgers built from them.
type providerScratchIos struct {
	settings      *DeviceLocalSettings
	memory        *deviceLocalTransferMemory
	providerShare ByteCount
}

// Fails unless the iOS policy's target is the packet tunnel's 32 MiB.
func newProviderScratchIos(t *testing.T) *providerScratchIos {
	t.Helper()
	settings := defaultDeviceLocalSettingsForPlatformPolicy("ios", false)
	if settings.MemoryTargetByteCount != iosPacketTunnelMemoryTargetByteCount {
		t.Fatalf("the iOS policy's target is %d, want the packet tunnel's %d", settings.MemoryTargetByteCount, iosPacketTunnelMemoryTargetByteCount)
	}
	settings.AllowProvider = true
	memory := newDeviceLocalTransferMemoryForPlatform(settings, true)
	if memory == nil {
		t.Fatal("the iOS policy built no transfer ledgers")
	}
	configureDeviceLocalClientMemoryForPlatform(settings, memory, true)
	_, _, _, providerShare := deviceMemoryShares(settings)
	return &providerScratchIos{
		settings:      settings,
		memory:        memory,
		providerShare: providerShare,
	}
}

// The local-route nat as the device builds it: the provider's fallback nat
// (newDeviceLocalProviderWithOverrides) and the multi client's local nat
// (deviceMultiClientLocalUserNatSettings) take the same settings and the same
// nat ledger. dial, when set, is the device's local dial seam
// (DeviceLocalSettings.LocalDialContextSettings).
func (self *providerScratchIos) newLocalRouteNat(t *testing.T, ctx context.Context, dial *connect.DialContextSettings) *connect.LocalUserNat {
	t.Helper()
	settings := providerLocalUserNatSettingsForProfile(
		self.providerShare,
		self.settings.MemoryTargetByteCount,
		true,
		connect.NewNoopLogger(),
		dial,
	)
	settings.MemoryBudget = self.memory.nat
	nat, err := connect.TryNewLocalUserNat(ctx, "scratch-local-route", settings)
	if err != nil {
		t.Fatalf("admit local-route nat: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), providerScratchBarrierTimeout)
		defer cancel()
		_ = nat.CloseAndWait(closeCtx)
	})
	return nat
}

// The first device-side port of a fixture's flows, and its fence's: a pure
// ACK of no connection, which the nat answers with a reset (connect
// TcpBufferSettings.EnableOrphanRst) from its send shard. A bounded nat has
// one send shard (connect boundedNatMemorySettings), which admits or refuses
// each packet's flow in the order sent, so once the fence's reset returns,
// every packet sent before it is admitted or refused. A pure ACK takes no
// ledger bytes (connect natProtocolOnlyPackets), so the fence passes a full
// ledger.
const providerScratchFirstPort = 30000

// The port of no listener the fence's ACK names (discard).
const providerScratchFencePeerPort = 9

// The fence's pure ACK, pooled.
func providerScratchFencePacket() []byte {
	return providerScratchTcp4Packet(providerScratchFirstPort, providerScratchFencePeerPort, 1, 1, providerScratchTcpAck, nil)
}

// Reads the fence port's returns until the nat's reset.
func providerScratchAwaitFence(t *testing.T, returns *providerScratchReturns) {
	t.Helper()
	for {
		returned := returns.next(t, providerScratchFirstPort, "the fence's reset")
		if returned.flags&providerScratchTcpRst != 0 {
			return
		}
	}
}

// The local-route nat, its returns by device-side port, and its entry point.
type providerScratchLocalRoute struct {
	ios     *providerScratchIos
	nat     *connect.LocalUserNat
	returns *providerScratchReturns
	source  connect.TransferPath
	send    providerScratchSend
}

// portCount device-side ports from providerScratchFirstPort reach the test,
// the fence's included; dial is the local dial seam, nil for the platform's.
func newProviderScratchLocalRoute(t *testing.T, portCount int, dial *connect.DialContextSettings) *providerScratchLocalRoute {
	t.Helper()
	ios := newProviderScratchIos(t)
	nat := ios.newLocalRouteNat(t, t.Context(), dial)
	returns := newProviderScratchReturns(providerScratchFirstPort, portCount, 128)
	nat.AddReceivePacketCallback(func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		returns.receive(packet)
	})
	source := connect.SourceId(connect.NewId())
	self := &providerScratchLocalRoute{
		ios:     ios,
		nat:     nat,
		returns: returns,
		source:  source,
		send: func(packet []byte) bool {
			return nat.SendPacket(source, providerScratchProvideMode, packet, -1)
		},
	}
	self.fence(t)
	return self
}

// Returns once every packet sent before it has been admitted or refused.
func (self *providerScratchLocalRoute) fence(t *testing.T) {
	t.Helper()
	providerScratchSendOwned(t, self.send, providerScratchFencePacket(), "the fence")
	providerScratchAwaitFence(t, self.returns)
}

// The ledgers' charges: the transfer root, which counts every descendant
// (nat, provider, client), and the dial ledger beside it. A charge is what a
// ledger admitted and what it counted beside it (TransferMemoryBudget.Count:
// small work, as a tunnel nat flow, is counted, never refused; owner
// 2026-12-19, count all, limit the big): usedByteCount what each holds now,
// reservedByteCount what each has taken in all.
type providerScratchCharge struct {
	usedByteCount     ByteCount
	reservedByteCount ByteCount
}

// Both ledgers' charges now.
func (self *providerScratchIos) charge() providerScratchCharge {
	charge := providerScratchCharge{}
	for _, budget := range []*connect.TransferMemoryBudget{self.memory.root, self.memory.dial} {
		if budget == nil {
			continue
		}
		stats := budget.Stats()
		counted, _ := budget.CountedCounts()
		charge.usedByteCount += stats.UsedByteCount + stats.CountedByteCount
		charge.reservedByteCount += stats.ReservedByteCount + counted
	}
	return charge
}

// What the process holds after a forced collection: the live heap, the
// goroutine stacks and the goroutines.
type providerScratchHeld struct {
	heapLiveBytes     int64
	stackBytes        int64
	goroutines        int
	sendSequenceCount int
}

// Read by one test goroutine; package level so a reading allocates nothing
// in the window it measures.
var (
	providerScratchMemStats runtime.MemStats
	providerScratchSamples  = []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
	}
)

// Two collections: the first leaves what sync.Pools held in their victim
// caches live, and the second drops it, so neither reading counts objects
// some pool happened to cache.
func providerScratchReadHeld() providerScratchHeld {
	runtime.GC()
	runtime.GC()
	metrics.Read(providerScratchSamples)
	return providerScratchHeld{
		heapLiveBytes:     int64(providerScratchSamples[0].Value.Uint64()),
		stackBytes:        int64(providerScratchSamples[1].Value.Uint64()),
		goroutines:        runtime.NumGoroutine(),
		sendSequenceCount: providerScratchSendSequenceCount(),
	}
}

// The live send sequences: the goroutines that run one
// (connect SendBuffer.runSendSequence).
func providerScratchSendSequenceCount() int {
	var stacks strings.Builder
	if err := pprof.Lookup("goroutine").WriteTo(&stacks, 2); err != nil {
		panic(err)
	}
	return strings.Count(stacks.String(), "connect.(*SendBuffer).runSendSequence(")
}

// What of a send sequence's goroutine stack the runtime reserve holds rather
// than a ledger: a sequence's envelope is charged its heap alone
// (DeviceLocalSettings.SendSequenceMemoryByteCount, 50 KiB on iOS), not
// connect's whole cost (SendBufferSettings.SequenceMemoryByteCount, 96 KiB),
// which adds the grown stack of its goroutine, since the runtime reserve
// holds goroutine stacks (owner 2026-12-16).
func providerScratchSequenceStackByteCount(settings *DeviceLocalSettings) int64 {
	return int64(connect.DefaultSendBufferSettings().SequenceMemoryByteCount) - settings.SendSequenceMemoryByteCount
}

// Cumulative heap bytes allocated, exact: ReadMemStats flushes every P's
// cache under a stopped world.
func providerScratchAllocatedBytes() int64 {
	runtime.ReadMemStats(&providerScratchMemStats)
	return int64(providerScratchMemStats.TotalAlloc)
}

// One operation's cost over count runs: the heap bytes it allocated, the
// ledger bytes it reserved (cumulative, so a claim taken and given back
// counts), and the goroutines it left, per run.
type providerScratchPerOp struct {
	count          int
	allocatedBytes int64
	chargedBytes   int64
	goroutines     float64
}

// Runs op count times. Warm runs belong to the caller, before this.
func measureProviderScratchPerOp(ios *providerScratchIos, count int, op func(index int)) providerScratchPerOp {
	runtime.GC()
	goroutinesBefore := runtime.NumGoroutine()
	chargeBefore := ios.charge()
	allocatedBefore := providerScratchAllocatedBytes()
	for index := range count {
		op(index)
	}
	allocatedAfter := providerScratchAllocatedBytes()
	chargeAfter := ios.charge()
	goroutinesAfter := runtime.NumGoroutine()
	return providerScratchPerOp{
		count:          count,
		allocatedBytes: (allocatedAfter - allocatedBefore) / int64(count),
		chargedBytes:   int64(chargeAfter.reservedByteCount-chargeBefore.reservedByteCount) / int64(count),
		goroutines:     float64(goroutinesAfter-goroutinesBefore) / float64(count),
	}
}

// Asserts the bound of an operation: what it allocates is within what the
// ledgers charge it, with allowance for a test peer's own allocation per run.
func (self providerScratchPerOp) check(t *testing.T, operation string, allowance int64) {
	t.Helper()
	t.Logf("[scratch-provider] %s count=%d allocated/op=%d charged/op=%d allowance/op=%d goroutines/op=%.2f",
		operation, self.count, self.allocatedBytes, self.chargedBytes, allowance, self.goroutines)
	if self.chargedBytes+allowance < self.allocatedBytes {
		t.Errorf("%s allocates %d bytes a run, past the %d its ledgers charge it (+%d allowance)",
			operation, self.allocatedBytes, self.chargedBytes, allowance)
	}
}

// The process and ledgers before a load is held, for providerScratchInFlight.
type providerScratchBaseline struct {
	held   providerScratchHeld
	charge providerScratchCharge
}

// Reads the baseline after the fixture is built and warm.
func beginProviderScratchInFlight(ios *providerScratchIos) providerScratchBaseline {
	held := providerScratchReadHeld()
	return providerScratchBaseline{held: held, charge: ios.charge()}
}

// What a held load added: live heap, stacks and goroutines over the
// baseline, and the bytes the ledgers hold for it.
type providerScratchInFlight struct {
	offered      int
	admitted     int
	heapBytes    int64
	stackBytes   int64
	goroutines   int
	chargedBytes int64
	// the stacks of the send sequences the load started, up to what of each
	// the runtime reserve holds (providerScratchSequenceStackByteCount),
	// which no ledger is charged
	reserveStackBytes int64
}

// Reads what the load held over the baseline, with offered and admitted for
// the record.
func (self providerScratchBaseline) end(ios *providerScratchIos, offered int, admitted int) providerScratchInFlight {
	held := providerScratchReadHeld()
	charge := ios.charge()
	stackBytes := held.stackBytes - self.held.stackBytes
	sequences := int64(max(0, held.sendSequenceCount-self.held.sendSequenceCount))
	return providerScratchInFlight{
		offered:           offered,
		admitted:          admitted,
		heapBytes:         held.heapLiveBytes - self.held.heapLiveBytes,
		stackBytes:        stackBytes,
		goroutines:        held.goroutines - self.held.goroutines,
		chargedBytes:      int64(charge.usedByteCount - self.charge.usedByteCount),
		reserveStackBytes: max(0, min(stackBytes, sequences*providerScratchSequenceStackByteCount(ios.settings))),
	}
}

// Asserts a held load's bound: the heap and stacks it holds are within what
// the ledgers hold for it, with allowance, and its goroutines within a count
// the budget or the settings derive, whatever was offered.
func (self providerScratchInFlight) check(t *testing.T, load string, allowance int64, goroutineBound int) {
	t.Helper()
	held := self.heapBytes + self.stackBytes - self.reserveStackBytes
	t.Logf("[scratch-provider] %s offered=%d admitted=%d heap=%d stacks=%d reserve_stacks=%d held=%d charged=%d allowance=%d goroutines=%d goroutineBound=%d",
		load, self.offered, self.admitted, self.heapBytes, self.stackBytes, self.reserveStackBytes, held,
		self.chargedBytes, allowance, self.goroutines, goroutineBound)
	if self.chargedBytes+allowance < held {
		t.Errorf("%s holds %d bytes of heap and stacks (less %d of its send sequences' stacks, the runtime reserve's), past the %d its ledgers hold (+%d allowance)",
			load, held, self.reserveStackBytes, self.chargedBytes, allowance)
	}
	if goroutineBound < self.goroutines {
		t.Errorf("%s holds %d goroutines, past its bound of %d", load, self.goroutines, goroutineBound)
	}
}

// The device-side address of the flows the tests open, and the loopback the
// nat dials. ProvideMode_Network lets the exit nat's dial policy reach a
// loopback peer, as the device's own network does.
var (
	providerScratchSourceIp = net.IPv4(10, 77, 0, 2).To4()
	providerScratchPeerIp   = net.IPv4(127, 0, 0, 1).To4()
)

const providerScratchProvideMode = protocol.ProvideMode_Network

// The ones' complement sum of b, added to sum (RFC 1071).
func providerScratchChecksum(sum uint32, b []byte) uint32 {
	for len(b) >= 2 {
		sum += uint32(b[0])<<8 | uint32(b[1])
		b = b[2:]
	}
	if len(b) == 1 {
		sum += uint32(b[0]) << 8
	}
	return sum
}

// Folds and complements a ones' complement sum.
func providerScratchChecksumFinish(sum uint32) uint16 {
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// Writes an IPv4 header for a transport of transportLength bytes.
func providerScratchIpv4Header(packet []byte, ipProtocol byte, sourceIp net.IP, destinationIp net.IP, transportLength int) {
	packet[0] = 0x45
	packet[1] = 0
	binary.BigEndian.PutUint16(packet[2:4], uint16(20+transportLength))
	binary.BigEndian.PutUint16(packet[4:6], 0)
	binary.BigEndian.PutUint16(packet[6:8], 0x4000)
	packet[8] = 64
	packet[9] = ipProtocol
	packet[10], packet[11] = 0, 0
	copy(packet[12:16], sourceIp.To4())
	copy(packet[16:20], destinationIp.To4())
	binary.BigEndian.PutUint16(packet[10:12], providerScratchChecksumFinish(providerScratchChecksum(0, packet[:20])))
}

// The checksum of an IPv4 packet's transport over its pseudo header, with
// the transport's checksum field zero.
func providerScratchTransportChecksum(packet []byte, ipProtocol byte) uint16 {
	transport := packet[20:]
	sum := providerScratchChecksum(0, packet[12:20])
	sum += uint32(ipProtocol)
	sum += uint32(len(transport))
	sum = providerScratchChecksum(sum, transport)
	return providerScratchChecksumFinish(sum)
}

// A pooled IPv4 UDP packet. The caller owns it; a nat send that succeeds
// takes it.
func providerScratchUdp4Packet(sourcePort int, destinationPort int, payload []byte) []byte {
	return providerScratchUdp4PacketFrom(providerScratchSourceIp, sourcePort, providerScratchPeerIp, destinationPort, payload)
}

// As providerScratchUdp4Packet, between any two addresses.
func providerScratchUdp4PacketFrom(sourceIp net.IP, sourcePort int, destinationIp net.IP, destinationPort int, payload []byte) []byte {
	length := 20 + 8 + len(payload)
	packet := connect.MessagePoolGet(length)[:length]
	providerScratchIpv4Header(packet, 17, sourceIp, destinationIp, 8+len(payload))
	udp := packet[20:]
	binary.BigEndian.PutUint16(udp[0:2], uint16(sourcePort))
	binary.BigEndian.PutUint16(udp[2:4], uint16(destinationPort))
	binary.BigEndian.PutUint16(udp[4:6], uint16(8+len(payload)))
	udp[6], udp[7] = 0, 0
	copy(udp[8:], payload)
	binary.BigEndian.PutUint16(udp[6:8], providerScratchTransportChecksum(packet, 17))
	return packet
}

const (
	providerScratchTcpFin = 0x01
	providerScratchTcpSyn = 0x02
	providerScratchTcpRst = 0x04
	providerScratchTcpPsh = 0x08
	providerScratchTcpAck = 0x10
)

// A pooled IPv4 TCP packet without options. The caller owns it; a nat send
// that succeeds takes it.
func providerScratchTcp4Packet(sourcePort int, destinationPort int, seq uint32, ack uint32, flags byte, payload []byte) []byte {
	length := 20 + 20 + len(payload)
	packet := connect.MessagePoolGet(length)[:length]
	providerScratchIpv4Header(packet, 6, providerScratchSourceIp, providerScratchPeerIp, 20+len(payload))
	tcp := packet[20:]
	binary.BigEndian.PutUint16(tcp[0:2], uint16(sourcePort))
	binary.BigEndian.PutUint16(tcp[2:4], uint16(destinationPort))
	binary.BigEndian.PutUint32(tcp[4:8], seq)
	binary.BigEndian.PutUint32(tcp[8:12], ack)
	tcp[12] = 5 << 4
	tcp[13] = flags
	binary.BigEndian.PutUint16(tcp[14:16], 65535)
	tcp[16], tcp[17], tcp[18], tcp[19] = 0, 0, 0, 0
	copy(tcp[20:], payload)
	binary.BigEndian.PutUint16(tcp[16:18], providerScratchTransportChecksum(packet, 6))
	return packet
}

// One packet the nat returned toward the device, parsed without allocating.
type providerScratchReturned struct {
	ipProtocol      byte
	sourcePort      int
	destinationPort int
	seq             uint32
	ack             uint32
	flags           byte
	payloadLength   int
}

// Parses an IPv4 UDP or TCP packet; false for anything else.
func providerScratchParse(packet []byte) (providerScratchReturned, bool) {
	if len(packet) < 20 || packet[0]>>4 != 4 {
		return providerScratchReturned{}, false
	}
	headerLength := int(packet[0]&0x0f) * 4
	totalLength := int(binary.BigEndian.Uint16(packet[2:4]))
	if totalLength < headerLength || len(packet) < totalLength {
		return providerScratchReturned{}, false
	}
	transport := packet[headerLength:totalLength]
	returned := providerScratchReturned{ipProtocol: packet[9]}
	switch returned.ipProtocol {
	case 17:
		if len(transport) < 8 {
			return providerScratchReturned{}, false
		}
		returned.sourcePort = int(binary.BigEndian.Uint16(transport[0:2]))
		returned.destinationPort = int(binary.BigEndian.Uint16(transport[2:4]))
		returned.payloadLength = len(transport) - 8
	case 6:
		if len(transport) < 20 {
			return providerScratchReturned{}, false
		}
		returned.sourcePort = int(binary.BigEndian.Uint16(transport[0:2]))
		returned.destinationPort = int(binary.BigEndian.Uint16(transport[2:4]))
		returned.seq = binary.BigEndian.Uint32(transport[4:8])
		returned.ack = binary.BigEndian.Uint32(transport[8:12])
		returned.flags = transport[13]
		dataOffset := int(transport[12]>>4) * 4
		if dataOffset < 20 || len(transport) < dataOffset {
			return providerScratchReturned{}, false
		}
		returned.payloadLength = len(transport) - dataOffset
	default:
		return providerScratchReturned{}, false
	}
	return returned, true
}

// Hands every packet a nat returns to the test, parsed, by the device-side
// port it returns to. The channel of a port is made before the flow opens;
// the callback only reads the map, so it takes no lock.
type providerScratchReturns struct {
	ports map[int]chan providerScratchReturned
	// the port of each SYN-ACK, for a test that does not know which of the
	// flows it offered were admitted
	synAcks chan int
}

// portCount ports from firstPort, each buffering depth packets; a port's
// packets past depth are dropped.
func newProviderScratchReturns(firstPort int, portCount int, depth int) *providerScratchReturns {
	ports := make(map[int]chan providerScratchReturned, portCount)
	for port := firstPort; port < firstPort+portCount; port += 1 {
		ports[port] = make(chan providerScratchReturned, depth)
	}
	return &providerScratchReturns{ports: ports, synAcks: make(chan int, portCount)}
}

// Borrows packet, as every receive callback does.
func (self *providerScratchReturns) receive(packet []byte) {
	returned, ok := providerScratchParse(packet)
	if !ok {
		return
	}
	if ch, ok := self.ports[returned.destinationPort]; ok {
		// announced before the port's channel has it, so a test that has
		// read a SYN-ACK from the port can drain its announcement
		if returned.ipProtocol == 6 && returned.flags&(providerScratchTcpSyn|providerScratchTcpAck) == providerScratchTcpSyn|providerScratchTcpAck {
			select {
			case self.synAcks <- returned.destinationPort:
			default:
			}
		}
		select {
		case ch <- returned:
		default:
		}
	}
}

// Drops the SYN-ACK announcements of flows the test already established.
func (self *providerScratchReturns) drainSynAcks() {
	for {
		select {
		case <-self.synAcks:
		default:
			return
		}
	}
}

// Establishes each of admitted flows whose SYN-ACK is announced, once each:
// a SYN-ACK the nat sends again for a flow already established is skipped.
// Every SYN-ACK can be there before the first is read, and their ACKs then
// follow each other at once, so fence, of the nat send reaches, runs after
// every providerScratchFenceEvery of them.
func (self *providerScratchReturns) establishAnnounced(t *testing.T, send providerScratchSend, fence func(t *testing.T), flows map[int]*providerScratchTcpFlow, admitted int) {
	t.Helper()
	established := make(map[int]bool, admitted)
	for len(established) < admitted {
		port := providerScratchWait(t, self.synAcks, "an admitted flow's SYN-ACK")
		flow, ok := flows[port]
		if !ok || established[port] {
			continue
		}
		established[port] = true
		providerScratchTcpEstablish(t, send, self, flow)
		if len(established)%providerScratchFenceEvery == 0 {
			fence(t)
		}
	}
}

// The next packet returned to port.
func (self *providerScratchReturns) next(t *testing.T, port int, what string) providerScratchReturned {
	t.Helper()
	return providerScratchWait(t, self.ports[port], what)
}

// A loopback UDP peer that answers each datagram with the same bytes. With
// hold set, each datagram is announced on arrived and its answer waits for
// release, so a test can hold flows with a datagram in flight.
type providerScratchUdpPeer struct {
	conn    *net.UDPConn
	port    int
	hold    bool
	arrived chan struct{}
	release chan struct{}
	done    chan struct{}
}

// With hold, answers all depth datagrams it holds once release closes.
func newProviderScratchUdpPeer(t *testing.T, hold bool, depth int) *providerScratchUdpPeer {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: providerScratchPeerIp})
	if err != nil {
		t.Fatalf("udp peer listen: %v", err)
	}
	// Each flow's datagram is sent once. The default buffer, 212,992 bytes on
	// Linux, holds 222 of them at the 960 bytes the kernel charges each, fewer
	// than a test's flows, so a reader that ran late lost some. This one is
	// doubled and holds 443.
	if err := conn.SetReadBuffer(212992); err != nil {
		t.Fatalf("udp peer receive buffer: %v", err)
	}
	peer := &providerScratchUdpPeer{
		conn:    conn,
		port:    conn.LocalAddr().(*net.UDPAddr).Port,
		hold:    hold,
		arrived: make(chan struct{}, depth),
		release: make(chan struct{}),
		done:    make(chan struct{}),
	}
	go func() {
		defer close(peer.done)
		buffer := make([]byte, 2048)
		type held struct {
			addr   netip.AddrPort
			length int
		}
		helds := make([]held, 0, depth)
		heldBuffers := make([][]byte, depth)
		for i := range heldBuffers {
			heldBuffers[i] = make([]byte, 2048)
		}
		for {
			n, addr, err := conn.ReadFromUDPAddrPort(buffer)
			if err != nil {
				return
			}
			if !hold {
				_, _ = conn.WriteToUDPAddrPort(buffer[:n], addr)
				continue
			}
			if len(helds) < depth {
				copy(heldBuffers[len(helds)], buffer[:n])
				helds = append(helds, held{addr: addr, length: n})
			}
			peer.arrived <- struct{}{}
			if len(helds) == depth {
				<-peer.release
				for i, h := range helds {
					_, _ = conn.WriteToUDPAddrPort(heldBuffers[i][:h.length], h.addr)
				}
				helds = helds[:0]
			}
		}
	}()
	t.Cleanup(peer.close)
	return peer
}

// Releases what it holds, closes and joins.
func (self *providerScratchUdpPeer) close() {
	select {
	case <-self.release:
	default:
		close(self.release)
	}
	_ = self.conn.Close()
	<-self.done
}

// A loopback TCP peer. Each accepted connection is announced on accepted.
// With hold set, it is kept open, read by nothing and served by no goroutine
// of the peer's, until close; the peer's only cost per connection is the
// connection itself. Otherwise it is echoed by a goroutine of its own, and
// with download set the peer first writes that many bytes to it.
type providerScratchTcpPeer struct {
	listener *net.TCPListener
	port     int
	accepted chan struct{}
	wg       sync.WaitGroup
	done     chan struct{}

	stateLock sync.Mutex
	conns     []net.Conn
}

// A peer with no download.
func newProviderScratchTcpPeer(t *testing.T, hold bool, depth int) *providerScratchTcpPeer {
	t.Helper()
	return newProviderScratchTcpPeerWithDownload(t, hold, depth, 0)
}

// depth bounds the accepts announced before the test reads them.
func newProviderScratchTcpPeerWithDownload(t *testing.T, hold bool, depth int, download int) *providerScratchTcpPeer {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: providerScratchPeerIp})
	if err != nil {
		t.Fatalf("tcp peer listen: %v", err)
	}
	peer := &providerScratchTcpPeer{
		listener: listener,
		port:     listener.Addr().(*net.TCPAddr).Port,
		accepted: make(chan struct{}, depth),
		done:     make(chan struct{}),
		conns:    make([]net.Conn, 0, depth),
	}
	downloadBytes := make([]byte, download)
	go func() {
		defer close(peer.done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				peer.stateLock.Lock()
				defer peer.stateLock.Unlock()
				peer.conns = append(peer.conns, conn)
			}()
			if 0 < download {
				if _, err := conn.Write(downloadBytes); err != nil {
					continue
				}
			}
			peer.accepted <- struct{}{}
			if hold {
				continue
			}
			peer.wg.Add(1)
			go func() {
				defer peer.wg.Done()
				buffer := make([]byte, 4096)
				for {
					n, err := conn.Read(buffer)
					if err != nil {
						return
					}
					if _, err := conn.Write(buffer[:n]); err != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(peer.close)
	return peer
}

// Closes the listener and every connection, and joins.
func (self *providerScratchTcpPeer) close() {
	_ = self.listener.Close()
	<-self.done
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		for _, conn := range self.conns {
			_ = conn.Close()
		}
	}()
	self.wg.Wait()
}

// A device-side TCP endpoint of one nat flow: the client half of the
// handshake and of the data, with the sequence numbers the nat returned.
type providerScratchTcpFlow struct {
	sourcePort int
	peerPort   int
	seq        uint32
	ack        uint32
}

// The first sequence number of a test flow's SYN.
const providerScratchTcpIsn uint32 = 1000

// A nat entry point that takes a pooled packet on success.
type providerScratchSend func(packet []byte) bool

// Sends packet and returns it to the pool on refusal.
func providerScratchSendOwned(t *testing.T, send providerScratchSend, packet []byte, what string) {
	t.Helper()
	if !send(packet) {
		connect.MessagePoolReturn(packet)
		t.Fatalf("the nat refused %s", what)
	}
}

// Offers packet to send and returns it to the pool on refusal. A test that
// offers more than a ledger admits uses this; a refusal is the outcome it
// asserts on, not a failure.
func providerScratchOffer(send providerScratchSend, packet []byte) bool {
	if send(packet) {
		return true
	}
	connect.MessagePoolReturn(packet)
	return false
}

// Opens a flow through send: SYN, the nat's SYN-ACK once its dial connected,
// and the ACK that establishes it.
func providerScratchTcpOpen(t *testing.T, send providerScratchSend, returns *providerScratchReturns, sourcePort int, peerPort int) *providerScratchTcpFlow {
	t.Helper()
	flow := providerScratchTcpSendSyn(t, send, sourcePort, peerPort)
	providerScratchTcpEstablish(t, send, returns, flow)
	return flow
}

// Sends a flow's SYN; the flow is the nat's once its SYN-ACK returns.
func providerScratchTcpSendSyn(t *testing.T, send providerScratchSend, sourcePort int, peerPort int) *providerScratchTcpFlow {
	t.Helper()
	providerScratchSendOwned(t, send, providerScratchTcp4Packet(sourcePort, peerPort, providerScratchTcpIsn, 0, providerScratchTcpSyn, nil), "a SYN")
	return &providerScratchTcpFlow{sourcePort: sourcePort, peerPort: peerPort, seq: providerScratchTcpIsn + 1}
}

// Reads the flow's SYN-ACK and sends the ACK that establishes it.
func providerScratchTcpEstablish(t *testing.T, send providerScratchSend, returns *providerScratchReturns, flow *providerScratchTcpFlow) {
	t.Helper()
	for {
		returned := returns.next(t, flow.sourcePort, "SYN-ACK")
		if returned.flags&providerScratchTcpRst != 0 {
			t.Fatalf("the nat reset flow %d", flow.sourcePort)
		}
		if returned.flags&(providerScratchTcpSyn|providerScratchTcpAck) == providerScratchTcpSyn|providerScratchTcpAck {
			flow.ack = returned.seq + 1
			break
		}
	}
	providerScratchSendOwned(t, send, providerScratchTcp4Packet(flow.sourcePort, flow.peerPort, flow.seq, flow.ack, providerScratchTcpAck, nil), "an ACK")
}

// Sends payload and reads its echo, acknowledging what returns.
func providerScratchTcpEcho(t *testing.T, send providerScratchSend, returns *providerScratchReturns, flow *providerScratchTcpFlow, payload []byte) {
	t.Helper()
	providerScratchSendOwned(t, send, providerScratchTcp4Packet(flow.sourcePort, flow.peerPort, flow.seq, flow.ack, providerScratchTcpAck|providerScratchTcpPsh, payload), "a data segment")
	flow.seq += uint32(len(payload))
	remaining := len(payload)
	for 0 < remaining {
		returned := returns.next(t, flow.sourcePort, "echo")
		if returned.flags&providerScratchTcpRst != 0 {
			t.Fatalf("the nat reset flow %d", flow.sourcePort)
		}
		if returned.payloadLength == 0 || returned.seq != flow.ack {
			continue
		}
		remaining -= returned.payloadLength
		flow.ack += uint32(returned.payloadLength)
		providerScratchSendOwned(t, send, providerScratchTcp4Packet(flow.sourcePort, flow.peerPort, flow.seq, flow.ack, providerScratchTcpAck, nil), "an ACK")
	}
}

// A dial seam that holds dials at a barrier: after the first passCount,
// which dial at once, each dial is announced on started and waits for release
// before it dials for real.
type providerScratchHeldDials struct {
	passCount int64
	dialCount atomic.Int64
	started   chan struct{}
	release   chan struct{}
	once      sync.Once
}

// depth bounds the held dials announced before the test reads them.
func newProviderScratchHeldDials(passCount int, depth int) *providerScratchHeldDials {
	return &providerScratchHeldDials{
		passCount: int64(passCount),
		started:   make(chan struct{}, depth),
		release:   make(chan struct{}),
	}
}

// The seam, for a nat's TCP and UDP dials.
func (self *providerScratchHeldDials) settings() *connect.DialContextSettings {
	dialer := &net.Dialer{}
	return &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			if self.passCount < self.dialCount.Add(1) {
				self.started <- struct{}{}
				select {
				case <-self.release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return dialer.DialContext(ctx, network, address)
		},
	}
}

// Releases every held dial, and lets later dials through; idempotent.
func (self *providerScratchHeldDials) open() {
	self.once.Do(func() { close(self.release) })
}

// A device that provides, built as the iOS packet tunnel builds it: the
// provider client's settings and budgets as newDeviceLocalProviderWithOverrides
// derives them, the device's provide shares applied for providing, and the
// exit nat and provider built by the device's own
// ensureRemoteUserNatProviderWithLock. The provider client has no carrier: a
// buffered in-memory route to each source stands in for one, and a drain
// returns what the provider sends, announcing each message on sent.
type providerScratchProvider struct {
	ios      *providerScratchIos
	device   *DeviceLocal
	client   *connect.Client
	provider *connect.RemoteUserNatProvider
	exitNat  *connect.LocalUserNat

	routes []connect.Route
	sent   chan struct{}
	wg     sync.WaitGroup

	// what the exit nat returns toward the sources, by device-side port, and
	// the source whose fence flow orders the test (providerScratchFirstPort)
	returns     *providerScratchReturns
	fenceSource connect.TransferPath

	// the frame receive passes, reused by the one test goroutine
	frame  protocol.Frame
	frames [1]*protocol.Frame
}

// portCount device-side ports from providerScratchFirstPort reach the test,
// the fence's included. With provide, the device provides at once.
func newProviderScratchProvider(t *testing.T, ios *providerScratchIos, portCount int, provide bool) *providerScratchProvider {
	t.Helper()
	settings := ios.settings
	providerSettings := newDeviceClientSettings(&settings.ClientSettings, "", nil)
	providerSend, providerReceive := configureDeviceLocalProviderMemory(providerSettings, ios.providerShare, ios.memory.provider)
	ios.memory.configureProviderHeadRecovery(providerSettings)
	providerSettings.Log = connect.NewNoopLogger()
	ctx, cancel := context.WithCancel(t.Context())
	client := connect.NewClient(ctx, connect.NewId(), connect.NewNoContractClientOob(), providerSettings)
	device := &DeviceLocal{
		ctx:            ctx,
		cancel:         cancel,
		settings:       settings,
		transferMemory: ios.memory,
		provider: &deviceLocalProvider{
			client:             client,
			resendQueueBudget:  providerSend,
			receiveQueueBudget: providerReceive,
		},
		clientId:                           client.ClientId(),
		log:                                connect.NewNoopLogger(),
		dnsMemoryTarget:                    connect.NewMemoryTarget(settings.MemoryTargetByteCount / 10),
		platformTransportBudget:            connect.NewPlatformTransportBudget(0, 0),
		providerPacketStatsChangeListeners: connect.NewCallbackList[PacketStatsChangeListener](),
	}
	device.applyProvideMemorySharesWithLock(false)
	self := &providerScratchProvider{
		ios:     ios,
		device:  device,
		client:  client,
		sent:    make(chan struct{}, 1024),
		returns: newProviderScratchReturns(providerScratchFirstPort, portCount, 128),
	}
	t.Cleanup(func() {
		device.stateLock.Lock()
		device.closed = true
		device.provideMode = ProvideModeNone
		device.closeRemoteUserNatProviderWithLock()
		device.stateLock.Unlock()
		cancel()
		device.waitLifecycleWorkers()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), providerScratchBarrierTimeout)
		defer closeCancel()
		_ = client.CloseAndWait(closeCtx)
		self.wg.Wait()
		drainProviderLoadRoutes(self.routes...)
	})
	if provide {
		self.provide(t)
	}
	return self
}

// Turns providing on as SetProvideMode does: the provide shares, then the
// exit nat and provider graph.
func (self *providerScratchProvider) provide(t *testing.T) {
	t.Helper()
	device := self.device
	device.stateLock.Lock()
	device.provideMode = ProvideModePublic
	device.applyProvideMemorySharesWithLock(true)
	err := device.ensureRemoteUserNatProviderWithLock()
	self.provider = device.remoteUserNatProvider
	self.exitNat = device.remoteUserNatProviderLocalUserNat
	device.stateLock.Unlock()
	if err != nil || self.provider == nil || self.exitNat == nil {
		t.Fatalf("the device did not build its provider graph: %v", err)
	}
	// The exit nat hands its data to batch callbacks and its synthesized
	// controls (a SYN-ACK, a pure ACK) to packet callbacks; the provider's
	// callbacks see each as before.
	self.exitNat.AddReceivePacketsCallback(func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packets [][]byte) {
		for _, packet := range packets {
			self.returns.receive(packet)
		}
	})
	self.exitNat.AddReceivePacketCallback(func(source connect.TransferPath, provideMode protocol.ProvideMode, ipPath *connect.IpPath, packet []byte) {
		self.returns.receive(packet)
	})
}

// Turns providing off as SetProvideMode does, and joins the graph's close.
func (self *providerScratchProvider) stopProviding(t *testing.T) {
	t.Helper()
	device := self.device
	device.stateLock.Lock()
	device.provideMode = ProvideModeNone
	device.closeRemoteUserNatProviderWithLock()
	device.applyProvideMemorySharesWithLock(false)
	device.stateLock.Unlock()
	device.waitLifecycleWorkers()
	self.provider = nil
	self.exitNat = nil
}

// Returns once every packet the provider handed its exit nat before it has
// been admitted or refused (providerScratchFirstPort). The provider hands a
// packet to its exit nat's queue without waiting (connect
// RemoteUserNatProvider.clientReceiveAdmitted), so a test sends at most
// providerScratchFenceEvery packets between fences, within the bounded
// nat's 16 queue slots, and none is dropped for a full queue.
func (self *providerScratchProvider) fence(t *testing.T) {
	t.Helper()
	if self.fenceSource == (connect.TransferPath{}) {
		self.fenceSource = self.addSource(t)
	}
	self.receive(self.fenceSource, providerScratchFencePacket())
	self.checkNoneLost(t)
	providerScratchAwaitFence(t, self.returns)
}

// Fails if a packet of the test, a fence's included, found the exit nat's
// queue full. receive tells no loss, a flow whose ACK is lost goes unnoticed,
// and a lost fence would only time out. The provider counts every packet its
// exit nat refused (connect ProviderCongestionDrops.IngressNatPacketCount),
// also one the nat's memory ledger had no room for, which a test that offers
// more than the ledger admits expects; the nat counts those itself.
func (self *providerScratchProvider) checkNoneLost(t *testing.T) {
	t.Helper()
	refused := self.provider.CongestionDropStats().IngressNatPacketCount
	ledgerRefused := int64(self.exitNat.FlowStats().PacketLedgerRefusalCount)
	if ledgerRefused < refused {
		t.Fatalf("the exit nat's full queue dropped %d of the test's packets; a test sends at most %d between fences", refused-ledgerRefused, providerScratchFenceEvery)
	}
}

const providerScratchFenceEvery = 8

// The provider's entry point for one source, as a providerScratchSend.
func (self *providerScratchProvider) sendFrom(source connect.TransferPath) providerScratchSend {
	return func(packet []byte) bool {
		return self.receive(source, packet)
	}
}

// A source the provider serves: a no-contract peer with a route that the
// drain empties. Returns the source path the provider receives from.
func (self *providerScratchProvider) addSource(t *testing.T) connect.TransferPath {
	t.Helper()
	sourceId := connect.NewId()
	route := make(connect.Route, 64)
	self.routes = append(self.routes, route)
	transport := connect.NewSendClientTransport(connect.DestinationId(sourceId))
	self.client.RouteManager().UpdateTransport(transport, []connect.Route{route})
	self.client.ContractManager().AddNoContractPeer(sourceId)
	ctx := self.device.ctx
	self.wg.Add(1)
	go func() {
		defer self.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case message := <-route:
				connect.MessagePoolReturn(message)
				select {
				case self.sent <- struct{}{}:
				default:
				}
			}
		}
	}()
	return connect.SourceId(sourceId)
}

// The provider's entry point for a raw IpPacketToProvider frame from source,
// as the provider client's receive dispatch calls it, with a Peer of no
// reliable delivery (the ordinary path every UDP frame takes). ClientReceive
// borrows the frame; this returns the packet after the call. The one frame
// is reused, so the test allocates nothing per call: the transfer layer owns
// the decoded frames the dispatch passes.
func (self *providerScratchProvider) receive(source connect.TransferPath, packet []byte) bool {
	self.frame.MessageType = protocol.MessageType_IpIpPacketToProvider
	self.frame.MessageBytes = packet
	self.frame.Raw = true
	self.frames[0] = &self.frame
	self.provider.ClientReceive(source, self.frames[:], connect.Peer{ProvideMode: providerScratchProvideMode})
	self.frame.MessageBytes = nil
	connect.MessagePoolReturn(packet)
	return true
}
