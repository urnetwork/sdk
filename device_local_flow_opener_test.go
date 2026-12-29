package sdk

// Tests of the flow opener rate (device_local_flow_opener.go): the startup
// flood at the device's packet entry, the packets of admitted flows, a
// retried SYN, a steady page load, every route, and the constructor's wiring.
// Each runs in a synctest bubble: the bucket refills with the bubble's clock,
// which moves only when every goroutine of the bubble waits, so each test
// places its packets at exact times.

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"net/netip"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// The kinds of packet the tests send.
type flowOpenerTestKind int

const (
	flowOpenerTestTcpSyn flowOpenerTestKind = iota
	flowOpenerTestTcpAck
	flowOpenerTestQuicInitial
	flowOpenerTestUdpData
	flowOpenerTestDnsQuestion
)

// One packet of flow `flowIndex` of `kind`. Each flow index has its own source
// port and destination (198.51.100.0/24 and 203.0.113.0/24, RFC 5737), so
// distinct indexes are distinct flows. A DNS question goes to a resolver in
// 192.0.2.0/24 with query id `queryId`.
func flowOpenerTestPacket(t testing.TB, kind flowOpenerTestKind, flowIndex int, queryId uint16) []byte {
	t.Helper()
	source := netip.AddrFrom4([4]byte{198, 51, 100, byte(1 + flowIndex%250)})
	destination := netip.AddrFrom4([4]byte{203, 0, 113, byte(1 + (flowIndex/250)%250)})
	sourcePort := layers.TCPPort(10000 + flowIndex)
	ip := &layers.IPv4{
		Version: 4,
		TTL:     64,
		SrcIP:   source.AsSlice(),
		DstIP:   destination.AsSlice(),
	}
	var transport gopacket.SerializableLayer
	var payload []byte
	switch kind {
	case flowOpenerTestTcpSyn, flowOpenerTestTcpAck:
		ip.Protocol = layers.IPProtocolTCP
		tcp := &layers.TCP{
			SrcPort: sourcePort,
			DstPort: 443,
			SYN:     kind == flowOpenerTestTcpSyn,
			ACK:     kind == flowOpenerTestTcpAck,
			Seq:     1,
			Window:  65535,
		}
		if err := tcp.SetNetworkLayerForChecksum(ip); err != nil {
			t.Fatal(err)
		}
		transport = tcp
	case flowOpenerTestQuicInitial, flowOpenerTestUdpData:
		ip.Protocol = layers.IPProtocolUDP
		udp := &layers.UDP{SrcPort: layers.UDPPort(sourcePort), DstPort: 443}
		if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
			t.Fatal(err)
		}
		transport = udp
		payload = make([]byte, 64)
		if kind == flowOpenerTestQuicInitial {
			// a QUIC v1 long header Initial
			payload[0] = 0xc0
			binary.BigEndian.PutUint32(payload[1:5], 1)
		} else {
			// a short header
			payload[0] = 0x40
		}
	case flowOpenerTestDnsQuestion:
		ip.DstIP = netip.AddrFrom4([4]byte{192, 0, 2, 53}).AsSlice()
		ip.Protocol = layers.IPProtocolUDP
		udp := &layers.UDP{SrcPort: layers.UDPPort(sourcePort), DstPort: 53}
		if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
			t.Fatal(err)
		}
		transport = udp
		payload = make([]byte, 12+16)
		binary.BigEndian.PutUint16(payload[0:2], queryId)
		// recursion desired, one question
		binary.BigEndian.PutUint16(payload[2:4], 0x0100)
		binary.BigEndian.PutUint16(payload[4:6], 1)
		copy(payload[12:], []byte("\x07example\x03com\x00\x00\x01\x00\x01"))
	}
	buffer := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(
		buffer,
		gopacket.SerializeOptions{ComputeChecksums: true, FixLengths: true},
		ip, transport, gopacket.Payload(payload),
	); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), buffer.Bytes()...)
}

// flowOpenerTestRoute is a route that records each packet that reaches it,
// with the bubble's time, and forwards the batch to `next` when set, or
// returns it to the pool. Every packet sent in these tests is its flow's
// only opener or a packet of a flow the test names, so the openers that reach
// the route are the packets the test counts by kind.
type flowOpenerTestRoute struct {
	next connect.UserNatNativeBatchClient

	stateLock   sync.Mutex
	arrivals    []flowOpenerTestArrival
	packetCount int
}

type flowOpenerTestArrival struct {
	time   time.Time
	opener bool
}

func (self *flowOpenerTestRoute) record(packets [][]byte) {
	now := time.Now()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, packet := range packets {
		self.packetCount += 1
		self.arrivals = append(self.arrivals, flowOpenerTestArrival{
			time:   now,
			opener: flowOpenerTestIsOpener(packet),
		})
	}
}

// A TCP SYN or a UDP datagram, as the tests send them: a flow's first packet
// unless the test sends a flow's later packets on purpose.
func flowOpenerTestIsOpener(packet []byte) bool {
	_, candidate := flowOpenerKeyOf(flowOpenerTestSeed, packet)
	return candidate
}

func (self *flowOpenerTestRoute) openerTimes() []time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	var times []time.Time
	for _, arrival := range self.arrivals {
		if arrival.opener {
			times = append(times, arrival.time)
		}
	}
	return times
}

func (self *flowOpenerTestRoute) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.packetCount
}

func (self *flowOpenerTestRoute) SendNativePacketBatch(source connect.TransferPath, provideMode protocol.ProvideMode, packets [][]byte, timeout time.Duration) int {
	self.record(packets)
	if self.next != nil {
		return self.next.SendNativePacketBatch(source, provideMode, packets, timeout)
	}
	for _, packet := range packets {
		connect.MessagePoolReturn(packet)
	}
	return len(packets)
}

