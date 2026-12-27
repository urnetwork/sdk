//go:build !sidecar_page

package sdk

// The device's flow opener rate (owner decision 2026-12-17, "Rate-limit new
// flows"): the first packet of each new flow the device's apps send is
// admitted at a rate taken from the device's memory target, and dropped over
// it for its sender to retry.
//
// At the iOS packet tunnel's start the OS hands the device every flow and DNS
// question it held while the tunnel started, hundreds at once, and each new
// flow sets up work that no ledger holds: a DNS question's resolution
// pipeline, a flow generation of the window's multi client, a local nat
// sequence, each with its goroutines and scratch. On the owner's iPhone
// (2026-12-17, build 2026.12.16-1126789500) the extension's memory rose about
// 16 MB in 0.3 s, and iOS killed it at 50 MB 0.2-0.4 s after every start. The
// rate of new flows is what kills, so the rate is what the device bounds.
//
// An opener is the first packet of a flow the device has not admitted: a TCP
// SYN, a UDP flow's first datagram (a QUIC Initial among them), and a DNS
// question. A UDP datagram to port 53 keys its flow with its query id as
// well, so each question opens a flow of its own and its retransmit does not.
// A TCP packet without a SYN, an ICMP message, a later fragment or another
// protocol never opens one.
//
// A packet of an admitted flow is never limited. The device remembers the
// flows it admitted in two generations of 64-bit keys (maphash, with a seed
// of the device's own), as long as the multi client holds an idle flow
// (flowOpenerRateSettings.FlowIdleTimeout), and at most as many as the
// tunnel nat holds at the device's target (KnownFlowByteCount). A UDP
// datagram moves its flow into the current generation, so a flow in use is
// never forgotten; a TCP flow is looked up only by its SYNs, so its
// retransmitted SYN finds it. Two flows that share a key share their
// admission: the later one is admitted as known, never refused.
//
// Over the rate the opener is dropped, and its sender retries: TCP and QUIC
// clients retransmit their handshakes, stub resolvers their questions, about
// a second later. Nothing queues per packet (CODESTYLE "Packet flow and
// durable state"), and a dropped opener leaves nothing behind.
//
// The limit is at the device's packet entry, before the route, so every route
// counts: the upgrade mux's DNS, the window's multi client and the local nat.
// So do the device's sockets (socket.go, socket_tunnel_only.go), which send
// through the same entry. The upgrade mux's own tunnel DoH connections leave
// from its tun, not through here.
//
// It applies at all times, not in a startup window. A network change, a
// wake or an app's restore hands over the same kind of burst as a start, and
// a bucket of a second of the rate (128 openers at 32 MiB) admits a page
// load, 50 to 100 openers, at once.
//
// Every platform runs the same rule: the rate, the burst and the flows it
// remembers are all taken from the memory target. A device with no target
// admits every opener.
//
// A DNS question that the upgrade mux answers takes no token. It opens no
// flow: the mux runs at most its pipelines and lets at most so many questions
// wait (connect DnsUpgradeSettings.MaxInflightQueries, MaxWaitingQueries), so
// a burst of them is bounded there, and small work is not refused for the
// memory target (owner 2026-12-19). Taking tokens, a page of 250 names spent
// about 1,000 at 32 MiB, eight seconds of the rate, and its questions over it
// waited for their client's retry, a second and more each. Without the mux's
// DNS a question goes out as a flow of its own and takes its token.
//
// Behind the rate, the device's measured memory backstop (memory_backstop.go):
// while the process's heap objects and goroutine stacks are over its line, an
// opener is dropped as one over the rate is, and takes no token, and so is a
// DNS question the mux would answer. A packet of an admitted flow is never
// dropped by it.
//
// Safe for concurrent use: one lock guards the bucket and the remembered
// flows, taken once per batch, and only for a batch that holds a TCP SYN or a
// UDP datagram.

import (
	"encoding/binary"
	"hash/maphash"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
	"golang.org/x/net/dns/dnsmessage"
)