func (self *flowOpenerTestRoute) SendPacket(source connect.TransferPath, provideMode protocol.ProvideMode, packet []byte, timeout time.Duration) bool {
	self.record([][]byte{packet})
	if self.next != nil {
		return self.next.SendPacket(source, provideMode, packet, timeout)
	}
	connect.MessagePoolReturn(packet)
	return true
}

func (self *flowOpenerTestRoute) Close() {
	if self.next != nil {
		self.next.Close()
	}
}

func (self *flowOpenerTestRoute) Shuffle() {}

func (self *flowOpenerTestRoute) SecurityPolicyStats(reset bool) connect.SecurityPolicyStats {
	return connect.SecurityPolicyStats{}
}

func (self *flowOpenerTestRoute) SetLocalSecurityBypass(bool) {}

// The tests' own seed for reading packets; flowOpenerKeyOf's candidate
// answer does not depend on it.
var flowOpenerTestSeed = maphash.MakeSeed()

// A device of the iOS packet tunnel's settings, its 32-MiB target and 32-MiB
// soft limit (32/32), whose packet entry sends to `route`, with its flow
// opener rate built as the constructor builds it (newFlowOpenerLimiter of the
// settings and the target), within the caller's bubble. `limit` false leaves
// the device without it.
func newFlowOpenerTestDevice(route connect.UserNatClient, limit bool) *DeviceLocal {
	device := newPacketBatchTestDevice(route)
	device.settings = defaultDeviceLocalSettingsForPlatformPolicy("ios", false)
	if limit {
		device.flowOpenerLimiter = newFlowOpenerLimiter(device.settings.flowOpenerRate, device.settings.MemoryTargetByteCount)
	}
	return device
}

// The process's heap objects and goroutine stacks after a collection: what
// the flood retains.
func flowOpenerTestRetainedByteCount() uint64 {
	runtime.GC()
	runtime.GC()
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
	}
	metrics.Read(samples)
	return samples[0].Value.Uint64() + samples[1].Value.Uint64()
}

// The startup flood (root cause). On the iOS packet tunnel's start the OS
// handed the device every flow and DNS question it held, hundreds within
// 0.3 s, and each set up work no ledger held until iOS killed the extension at
// 50 MB. Here the flood is the host harness's 2x flood, 600 TCP SYNs, 200 QUIC
// Initials and 600 DNS questions, each its own flow, sent through
// SendPacketBatch in full batches every 10 ms for 0.3 s, into the window's
// real multi client before its window has a provider, as at the start.
//
// The openers that reach the route stay within the bucket and the rate: in
// every window of time from the first, at most the burst plus the rate times
// its length. And what the flood retains, heap objects and goroutine stacks
// after a collection, stays within a sixteenth of the target, the memory of
// the burst (flowOpenerRateSettings.BurstByteCount). Without the rate every
// opener reaches the multi client, which sets up a flow generation for each.
func TestDeviceLocalStartupFlowOpenerFloodIsAdmittedAtTheTargetRate(t *testing.T) {
	// the retained memory is the process's
	if runIsolatedLoadTest(t) {
		return
	}
	settings := defaultDeviceLocalSettingsForPlatformPolicy("ios", false)
	debug.SetMemoryLimit(int64(settings.RuntimeSoftLimitByteCount))
	// the message pools start their process-long stats worker on first use,
	// which must not be the bubble's
	connect.MessagePoolReturn(connect.MessagePoolCopy([]byte{0}))

	const (
		tcpCount      = 600
		quicCount     = 200
		dnsCount      = 600
		floodDuration = 300 * time.Millisecond
		batchInterval = 10 * time.Millisecond
	)
	var packets [][]byte
	for i := range tcpCount {
		packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, i, 0))
	}
	for i := range quicCount {
		packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestQuicInitial, tcpCount+i, 0))
	}
	for i := range dnsCount {
		packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, tcpCount+quicCount+i, uint16(i)))
	}
	// interleaved, as apps retry at once
	interleaved := make([][]byte, 0, len(packets))
	for i := range tcpCount {
		interleaved = append(interleaved, packets[i])
		if i < quicCount {
			interleaved = append(interleaved, packets[tcpCount+i])
		}
		interleaved = append(interleaved, packets[tcpCount+quicCount+i])
	}
	batchCount := int(floodDuration / batchInterval)
	batchSize := (len(interleaved) + batchCount - 1) / batchCount
	if devicePacketBatchMaxPacketCount < batchSize {
		t.Fatalf("flood batches of %d packets exceed the bridge's %d", batchSize, devicePacketBatchMaxPacketCount)
	}
	var encodedBatches [][]byte
	for start := 0; start < len(interleaved); start += batchSize {
		encodedBatches = append(encodedBatches, packetBatchTestEncode(interleaved[start:min(start+batchSize, len(interleaved))]))
	}

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		multiSettings := connect.DefaultMultiClientSettings()
		multiSettings.Log = connect.NewNoopLogger()
		multiSettings.ProviderProbe = false
		multiSettings.SecurityPolicyGenerator = func(context.Context, *connect.SecurityPolicyStatsCollector) connect.SecurityPolicy {
			return connect.DisableSecurityPolicy()
		}
		// no provider yet, as at the tunnel's start
		remote := connect.NewRemoteUserNatMultiClient(ctx, &testingDnsOwnerGenerator{}, nil, protocol.ProvideMode_Network, multiSettings)
		route := &flowOpenerTestRoute{next: remote}
		device := newFlowOpenerTestDevice(route, true)
		device.ctx, device.cancel, device.log = ctx, cancel, connect.NewNoopLogger()
		limiter := device.flowOpenerLimiter
		if limiter == nil || limiter.rate() != 128 || limiter.burst() != 128 {
			t.Fatalf("the flow opener rate at 32 MiB is %d a second with a bucket of %d, want 128 and 128", limiter.rate(), limiter.burst())
		}
		synctest.Wait()
		baseline := flowOpenerTestRetainedByteCount()

		start := time.Now()
		for _, encodedBatch := range encodedBatches {
			device.SendPacketBatch(encodedBatch)
			time.Sleep(batchInterval)
		}
		synctest.Wait()
		retained := int64(flowOpenerTestRetainedByteCount()) - int64(baseline)

		// every window [start, start+d] admits at most burst + rate*d
		openerTimes := route.openerTimes()
		for i, openerTime := range openerTimes {
			elapsed := openerTime.Sub(start)
			allowed := limiter.burst() + int64(elapsed*time.Duration(limiter.rate())/time.Second)
			if allowed < int64(i+1) {
				t.Errorf("%d openers reached the route %v into the flood, the rate allows %d", i+1, elapsed, allowed)
				break
			}
		}
		retainedLimit := settings.MemoryTargetByteCount / 16
		t.Logf("flood: %d openers sent, %d reached the route in %v, %d dropped; retained %.2f MiB (limit %.2f MiB)",
			len(interleaved), len(openerTimes), floodDuration, len(interleaved)-len(openerTimes),
			float64(retained)/(1024*1024), float64(retainedLimit)/(1024*1024))
		if retainedLimit < retained {
			t.Errorf("the flood retained %d bytes of heap and stacks, over a sixteenth of the target, %d", retained, retainedLimit)
		}

		cancel()
		joinCtx, joinCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer joinCancel()
		if err := remote.CloseAndWait(joinCtx); err != nil {
			t.Errorf("the multi client did not join: %v", err)
		}
	})
}

// Sends `packets`, each a pooled copy, through the device's batch entry, and
// returns how many the route accepted.
func flowOpenerTestSend(device *DeviceLocal, packets ...[]byte) int {
	return int(device.SendPacketBatch(packetBatchTestEncode(packets)))
}

// Empties the bucket with `count` openers of flows from `firstFlowIndex` on,
// sent at once, and returns how many the route took.
func flowOpenerTestDrain(t *testing.T, device *DeviceLocal, firstFlowIndex int, count int) int {
	t.Helper()
	sentCount := 0
	for start := 0; start < count; start += devicePacketBatchMaxPacketCount {
		var packets [][]byte
		for i := start; i < min(count, start+devicePacketBatchMaxPacketCount); i++ {
			packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, firstFlowIndex+i, 0))
		}
		sentCount += flowOpenerTestSend(device, packets...)
	}
	return sentCount
}

// The packets of an admitted flow pass while the bucket is empty: a TCP
// flow's acknowledgements and its retransmitted SYN, a QUIC flow's second
// Initial and its short header packets, a UDP flow's datagrams, and a DNS
// question's retransmit (the same query id on the same port). A TCP packet
// without a SYN of a flow the device never admitted is no opener either. A new
// flow's opener, and a new question on an admitted DNS flow's port, are
// dropped. A UDP flow in use is remembered past the flow idle timeout; a flow
// idle for twice the timeout is forgotten, and its next packet is an opener.
func TestDeviceLocalFlowOpenerAdmittedFlowsPacketsPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		route := &flowOpenerTestRoute{}
		device := newFlowOpenerTestDevice(route, true)
		limiter := device.flowOpenerLimiter
		const (
			tcpFlow  = 1
			quicFlow = 2
			udpFlow  = 3
			dnsFlow  = 4
			newFlow  = 5
		)
		admitted := flowOpenerTestSend(device,
			flowOpenerTestPacket(t, flowOpenerTestTcpSyn, tcpFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestQuicInitial, quicFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestUdpData, udpFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, dnsFlow, 7),
		)
		if admitted != 4 {
			t.Fatalf("a full bucket admitted %d of 4 openers", admitted)
		}
		if drained := flowOpenerTestDrain(t, device, 1000, int(limiter.burst())); drained != int(limiter.burst())-4 {
			t.Fatalf("draining the bucket admitted %d openers, want %d", drained, limiter.burst()-4)
		}
		if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, newFlow, 0)) != 0 {
			t.Fatal("an empty bucket admitted a new flow's SYN")
		}

		// the bucket is empty, and no time passes
		admittedPackets := [][]byte{
			flowOpenerTestPacket(t, flowOpenerTestTcpAck, tcpFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestTcpSyn, tcpFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestTcpAck, tcpFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestQuicInitial, quicFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestUdpData, quicFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestUdpData, udpFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestUdpData, udpFlow, 0),
			flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, dnsFlow, 7),
			flowOpenerTestPacket(t, flowOpenerTestTcpAck, newFlow, 0),
		}
		if sent := flowOpenerTestSend(device, admittedPackets...); sent != len(admittedPackets) {
			t.Errorf("an empty bucket passed %d of %d packets of admitted flows", sent, len(admittedPackets))
		}
		if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, dnsFlow, 8)) != 0 {
			t.Error("an empty bucket admitted a new question on an admitted question's port")
		}
		if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestQuicInitial, newFlow+1, 0)) != 0 {
			t.Error("an empty bucket admitted a new QUIC flow's Initial")
		}

		// the UDP flow sends every minute for 12 minutes, more than twice the
		// flow idle timeout; before each send the bucket is emptied again
		idleTimeout := device.settings.flowOpenerRate.FlowIdleTimeout
		drainFlowIndex := 2000
		for elapsed := time.Minute; elapsed <= 2*idleTimeout+2*time.Minute; elapsed += time.Minute {
			time.Sleep(time.Minute)
			flowOpenerTestDrain(t, device, drainFlowIndex, int(limiter.burst()))
			drainFlowIndex += int(limiter.burst())
			if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestUdpData, udpFlow, 0)) != 1 {
				t.Fatalf("a UDP flow in use was limited %v after it was admitted", elapsed)
			}
		}
		// the TCP flow has been idle since, more than twice the timeout:
		// forgotten, its SYN is an opener of a new flow
		if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, tcpFlow, 0)) != 0 {
			t.Error("a flow idle for twice the flow idle timeout was still remembered")
		}
		if admittedCount, droppedCount := limiter.stats(); droppedCount == 0 || admittedCount == 0 {
			t.Errorf("the limiter counted %d admitted and %d dropped openers", admittedCount, droppedCount)
		}
	})
}