// The flow opener rate's settings, sized by the device's memory target
// (DeviceLocalSettings.MemoryTargetByteCount). The sdk's own: neither the C
// ABI nor the mobile bindings carry it, like the memory brake's.
type flowOpenerRateSettings struct {
	// The memory target behind each opener admitted a second: the device
	// admits MemoryTargetByteCount / RateByteCount openers a second, at least
	// one. 256 KiB (owner 2026-12-17, "about 128/s at 32 MiB"): 128 a second
	// at the iOS packet tunnel's and the hosted proxies' 32 MiB, 256 at
	// Android's 64 MiB, 512 at the desktop's 128 MiB. An opener sets up 10 to
	// 20 KiB (the host startup harness at 32/32: 700 openers at once rose
	// 9.8 MiB in 1.5 s, 1,400 rose 13.1), so 128 a second sets up 1.3 to
	// 2.5 MiB a second. With it the 1,400 openers rose 2.1 MiB in their first
	// 0.5 s, not 4.9, and peaked at 25.5 MiB, not 29.9. Non-positive admits
	// every opener.
	RateByteCount ByteCount
	// The memory target behind each opener the bucket holds: it holds
	// MemoryTargetByteCount / BurstByteCount, at least one, and starts full.
	// 256 KiB: 128 at 32 MiB, a second of the rate, 1.3 to 2.5 MiB of setup
	// at once, at most a sixteenth of the target. It covers a page load's 50
	// to 100 openers (a page's connections, and an A, an AAAA and an HTTPS
	// question for each of its names) with none dropped. Non-positive: one.
	BurstByteCount ByteCount
	// How long the device remembers an admitted flow after its last packet:
	// a generation of remembered flows is retired after this, so a flow is
	// remembered for between one and two of it. 5 minutes, the multi
	// client's idle flow timeout (connect MultiClientSettings
	// .SequenceIdleTimeout), so a flow the window still holds is never
	// limited. Non-positive remembers a flow until the generation fills.
	FlowIdleTimeout time.Duration
	// The memory target behind each flow a generation remembers: a
	// generation holds MemoryTargetByteCount / KnownFlowByteCount flows, at
	// least one, before it is retired early. 8 KiB: 4,096 at 32 MiB, three
	// and a half times the tunnel nat's flow cap there (1,169, its share over
	// a flow's charge, deviceTunnelNatSettings), and 16,384 at 128 MiB,
	// connect's count cap. A remembered flow is a 64-bit key, about
	// 20 bytes of map, so the two generations hold at most about 160 KiB at
	// 32 MiB. Only more flows than that in one generation, new ones (about
	// 30 s of them at the rate) and ones in use together, retire a
	// generation early, and with it the flows idle since the one before.
	// Non-positive: one.
	KnownFlowByteCount ByteCount
}

func defaultFlowOpenerRateSettings() *flowOpenerRateSettings {
	return &flowOpenerRateSettings{
		RateByteCount:      256 * 1024,
		BurstByteCount:     256 * 1024,
		FlowIdleTimeout:    5 * time.Minute,
		KnownFlowByteCount: 8 * 1024,
	}
}

// One token of the bucket, in token-nanoseconds: refilling for a nanosecond
// adds the rate's openers a second, so the bucket counts in integers.
const flowOpenerTokenUnit int64 = int64(time.Second)

// flowOpenerLimiter admits the openers of a device's new flows at a rate, and
// every packet of a flow it admitted. nil admits everything.
type flowOpenerLimiter struct {
	ratePerSecond     int64
	capacityUnits     int64
	flowIdleTimeout   time.Duration
	maxKnownFlowCount int
	seed              maphash.Seed

	stateLock sync.Mutex
	// in flowOpenerTokenUnit
	tokenUnits int64
	refillTime time.Time
	// the remembered flows: the current generation and the one before it
	currentKeys  map[uint64]struct{}
	previousKeys map[uint64]struct{}
	rotateTime   time.Time

	admittedCount atomic.Int64
	droppedCount  atomic.Int64
	// the device's memory backstop, set once before the first packet; nil
	// for none
	backstop *connect.MemoryBackstop
	// the openers the backstop dropped, of droppedCount
	backstopDroppedCount atomic.Int64
	// the log lines of those, set with the backstop; nil for none
	dropLog *flowDropLog
}