// A SYN dropped over the rate is admitted when its sender retries after the
// bucket refills: one token is back 1/rate after the bucket emptied (7.8125
// ms at 128 a second), and not before. A TCP client retries its SYN after
// about a second, when the whole bucket is back; a startup flood's openers
// all retried at once are admitted a bucket at a time.
func TestDeviceLocalFlowOpenerRetriedSynIsAdmittedOnceTokensRefill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		route := &flowOpenerTestRoute{}
		device := newFlowOpenerTestDevice(route, true)
		limiter := device.flowOpenerLimiter
		burst := int(limiter.burst())
		tokenInterval := time.Second / time.Duration(limiter.rate())
		if tokenInterval != 7812500*time.Nanosecond {
			t.Fatalf("one token refills in %v at 32 MiB, want 7.8125ms", tokenInterval)
		}
		flowOpenerTestDrain(t, device, 1000, burst)
		const retriedFlow = 1
		syn := func() int {
			return flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, retriedFlow, 0))
		}
		if syn() != 0 {
			t.Fatal("an empty bucket admitted a SYN")
		}
		time.Sleep(tokenInterval - time.Nanosecond)
		if syn() != 0 {
			t.Fatal("a SYN was admitted before a token refilled")
		}
		time.Sleep(time.Nanosecond)
		if syn() != 1 {
			t.Fatal("a retried SYN was not admitted once a token refilled")
		}
		// its next retransmit is a packet of an admitted flow
		if syn() != 1 {
			t.Fatal("the admitted flow's retransmitted SYN was limited")
		}

		// after a second's rest, a flood of four buckets, retried at once a
		// second later (the SYN retransmission timeout), then two and four
		// seconds after that: each wave admits a full bucket, and the waves
		// admit every flow
		time.Sleep(time.Second)
		const floodFlow = 5000
		floodCount := 4 * burst
		waveAdmitted := []int{}
		admittedFlows := map[int]bool{}
		for _, wait := range []time.Duration{0, time.Second, 2 * time.Second, 4 * time.Second} {
			time.Sleep(wait)
			admitted := 0
			for i := range floodCount {
				if admittedFlows[i] {
					continue
				}
				if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, floodFlow+i, 0)) == 1 {
					admittedFlows[i] = true
					admitted += 1
				}
			}
			waveAdmitted = append(waveAdmitted, admitted)
		}
		for wave, admitted := range waveAdmitted {
			if admitted != burst {
				t.Errorf("retry wave %d admitted %d openers, want the bucket, %d (waves %v)", wave, admitted, burst, waveAdmitted)
			}
		}
		if len(admittedFlows) != floodCount {
			t.Errorf("the retry waves admitted %d of %d flows", len(admittedFlows), floodCount)
		}
	})
}

// A page load at steady state is not delayed. The device has carried a
// browsing session's flows for a minute, and each page load opens its
// connections and asks its names' A, AAAA and HTTPS questions over 500 ms.
// A page of 50 openers and one of 100, each after a second's rest (the
// bucket's refill time, burst / rate), and then a page of 100 openers every
// second for ten seconds, reach the route at the time they are sent: no
// opener is dropped, so none waits for its sender's retry. The bound is the
// burst: a page of 128 openers or fewer after a second's rest is admitted at
// once, and past it only the openers over the burst plus the rate wait, each
// for its sender's retry: a page of 200 openers over 500 ms admits 185, the
// burst and the rate's 450 ms to its last batch, and drops 15.
func TestDeviceLocalFlowOpenerSteadyPageLoadIsNotDelayed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		route := &flowOpenerTestRoute{}
		device := newFlowOpenerTestDevice(route, true)
		flowIndex := 0
		// the session's flows, each sending a packet a second for a minute
		const sessionFlowCount = 20
		sessionFirstFlow := flowIndex
		for i := range sessionFlowCount {
			flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestQuicInitial, sessionFirstFlow+i, 0))
		}
		flowIndex += sessionFlowCount
		for range 60 {
			time.Sleep(time.Second)
			for i := range sessionFlowCount {
				if flowOpenerTestSend(device, flowOpenerTestPacket(t, flowOpenerTestUdpData, sessionFirstFlow+i, 0)) != 1 {
					t.Fatal("a session flow's packet was limited")
				}
			}
		}

		// one page load of `openerCount` openers over 500 ms, in 10 batches:
		// a third connections (TCP and QUIC), two thirds DNS questions.
		// Returns the openers dropped.
		pageLoad := func(openerCount int) int {
			droppedCount := 0
			const batchCount = 10
			for batch := range batchCount {
				var packets [][]byte
				for i := batch * openerCount / batchCount; i < (batch+1)*openerCount/batchCount; i++ {
					switch {
					case i%6 == 0:
						packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestQuicInitial, flowIndex, 0))
					case i%3 == 0:
						packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, flowIndex, 0))
					default:
						packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, flowIndex, uint16(i)))
					}
					flowIndex += 1
				}
				before := route.count()
				sent := flowOpenerTestSend(device, packets...)
				if route.count()-before != sent {
					t.Fatalf("the route counted %d packets of %d sent", route.count()-before, sent)
				}
				droppedCount += len(packets) - sent
				time.Sleep(500 * time.Millisecond / batchCount)
			}
			return droppedCount
		}

		time.Sleep(time.Second)
		if dropped := pageLoad(50); dropped != 0 {
			t.Errorf("a page load of 50 openers at steady state dropped %d", dropped)
		}
		time.Sleep(time.Second)
		if dropped := pageLoad(100); dropped != 0 {
			t.Errorf("a page load of 100 openers at steady state dropped %d", dropped)
		}
		for load := range 10 {
			time.Sleep(time.Second - 500*time.Millisecond)
			if dropped := pageLoad(100); dropped != 0 {
				t.Errorf("page load %d of 100 openers a second dropped %d", load, dropped)
			}
		}
		// past the burst: the openers over burst + rate * 450 ms wait for a
		// retry
		time.Sleep(time.Second)
		if dropped := pageLoad(200); dropped != 15 {
			t.Errorf("a page load of 200 openers over 500 ms dropped %d, want 15", dropped)
		}
	})
}

// The local route counts. A flood of 600 TCP SYNs and 600 UDP flows' first
// datagrams sent at once to a device that routes locally reaches the real
// local nat a bucket at a time: its sequences, and their upstream dials, are
// what the flood would set up.
func TestDeviceLocalFlowOpenerCountsTheLocalRoute(t *testing.T) {
	connect.MessagePoolReturn(connect.MessagePoolCopy([]byte{0}))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		upstreams := newMemoryBoundIosNatUpstreams()
		dialContextSettings := &connect.DialContextSettings{DialContext: upstreams.dial}
		natSettings := connect.DefaultLocalUserNatSettings()
		natSettings.Log = connect.NewNoopLogger()
		natSettings.UdpBufferSettings.DialContextSettings = dialContextSettings
		natSettings.TcpBufferSettings.DialContextSettings = dialContextSettings
		nat, err := connect.TryNewLocalUserNat(ctx, "local", natSettings)
		if err != nil {
			t.Fatal(err)
		}
		device := newFlowOpenerTestDevice(nil, true)
		device.sendRoute.Store(&deviceLocalSendRoute{routeLocal: true, provider: &deviceLocalProvider{localUserNat: nat}})
		limiter := device.flowOpenerLimiter

		const flowCount = 600
		var packets [][]byte
		for i := range flowCount {
			packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, i, 0))
			packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestUdpData, flowCount+i, 0))
		}
		for start := 0; start < len(packets); start += devicePacketBatchMaxPacketCount {
			flowOpenerTestSend(device, packets[start:min(len(packets), start+devicePacketBatchMaxPacketCount)]...)
		}
		synctest.Wait()
		if sent := device.localFallbackEgressPacketCount.Load(); sent != limiter.burst() {
			t.Errorf("the local route took %d of %d openers sent at once, want the bucket, %d", sent, len(packets), limiter.burst())
		}
		openCount, _, _, _ := upstreams.counts()
		t.Logf("local route: %d openers sent, %d taken, %d upstreams open", len(packets), device.localFallbackEgressPacketCount.Load(), openCount)
		if int64(openCount) > limiter.burst() {
			t.Errorf("the local nat opened %d upstreams for a bucket of %d", openCount, limiter.burst())
		}

		cancel()
		joinCtx, joinCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer joinCancel()
		if err := nat.CloseAndWait(joinCtx); err != nil {
			t.Errorf("the local nat did not join: %v", err)
		}
	})
}

// The device of the flow opener tests with a real upgrade mux in front of the
// window's multi client, which has no provider. The bucket's refill is held
// (its refill time an hour ahead), so only the bucket's tokens are spent.
func newFlowOpenerTestMuxDevice(t *testing.T, muxSettings *connect.UpgradeMuxSettings, answer func()) *DeviceLocal {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	multiSettings := connect.DefaultMultiClientSettings()
	multiSettings.Log = connect.NewNoopLogger()
	multiSettings.ProviderProbe = false
	multiSettings.SecurityPolicyGenerator = func(context.Context, *connect.SecurityPolicyStatsCollector) connect.SecurityPolicy {
		return connect.DisableSecurityPolicy()
	}
	remote := connect.NewRemoteUserNatMultiClient(ctx, &testingDnsOwnerGenerator{}, nil, protocol.ProvideMode_Network, multiSettings)
	t.Cleanup(func() {
		joinCtx, joinCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer joinCancel()
		if err := remote.CloseAndWait(joinCtx); err != nil {
			t.Errorf("the multi client did not join: %v", err)
		}
	})
	device := newFlowOpenerTestDevice(remote, true)
	device.ctx, device.cancel, device.log = ctx, cancel, connect.NewNoopLogger()
	mux, err := connect.NewUpgradeMux(ctx, connect.SourceId(device.clientId), protocol.ProvideMode_Network,
		device.settings.SendTimeout,
		func(source connect.TransferPath, mode protocol.ProvideMode, path *connect.IpPath, packet []byte) {
			answer()
		}, muxSettings, device.log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mux.Close)
	mux.SetUpstreamBatchClient(remote)
	device.sendRoute.Store(&deviceLocalSendRoute{remoteUserNatClient: remote, upgradeMux: mux})
	func() {
		device.flowOpenerLimiter.stateLock.Lock()
		defer device.flowOpenerLimiter.stateLock.Unlock()
		device.flowOpenerLimiter.refillTime = time.Now().Add(time.Hour)
	}()
	return device
}