// A limiter sized by `memoryTargetByteCount`, or nil, which admits every
// packet: with no settings, no target, or a non-positive rate.
func newFlowOpenerLimiter(settings *flowOpenerRateSettings, memoryTargetByteCount ByteCount) *flowOpenerLimiter {
	if settings == nil || memoryTargetByteCount <= 0 || settings.RateByteCount <= 0 {
		return nil
	}
	targetCount := func(byteCount ByteCount) int64 {
		if byteCount <= 0 {
			return 1
		}
		return max(1, memoryTargetByteCount/byteCount)
	}
	ratePerSecond := targetCount(settings.RateByteCount)
	capacityUnits := targetCount(settings.BurstByteCount) * flowOpenerTokenUnit
	now := time.Now()
	return &flowOpenerLimiter{
		ratePerSecond:     ratePerSecond,
		capacityUnits:     capacityUnits,
		flowIdleTimeout:   settings.FlowIdleTimeout,
		maxKnownFlowCount: int(targetCount(settings.KnownFlowByteCount)),
		seed:              maphash.MakeSeed(),
		tokenUnits:        capacityUnits,
		refillTime:        now,
		currentKeys:       map[uint64]struct{}{},
		rotateTime:        now,
	}
}

// Sets the device's memory backstop, before the device takes its first
// packet.
func (self *flowOpenerLimiter) setMemoryBackstop(backstop *connect.MemoryBackstop) {
	if self == nil {
		return
	}
	self.backstop = backstop
}

// Sets the log lines of the openers the backstop drops, before the device
// takes its first packet.
func (self *flowOpenerLimiter) setDropLog(dropLog *flowDropLog) {
	if self == nil {
		return
	}
	self.dropLog = dropLog
}

// Ends the log lines with the device.
func (self *flowOpenerLimiter) close() {
	if self == nil {
		return
	}
	self.dropLog.close()
}

// The openers dropped so far because the process was over its memory
// backstop's line.
func (self *flowOpenerLimiter) backstopDropped() int64 {
	if self == nil {
		return 0
	}
	return self.backstopDroppedCount.Load()
}

// The openers admitted a second.
func (self *flowOpenerLimiter) rate() int64 {
	if self == nil {
		return 0
	}
	return self.ratePerSecond
}

// The openers the bucket holds when full.
func (self *flowOpenerLimiter) burst() int64 {
	if self == nil {
		return 0
	}
	return self.capacityUnits / flowOpenerTokenUnit
}

// The openers admitted and dropped so far.
func (self *flowOpenerLimiter) stats() (admittedCount int64, droppedCount int64) {
	if self == nil {
		return 0, 0
	}
	return self.admittedCount.Load(), self.droppedCount.Load()
}

// The key of the flow `packet` belongs to, and whether it may open one: a TCP
// SYN without an ACK, or a UDP datagram, whole or its first fragment. A UDP
// datagram to port 53 adds its query id to the key.
func flowOpenerKeyOf(seed maphash.Seed, packet []byte) (uint64, bool) {
	key, opener, _ := flowOpenerKeyAndQuestionOf(seed, packet)
	return key, opener
}