// Root cause: each DNS question the upgrade mux answers took a token of the
// flow opener rate, so a page of 250 names, asked three ways each, spent the
// bucket on its questions; the rest of them were dropped to their client's
// retry, and so were the page's own connections. The mux bounds its questions
// itself. Pinned: of 300 questions sent at once, each from its own port, the
// mux answers every one, and the bucket is still whole for the page's
// connections.
//
// The mux runs gvisor's stack, whose goroutines park outside synctest's view,
// so this test runs on real time with the bucket's refill held. The mux
// answers resolver.arpa inline (RFC 9462), so every answer has arrived when
// the sends return.
func TestDeviceLocalFlowOpenerLeavesDnsQuestionsToTheUpgradeMux(t *testing.T) {
	const questionCount = 300
	var answerCount atomic.Int64
	device := newFlowOpenerTestMuxDevice(t, testingDnsOwnerSettings(), func() { answerCount.Add(1) })
	limiter := device.flowOpenerLimiter
	flowOpenerTestSendResolverArpaQuestions(t, device, questionCount)
	if answered := answerCount.Load(); answered != questionCount {
		t.Errorf("the upgrade mux answered %d of %d questions sent at once", answered, questionCount)
	}
	// the single packet entry follows the same rule
	question := flowOpenerTestResolverArpaQuestion(t, questionCount)
	if !device.SendPacket(question, int32(len(question))) {
		t.Error("a question on the single packet entry was refused")
	}
	if admittedCount, droppedCount := limiter.stats(); admittedCount != 0 || droppedCount != 0 {
		t.Errorf("the questions took %d tokens and %d were dropped, want none", admittedCount, droppedCount)
	}
	// the page's connections still have the whole bucket, and no more
	flowOpenerTestDrain(t, device, 0, int(limiter.burst())+10)
	if admittedCount, droppedCount := limiter.stats(); admittedCount != limiter.burst() || droppedCount != 10 {
		t.Errorf("after the questions %d connections were admitted and %d dropped, want %d and 10", admittedCount, droppedCount, limiter.burst())
	}
}

// A mux that does not answer DNS passes a question on, and it opens a flow of
// its own upstream: of 300 sent at once the bucket's take tokens and the rest
// are dropped, as for any opener.
func TestDeviceLocalFlowOpenerCountsDnsQuestionsAMuxPassesOn(t *testing.T) {
	const questionCount = 300
	muxSettings := testingDnsOwnerSettings()
	muxSettings.Dns = nil
	device := newFlowOpenerTestMuxDevice(t, muxSettings, func() {})
	limiter := device.flowOpenerLimiter
	flowOpenerTestSendResolverArpaQuestions(t, device, questionCount)
	if admittedCount, droppedCount := limiter.stats(); admittedCount != limiter.burst() || droppedCount != questionCount-limiter.burst() {
		t.Errorf("the limiter admitted %d and dropped %d questions it passes on, want %d and %d", admittedCount, droppedCount, limiter.burst(), questionCount-limiter.burst())
	}
}

// Sends `count` questions, each from its own port, in full batches.
func flowOpenerTestSendResolverArpaQuestions(t *testing.T, device *DeviceLocal, count int) {
	t.Helper()
	var packets [][]byte
	for i := range count {
		packets = append(packets, flowOpenerTestResolverArpaQuestion(t, i))
	}
	for start := 0; start < len(packets); start += devicePacketBatchMaxPacketCount {
		flowOpenerTestSend(device, packets[start:min(len(packets), start+devicePacketBatchMaxPacketCount)]...)
	}
}

// The startup flood (TestDeviceLocalStartupFlowOpenerFloodIsAdmittedAtTheTargetRate)
// into a device whose upgrade mux answers DNS: its 600 questions take no
// token, each for its own name, and none is answered, as at a start with no
// provider. The mux's own bounds, its pipelines, request slots and waiting
// questions, hold what they set up: with the burst of connections, whose own
// memory is a sixteenth of the target, the flood retains no more than an
// eighth, 4 MiB. It took 2.6 to 3.4 MiB in 71 runs, most of it goroutine
// stacks, whose size varies with where each was collected. The race detector
// adds its own bytes to each allocation, so the bytes are not checked with it.
func TestDeviceLocalStartupDnsFloodIsBoundedByTheUpgradeMux(t *testing.T) {
	// the retained memory is the process's
	if runIsolatedLoadTest(t) {
		return
	}
	const tcpCount = 600
	const quicCount = 200
	const dnsCount = 600
	settings := defaultDeviceLocalSettingsForPlatformPolicy("ios", false)
	debug.SetMemoryLimit(int64(settings.RuntimeSoftLimitByteCount))
	muxSettings := connect.DefaultUpgradeMuxSettings()
	dnsShareByteCount, _, _, _ := deviceMemoryShares(settings)
	muxSettings.Dns.MemoryTarget = connect.NewMemoryTarget(dnsShareByteCount)
	device := newFlowOpenerTestMuxDevice(t, muxSettings, func() {})
	limiter := device.flowOpenerLimiter

	var packets [][]byte
	for i := range tcpCount {
		packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestTcpSyn, i, 0))
		if i < quicCount {
			packets = append(packets, flowOpenerTestPacket(t, flowOpenerTestQuicInitial, tcpCount+i, 0))
		}
		if i < dnsCount {
			packets = append(packets, flowOpenerTestNameQuestion(t, i))
		}
	}
	var encodedBatches [][]byte
	for start := 0; start < len(packets); start += devicePacketBatchMaxPacketCount {
		encodedBatches = append(encodedBatches, packetBatchTestEncode(packets[start:min(start+devicePacketBatchMaxPacketCount, len(packets))]))
	}
	baseline := flowOpenerTestRetainedByteCount()
	for _, encodedBatch := range encodedBatches {
		device.SendPacketBatch(encodedBatch)
	}
	// the highest of a second: the resolver's connections start in it
	retained := int64(0)
	for range 10 {
		retained = max(retained, int64(flowOpenerTestRetainedByteCount())-int64(baseline))
		time.Sleep(100 * time.Millisecond)
	}
	admittedCount, droppedCount := limiter.stats()
	retainedLimit := settings.MemoryTargetByteCount / 8
	t.Logf("flood: %d openers sent, %d took a token, %d dropped; retained %.2f MiB (limit %.2f MiB)",
		len(packets), admittedCount, droppedCount, float64(retained)/(1024*1024), float64(retainedLimit)/(1024*1024))
	if admittedCount != limiter.burst() || droppedCount != tcpCount+quicCount-limiter.burst() {
		t.Errorf("%d openers took a token and %d were dropped, want %d and %d of the %d connections alone",
			admittedCount, droppedCount, limiter.burst(), tcpCount+quicCount-limiter.burst(), tcpCount+quicCount)
	}
	if !raceEnabled && retainedLimit < retained {
		t.Errorf("the flood retained %d bytes of heap and stacks, over an eighth of the target, %d", retained, retainedLimit)
	}
}

// A question for the A record of the i-th name to the mux's DNS address, from
// its own source port, with its own query id.
func flowOpenerTestNameQuestion(t *testing.T, i int) []byte {
	t.Helper()
	return flowOpenerTestQuestion(t, i, fmt.Sprintf("name-%d.example.com", i))
}

// A question for _dns.resolver.arpa to the mux's DNS address, from its own
// source port, with its own query id.
func flowOpenerTestResolverArpaQuestion(t *testing.T, i int) []byte {
	t.Helper()
	return flowOpenerTestQuestion(t, i, "_dns.resolver.arpa")
}

func flowOpenerTestQuestion(t *testing.T, i int, name string) []byte {
	t.Helper()
	ip := &layers.IPv4{Version: 4, TTL: 64, SrcIP: netip.AddrFrom4([4]byte{198, 51, 100, 7}).AsSlice(),
		DstIP: netip.MustParseAddr(connect.DefaultDnsUpgradeMaskAddress).AsSlice(), Protocol: layers.IPProtocolUDP}
	udp := &layers.UDP{SrcPort: layers.UDPPort(20000 + i), DstPort: 53}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatal(err)
	}
	dns := &layers.DNS{ID: uint16(i), RD: true, Questions: []layers.DNSQuestion{
		{Name: []byte(name), Type: layers.DNSTypeA, Class: layers.DNSClassIN},
	}}
	buffer := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buffer, gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}, ip, udp, dns); err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), buffer.Bytes()...)
}

// Which packets open a flow, and which flows share a key: a TCP SYN and a
// UDP datagram open one, in IPv4 and IPv6; a SYN-ACK, an acknowledgement, a
// later fragment, ICMP, an IPv6 extension header and a truncated header do
// not. A DNS question's key adds its query id, so two questions from one port
// are two flows and a retransmit is the same one.
func TestFlowOpenerKeyClassifiesOpeners(t *testing.T) {
	seed := maphash.MakeSeed()
	ip6 := func(nextHeader layers.IPProtocol, transport gopacket.SerializableLayer, payload []byte) []byte {
		ip := &layers.IPv6{
			Version:    6,
			HopLimit:   64,
			NextHeader: nextHeader,
			SrcIP:      netip.MustParseAddr("2001:db8::1").AsSlice(),
			DstIP:      netip.MustParseAddr("2001:db8::2").AsSlice(),
		}
		layersOf := []gopacket.SerializableLayer{ip}
		switch v := transport.(type) {
		case *layers.TCP:
			if err := v.SetNetworkLayerForChecksum(ip); err != nil {
				t.Fatal(err)
			}
		case *layers.UDP:
			if err := v.SetNetworkLayerForChecksum(ip); err != nil {
				t.Fatal(err)
			}
		}
		if transport != nil {
			layersOf = append(layersOf, transport)
		}
		layersOf = append(layersOf, gopacket.Payload(payload))
		buffer := gopacket.NewSerializeBuffer()
		if err := gopacket.SerializeLayers(buffer, gopacket.SerializeOptions{ComputeChecksums: true, FixLengths: true}, layersOf...); err != nil {
			t.Fatal(err)
		}
		return append([]byte(nil), buffer.Bytes()...)
	}
	later := flowOpenerTestPacket(t, flowOpenerTestUdpData, 1, 0)
	// a later fragment: offset 8 bytes
	binary.BigEndian.PutUint16(later[6:8], 1)
	synAck := flowOpenerTestPacket(t, flowOpenerTestTcpSyn, 1, 0)
	synAck[20+13] |= 0x10
	icmp := flowOpenerTestPacket(t, flowOpenerTestUdpData, 1, 0)
	icmp[9] = 1
	cases := []struct {
		name   string
		packet []byte
		opener bool
	}{
		{name: "ipv4 tcp syn", packet: flowOpenerTestPacket(t, flowOpenerTestTcpSyn, 1, 0), opener: true},
		{name: "ipv4 tcp syn-ack", packet: synAck, opener: false},
		{name: "ipv4 tcp ack", packet: flowOpenerTestPacket(t, flowOpenerTestTcpAck, 1, 0), opener: false},
		{name: "ipv4 quic initial", packet: flowOpenerTestPacket(t, flowOpenerTestQuicInitial, 1, 0), opener: true},
		{name: "ipv4 udp", packet: flowOpenerTestPacket(t, flowOpenerTestUdpData, 1, 0), opener: true},
		{name: "ipv4 dns", packet: flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, 1, 7), opener: true},
		{name: "ipv4 later fragment", packet: later, opener: false},
		{name: "ipv4 icmp", packet: icmp, opener: false},
		{name: "ipv4 truncated", packet: flowOpenerTestPacket(t, flowOpenerTestTcpSyn, 1, 0)[:30], opener: false},
		{name: "ipv6 tcp syn", packet: ip6(layers.IPProtocolTCP, &layers.TCP{SrcPort: 1000, DstPort: 443, SYN: true, Window: 1}, nil), opener: true},
		{name: "ipv6 tcp syn-ack", packet: ip6(layers.IPProtocolTCP, &layers.TCP{SrcPort: 1000, DstPort: 443, SYN: true, ACK: true, Window: 1}, nil), opener: false},
		{name: "ipv6 udp", packet: ip6(layers.IPProtocolUDP, &layers.UDP{SrcPort: 1000, DstPort: 443}, []byte{0xc0, 0, 0, 0, 1}), opener: true},
		{name: "ipv6 hop-by-hop", packet: ip6(layers.IPProtocolIPv6HopByHop, nil, make([]byte, 16)), opener: false},
		{name: "empty", packet: nil, opener: false},
	}
	for _, c := range cases {
		_, opener := flowOpenerKeyOf(seed, c.packet)
		if opener != c.opener {
			t.Errorf("%s: opener %v, want %v", c.name, opener, c.opener)
		}
		if candidate := flowOpenerCandidate(c.packet); opener && !candidate {
			t.Errorf("%s: an opener failed the quick test", c.name)
		}
	}
	key := func(packet []byte) uint64 {
		k, _ := flowOpenerKeyOf(seed, packet)
		return k
	}
	question := key(flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, 1, 7))
	if question != key(flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, 1, 7)) {
		t.Error("a DNS question's retransmit has another key")
	}
	if question == key(flowOpenerTestPacket(t, flowOpenerTestDnsQuestion, 1, 8)) {
		t.Error("two DNS questions from one port share a key")
	}
	if key(flowOpenerTestPacket(t, flowOpenerTestUdpData, 1, 0)) != key(flowOpenerTestPacket(t, flowOpenerTestQuicInitial, 1, 0)) {
		t.Error("two datagrams of one UDP flow have different keys")
	}
	if key(flowOpenerTestPacket(t, flowOpenerTestUdpData, 1, 0)) == key(flowOpenerTestPacket(t, flowOpenerTestUdpData, 2, 0)) {
		t.Error("two UDP flows share a key")
	}
}