// flowOpenerKeyOf, and whether the packet is one whole DNS question, which the
// upgrade mux claims when it answers DNS. Another datagram to port 53 is not:
// the mux passes it on, and it opens a flow.
func flowOpenerKeyAndQuestionOf(seed maphash.Seed, packet []byte) (key uint64, opener bool, question bool) {
	// version, protocol, source, destination, ports, query id
	var tuple [1 + 1 + 16 + 16 + 4 + 2]byte
	if len(packet) < 1 {
		return 0, false, false
	}
	var protocol byte
	var addresses []byte
	var transport []byte
	switch packet[0] >> 4 {
	case 4:
		if len(packet) < 20 {
			return 0, false, false
		}
		headerByteCount := int(packet[0]&0x0f) * 4
		// a later fragment carries no ports: its first fragment opened it
		if headerByteCount < 20 || len(packet) < headerByteCount ||
			binary.BigEndian.Uint16(packet[6:8])&0x1fff != 0 {
			return 0, false, false
		}
		protocol = packet[9]
		addresses = packet[12:20]
		transport = packet[headerByteCount:]
	case 6:
		if len(packet) < 40 {
			return 0, false, false
		}
		// an extension header before the transport is never an opener
		protocol = packet[6]
		addresses = packet[8:40]
		transport = packet[40:]
	default:
		return 0, false, false
	}
	dnsQuestion := false
	switch protocol {
	case 6:
		// SYN without ACK
		if len(transport) < 14 || transport[13]&0x12 != 0x02 {
			return 0, false, false
		}
	case 17:
		if len(transport) < 8 {
			return 0, false, false
		}
		dnsQuestion = binary.BigEndian.Uint16(transport[2:4]) == 53 && 10 <= len(transport)
	default:
		return 0, false, false
	}
	tuple[0] = packet[0] >> 4
	tuple[1] = protocol
	n := 2
	n += copy(tuple[n:], addresses)
	n += copy(tuple[n:], transport[0:4])
	if dnsQuestion {
		n += copy(tuple[n:], transport[8:10])
		var parser dnsmessage.Parser
		if _, err := parser.Start(transport[8:]); err == nil {
			_, err = parser.Question()
			question = err == nil
		}
	}
	return maphash.Bytes(seed, tuple[:n]), true, question
}

// Takes an owned batch: the openers over the rate are returned to the pool,
// and the rest are returned in their order, compacted to the front of the
// same outer slice. Every caller hands over every packet, so the outer
// slice's entries are not read after the call. answersDns is whether the
// packets go to an upgrade mux that answers DNS questions.
func (self *flowOpenerLimiter) admitOwnedPacketBatch(packets [][]byte, answersDns bool) [][]byte {
	if self == nil {
		return packets
	}
	// a batch with no SYN and no UDP datagram, a TCP transfer's data and
	// acknowledgements, takes no lock
	candidate := false
	for _, packet := range packets {
		if flowOpenerCandidate(packet) {
			candidate = true
			break
		}
	}
	if !candidate {
		return packets
	}
	now := time.Now()
	keptCount := 0
	admittedCount := int64(0)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.expireWithLock(now)
		for i, packet := range packets {
			admitted, opened := self.admitWithLock(now, packet, answersDns)
			if opened {
				admittedCount += 1
			}
			if admitted {
				// a stable partition: the kept packets stay in order at the
				// front, the dropped ones move behind them
				packets[keptCount], packets[i] = packets[i], packets[keptCount]
				keptCount += 1
			}
		}
	}()
	if 0 < admittedCount {
		self.admittedCount.Add(admittedCount)
	}
	if droppedCount := len(packets) - keptCount; 0 < droppedCount {
		self.droppedCount.Add(int64(droppedCount))
		for _, packet := range packets[keptCount:] {
			connect.MessagePoolReturn(packet)
		}
	}
	return packets[:keptCount]
}

// Whether one packet is admitted. The caller keeps the packet either way.
// answersDns is admitOwnedPacketBatch's.
func (self *flowOpenerLimiter) admitPacket(packet []byte, answersDns bool) bool {
	if self == nil || !flowOpenerCandidate(packet) {
		return true
	}
	now := time.Now()
	var admitted, opened bool
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.expireWithLock(now)
		admitted, opened = self.admitWithLock(now, packet, answersDns)
	}()
	if opened {
		self.admittedCount.Add(1)
	}
	if !admitted {
		self.droppedCount.Add(1)
	}
	return admitted
}