// The constructor builds the rate from the device's memory target, the same
// rule on every platform: 128 openers a second and a bucket of 128 at the
// iOS packet tunnel's 32 MiB (32/32), 256 at Android's 64 MiB, 512 at the
// desktop's 128 MiB. A device with no target admits every opener.
func TestDeviceLocalFlowOpenerRateIsSizedFromTheMemoryTarget(t *testing.T) {
	cases := []struct {
		name        string
		settings    func() *DeviceLocalSettings
		rate, burst int64
	}{
		{name: "ios", settings: func() *DeviceLocalSettings {
			return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(iosPacketTunnelMemoryTargetByteCount, "ios")
		}, rate: 128, burst: 128},
		{name: "android", settings: func() *DeviceLocalSettings {
			return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(64*1024*1024, "android")
		}, rate: 256, burst: 256},
		{name: "desktop", settings: func() *DeviceLocalSettings {
			return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(128*1024*1024, "linux")
		}, rate: 512, burst: 512},
		{name: "no target", settings: func() *DeviceLocalSettings {
			return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(0, "linux")
		}, rate: 0, burst: 0},
	}
	for _, c := range cases {
		fixture := testingPairedAuthSpace(t)
		fixture.seedDistinctLogin(t)
		settings := c.settings()
		settings.DisableLogging = true
		settings.AllowProvider = false
		settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator { return &testingDnsOwnerGenerator{} }
		device, err := newDeviceLocalWithOverrides(fixture.networkSpace, fixture.initialJwt, "flow-opener", "test", "0",
			fixture.instanceId, settings, connect.NewId())
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		limiter := device.flowOpenerLimiter
		if limiter.rate() != c.rate || limiter.burst() != c.burst || (limiter == nil) != (c.rate == 0) {
			t.Errorf("%s: %d openers a second with a bucket of %d, want %d and %d", c.name, limiter.rate(), limiter.burst(), c.rate, c.burst)
		}
		// the settings the caller holds are its own
		if settings.flowOpenerRate == device.settings.flowOpenerRate {
			t.Errorf("%s: the device shares its caller's flow opener settings", c.name)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("%s: the device did not join: %v", c.name, err)
		}
		cancel()
	}
}

// The limiter's cost on a full native batch of packets of admitted flows:
// TCP data and acknowledgements, which take no lock, and QUIC datagrams,
// which take the lock once a batch and look up each datagram's key.
func BenchmarkFlowOpenerLimiterAdmittedBatch(b *testing.B) {
	for _, c := range []struct {
		name string
		kind flowOpenerTestKind
	}{
		{name: "tcp", kind: flowOpenerTestTcpAck},
		{name: "udp", kind: flowOpenerTestUdpData},
	} {
		b.Run(c.name, func(b *testing.B) {
			settings := defaultDeviceLocalSettingsForPlatformPolicy("ios", false)
			limiter := newFlowOpenerLimiter(settings.flowOpenerRate, settings.MemoryTargetByteCount)
			packets := make([][]byte, devicePacketBatchMaxPacketCount)
			for i := range packets {
				packets[i] = flowOpenerTestPacket(b, c.kind, i%16, 0)
			}
			// the flows are admitted
			limiter.admitOwnedPacketBatch(append([][]byte(nil), packets...), false)
			batch := make([][]byte, len(packets))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				copy(batch, packets)
				if kept := limiter.admitOwnedPacketBatch(batch, false); len(kept) != len(packets) {
					b.Fatalf("kept %d of %d", len(kept), len(packets))
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(packets)), "ns/packet")
		})
	}
}