// A quick test, before the lock, for a packet that may open a flow: TCP or
// UDP. The key decides (flowOpenerKeyOf).
func flowOpenerCandidate(packet []byte) bool {
	if len(packet) < 1 {
		return false
	}
	switch packet[0] >> 4 {
	case 4:
		if len(packet) < 20 {
			return false
		}
		switch packet[9] {
		case 17:
			return true
		case 6:
			// SYN without ACK, read past the ip header the key checks
			headerByteCount := int(packet[0]&0x0f) * 4
			return headerByteCount+14 <= len(packet) && packet[headerByteCount+13]&0x12 == 0x02
		}
	case 6:
		if len(packet) < 40 {
			return false
		}
		switch packet[6] {
		case 17:
			return true
		case 6:
			return 40+14 <= len(packet) && packet[40+13]&0x12 == 0x02
		}
	}
	return false
}

// Whether `packet` is admitted, and whether it opened a flow (took a token).
//
// called with stateLock
func (self *flowOpenerLimiter) admitWithLock(now time.Time, packet []byte, answersDns bool) (admitted bool, opened bool) {
	key, candidate, question := flowOpenerKeyAndQuestionOf(self.seed, packet)
	if !candidate {
		return true, false
	}
	if question && answersDns {
		// the mux bounds its questions; they open no flow to remember
		if self.backstop.Refuse() {
			self.backstopDroppedCount.Add(1)
			self.dropLog.dropped(now)
			return false, false
		}
		return true, false
	}
	if _, ok := self.currentKeys[key]; ok {
		return true, false
	}
	if _, ok := self.previousKeys[key]; ok {
		// in use: carried into the current generation
		self.rememberWithLock(now, key)
		return true, false
	}
	if self.backstop.Refuse() {
		self.backstopDroppedCount.Add(1)
		self.dropLog.dropped(now)
		return false, false
	}
	if !self.takeTokenWithLock(now) {
		return false, false
	}
	self.rememberWithLock(now, key)
	return true, true
}

// called with stateLock
func (self *flowOpenerLimiter) takeTokenWithLock(now time.Time) bool {
	if elapsed := int64(now.Sub(self.refillTime)); 0 < elapsed {
		self.refillTime = now
		// a nanosecond refills the rate's units; a bucket that refills past
		// full is full, which also keeps the product below from overflowing
		missingUnits := self.capacityUnits - self.tokenUnits
		if (missingUnits+self.ratePerSecond-1)/self.ratePerSecond <= elapsed {
			self.tokenUnits = self.capacityUnits
		} else {
			self.tokenUnits += elapsed * self.ratePerSecond
		}
	}
	if self.tokenUnits < flowOpenerTokenUnit {
		return false
	}
	self.tokenUnits -= flowOpenerTokenUnit
	return true
}

// called with stateLock
func (self *flowOpenerLimiter) rememberWithLock(now time.Time, key uint64) {
	if self.maxKnownFlowCount <= len(self.currentKeys) {
		self.rotateWithLock(now)
	}
	self.currentKeys[key] = struct{}{}
}

// Retires the previous generation; the current one becomes it. A fresh map,
// so the memory a burst grew is given back with the retired one.
//
// called with stateLock
func (self *flowOpenerLimiter) rotateWithLock(now time.Time) {
	self.previousKeys = self.currentKeys
	self.currentKeys = map[uint64]struct{}{}
	self.rotateTime = now
}

// Retires the generations idle past FlowIdleTimeout.
//
// called with stateLock
func (self *flowOpenerLimiter) expireWithLock(now time.Time) {
	if self.flowIdleTimeout <= 0 {
		return
	}
	elapsed := now.Sub(self.rotateTime)
	if elapsed < self.flowIdleTimeout {
		return
	}
	if 2*self.flowIdleTimeout <= elapsed {
		// both are idle
		self.previousKeys = nil
		self.currentKeys = map[uint64]struct{}{}
		self.rotateTime = now
		return
	}
	self.rotateWithLock(now)
}
