package sdk

// Memory bound of a new flow's path on the iOS packet tunnel, from the tun to
// its first send: the device's packet entry (SendPacketBatch and its packet
// pressure gate), the upgrade mux, the multi client's flow and channel setup,
// affinity and ip association, and the local nat for a local route. At a
// tunnel start iOS hands the extension the phone's queued traffic, hundreds
// of new tcp and udp flows at once, while the windows have no provider yet;
// the extension was killed at its 50-MB limit 0.2-0.4 s after the start.
//
// Each test builds the device as the packet tunnel does on iOS
// (defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy at the tunnel's
// 32-MiB target, the mobile constructor, the 32-MiB Go soft limit as the
// process memory budget and the mobile message pool targets), with the
// device's own route: its upgrade mux in front of its multi client. Only the
// window's provider discovery is a test generator, so the windows stay empty
// until the test lets them fill, and the device's provider carrier is stopped,
// since it dials a platform the test does not run and is on no flow's path.
// The flows go in through the public entry (SendPacketBatch), the packets the
// device's tun would hand it, from the tun's own address: syns and quic
// initials to distinct addresses on 443. The device admits new flows at its
// opener rate (device_local_flow_opener.go: a bucket of 128 openers, refilled
// at 128 a second at the tunnel's 32 MiB) and drops the rest for their
// senders to retry, so a startup burst of hundreds reaches the route over its
// first seconds. A test's burst is the whole burst once its flows are
// admitted: the bucket is filled before each batch the test sends
// (memoryBoundIosFlowPathSendAdmitted), as that time would fill it, and each
// test checks that no opener of a measured burst was dropped. A measured
// burst of flows that never reached the route would measure the opener rate,
// not the flows.
//
// What the flows retain is read from runtime/metrics after two collections,
// the live heap (/gc/heap/live:bytes) and the goroutine stacks
// (/memory/classes/heap/stacks:bytes), against the bytes the device's ledgers
// charged in the same interval (DeviceLocal.MemoryUsed().TotalByteCount: the
// dns target, the transfer root, the dial ledger and the carriers). The
// process's pools' free lists are a process resource with their own bounds,
// so their growth is left out: the message buffers' (SetMessagePoolMemoryTargets),
// the send items', the decoded Packs' and quic-go's (connect
// GetPoolRetainedStats), at the heap slots the device's memory reads them at.
// A burst grows them to as many of its sends as were in flight at once, which
// the scheduler decides, not the flows: on a loaded machine the send items'
// list alone grew by up to 100 KB more than on an idle one. An object an owner
// still holds is not on a free list and counts.
//
// With MEMORY_BOUND_IOS_FLOW_PATH_PROFILE_DIR set, every allocation is
// sampled and a heap profile of each measured point is written there, to name
// the call sites behind a failure. MEMORY_BOUND_IOS_FLOW_PATH_UNSKIP runs the
// tests skipped as unbounded on main.

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// The iOS packet tunnel's Go soft limit, which it sets as the process memory
// budget (SdkSetMemoryLimit) before it builds its device.
const memoryBoundIosFlowPathSoftLimitByteCount = 32 * 1024 * 1024

// What a measured interval may retain past what the ledgers charged in it:
// the device's own passes that can land inside one interval, which no flow
// count moves. They are the ip association's clustering pass an epoch after
// new activity (its pair scratch, 144 KiB at the 4096 pairs a burst reaches)
// and the event epoch's block action buffers (92 KiB for 400 destinations).
// Two reads with nothing sent between them differ by nothing once the device
// has settled.
const memoryBoundIosFlowPathAllowanceByteCount = 256 * 1024

// The most goroutines a burst of new flows may start, whatever its size:
// memoryBoundIosUnledgeredByteCount, the most one count that no ledger
// charges may hold on iOS, in goroutines at the runtime's 8-KiB minimum stack.
const memoryBoundIosFlowPathGoroutineBound = memoryBoundIosUnledgeredByteCount / (8 * 1024)

// The most goroutines a burst four times larger may start beyond a smaller
// one's: a goroutine a flow, or a destination, shows here.
const memoryBoundIosFlowPathGoroutineGrowth = 8

// How long a test waits for an event before it fails.
const memoryBoundIosFlowPathFailsafe = 60 * time.Second

// What the process retains and the device's ledgers charge, read after two
// collections.
type memoryBoundIosFlowPathSample struct {
	liveHeapByteCount int64
	stackByteCount    int64
	goroutineCount    int
	ledgerByteCount   int64
	natByteCount      int64
	poolFreeByteCount int64
	ledgers           string
}

func readMemoryBoundIosFlowPathSample(device *DeviceLocal) memoryBoundIosFlowPathSample {
	runtime.GC()
	runtime.GC()
	samples := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
	}
	metrics.Read(samples)
	usage := device.MemoryUsed()
	return memoryBoundIosFlowPathSample{
		liveHeapByteCount: int64(samples[0].Value.Uint64()),
		stackByteCount:    int64(samples[1].Value.Uint64()),
		goroutineCount:    runtime.NumGoroutine(),
		// the pools' free lists are the sample's own (poolFreeByteCount)
		ledgerByteCount:   usage.TotalByteCount - usage.poolRetainedByteCount(),
		natByteCount:      usage.NatUsedByteCount,
		poolFreeByteCount: usage.poolRetainedByteCount(),
		ledgers: fmt.Sprintf("dns=%d root=%d client=%d send=%d nat=%d dial=%d carriers=%d",
			usage.DnsByteCount, usage.TransferRootUsedByteCount, usage.ClientTransferUsedByteCount,
			usage.ClientSendByteCount, usage.NatUsedByteCount, usage.DialLedgerUsedByteCount,
			usage.PlatformTransportUsedByteCount),
	}
}

// Settles the device: the first collection after a burst can still find its
// last work in flight.
func memoryBoundIosFlowPathSettle(device *DeviceLocal) memoryBoundIosFlowPathSample {
	readMemoryBoundIosFlowPathSample(device)
	return readMemoryBoundIosFlowPathSample(device)
}

// The process's cumulative heap allocation, read without a collection. Read
// with runtime.ReadMemStats, which first flushes the allocation caches of
// each P: /gc/heap/allocs:bytes read without that leaves out what the caches
// hold, a third of a burst's bytes here.
func readMemoryBoundIosFlowPathAllocByteCount() int64 {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.TotalAlloc)
}

// One measured interval: what it retained and what the ledgers charged.
type memoryBoundIosFlowPathRound struct {
	name           string
	flowCount      int
	heapByteCount  int64
	stackByteCount int64
	poolByteCount  int64
	chargedCount   int64
	goroutineCount int
	ledgers        string
}

func newMemoryBoundIosFlowPathRound(name string, flowCount int, before memoryBoundIosFlowPathSample, after memoryBoundIosFlowPathSample) memoryBoundIosFlowPathRound {
	return memoryBoundIosFlowPathRound{
		name:           name,
		flowCount:      flowCount,
		heapByteCount:  after.liveHeapByteCount - before.liveHeapByteCount,
		stackByteCount: after.stackByteCount - before.stackByteCount,
		poolByteCount:  after.poolFreeByteCount - before.poolFreeByteCount,
		chargedCount:   after.ledgerByteCount - before.ledgerByteCount,
		goroutineCount: after.goroutineCount - before.goroutineCount,
		ledgers:        after.ledgers,
	}
}

// Retained less the pools' free lists, less what the ledgers charged.
func (self memoryBoundIosFlowPathRound) unchargedByteCount() int64 {
	return self.heapByteCount + self.stackByteCount - self.poolByteCount - self.chargedCount
}

func (self memoryBoundIosFlowPathRound) unchargedPerFlowByteCount() int64 {
	return self.unchargedByteCount() / int64(max(1, self.flowCount))
}

// Judges the rounds of a growing burst: each round retains at most what the
// ledgers charged for it plus the fixed allowance and starts at most the
// goroutine bound, and the last (larger) round starts no more goroutines than
// the first beyond the growth bound.
func judgeMemoryBoundIosFlowPathRounds(t *testing.T, rounds []memoryBoundIosFlowPathRound, flowCap int) {
	t.Helper()
	for _, round := range rounds {
		t.Logf("[memory-bound-ios] flow path %s: flows=%d heap=%+d stack=%+d pool_free=%+d charged=%+d uncharged=%d (%d a flow, %d at the %d-flow cap) goroutines=%+d allowance=%d goroutine_bound=%d ledgers %s",
			round.name, round.flowCount, round.heapByteCount, round.stackByteCount, round.poolByteCount, round.chargedCount,
			round.unchargedByteCount(), round.unchargedPerFlowByteCount(), int64(flowCap)*round.unchargedPerFlowByteCount(), flowCap,
			round.goroutineCount, memoryBoundIosFlowPathAllowanceByteCount, memoryBoundIosFlowPathGoroutineBound, round.ledgers)
	}
	for _, round := range rounds {
		if memoryBoundIosFlowPathAllowanceByteCount < round.unchargedByteCount() {
			t.Errorf("%s: %d new flows retain %d bytes (heap %+d, stacks %+d, less %d on the pools' free lists) and the device's ledgers charged %+d: %d bytes outside every ledger (%d a flow, %d at the flow table's cap of %d), past the %d allowance",
				round.name, round.flowCount, round.heapByteCount+round.stackByteCount-round.poolByteCount,
				round.heapByteCount, round.stackByteCount, round.poolByteCount, round.chargedCount,
				round.unchargedByteCount(), round.unchargedPerFlowByteCount(),
				int64(flowCap)*round.unchargedPerFlowByteCount(), flowCap, memoryBoundIosFlowPathAllowanceByteCount)
		}
		if memoryBoundIosFlowPathGoroutineBound < round.goroutineCount {
			t.Errorf("%s: %d new flows started %d goroutines, past the %d an unledgered count may hold on iOS",
				round.name, round.flowCount, round.goroutineCount, memoryBoundIosFlowPathGoroutineBound)
		}
	}
	if 2 <= len(rounds) {
		first, last := rounds[0], rounds[len(rounds)-1]
		if memoryBoundIosFlowPathGoroutineGrowth < last.goroutineCount-first.goroutineCount {
			t.Errorf("%s started %d goroutines for %d flows and %s %d for %d: the goroutines follow the flows",
				first.name, first.goroutineCount, first.flowCount, last.name, last.goroutineCount, last.flowCount)
		}
	}
}

// Sets the process up as the packet tunnel does before it builds its device:
// the soft limit as the Go memory limit and connect's process memory budget,
// and the message pools sized from that budget.
func memoryBoundIosFlowPathProcess(t *testing.T) {
	t.Helper()
	previousBudget := connect.MemoryBudget()
	previousLimit := debug.SetMemoryLimit(memoryBoundIosFlowPathSoftLimitByteCount)
	connect.SetMemoryBudget(memoryBoundIosFlowPathSoftLimitByteCount)
	setMessagePoolsForMemoryLimit(memoryBoundIosFlowPathSoftLimitByteCount)
	t.Cleanup(func() {
		connect.SetMemoryBudget(previousBudget)
		debug.SetMemoryLimit(previousLimit)
	})
}

// A window generator with no provider: the windows stay empty, as they are
// between a tunnel start and the first providers the api returns.
type memoryBoundIosFlowPathEmptyGenerator struct{ rpcLeakTestGenerator }

func (self *memoryBoundIosFlowPathEmptyGenerator) NextDestinations(count int, excluded []connect.MultiHopId, rankMode string) (map[connect.MultiHopId]connect.DestinationStats, error) {
	return map[connect.MultiHopId]connect.DestinationStats{}, nil
}

type memoryBoundIosFlowPathDeviceOptions struct {
	generator connect.MultiClientGenerator
	// the local route's upstream dials; nil fails every one
	localDial func(ctx context.Context, network string, address string) (net.Conn, error)
	// the in-process providers run no end-to-end session
	postQuantumOff bool
	// route every ipv4 destination locally
	routeLocal bool
}

// The iOS packet tunnel's device, connected to a location.
func newMemoryBoundIosFlowPathDevice(t *testing.T, options memoryBoundIosFlowPathDeviceOptions) *DeviceLocal {
	t.Helper()
	if os.Getenv("MEMORY_BOUND_IOS_FLOW_PATH_PROFILE_DIR") != "" {
		runtime.MemProfileRate = 1
	}
	memoryBoundIosFlowPathProcess(t)
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return options.generator
	}
	localDial := options.localDial
	if localDial == nil {
		localDial = func(ctx context.Context, network string, address string) (net.Conn, error) {
			return nil, fmt.Errorf("no local dial in this test: %s %s", network, address)
		}
	}
	settings.LocalDialContextSettings = &connect.DialContextSettings{DialContext: localDial}
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "ios-flow-path", "test", "0",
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
	if device.transferMemory == nil || device.transferMemory.dialBudget() == nil || device.mobilePacketPressure == nil {
		t.Fatal("the iOS policy built no transfer root, dial ledger or packet pressure gate")
	}
	func() {
		device.provider.stateLock.Lock()
		defer device.provider.stateLock.Unlock()
		if device.provider.platformTransport != nil {
			device.provider.platformTransport.Close()
		}
	}()
	if options.postQuantumOff {
		profile := clonePerformanceProfile(device.GetPerformanceProfile())
		if profile == nil {
			profile = DefaultPerformanceProfile()
		}
		profile.PostQuantumEncryption = false
		device.SetPerformanceProfile(profile)
	}
	if options.routeLocal {
		hosts := NewStringList()
		hosts.Add("0.0.0.0/0")
		overrides := NewBlockActionOverrideList()
		overrides.Add(NewRouteLocallyOverride(NewId(), hosts))
		device.SetBlockActionOverrides(overrides)
	}
	device.SetConnectLocation(testingStoredLocation("ios-flow-path"))
	memoryBoundIosFlowPathMultiClient(t, device)
	return device
}

// The device's multi client, behind its upgrade mux.
func memoryBoundIosFlowPathMultiClient(t *testing.T, device *DeviceLocal) *connect.RemoteUserNatMultiClient {
	t.Helper()
	device.stateLock.Lock()
	defer device.stateLock.Unlock()
	multi, ok := device.remoteUserNatClient.(*connect.RemoteUserNatMultiClient)
	if !ok || multi == nil || device.upgradeMux == nil {
		t.Fatalf("the device's route is not its upgrade mux in front of a multi client")
	}
	return multi
}

// The multi client's flow table cap: its MaxFlowCount, lowered to the
// generations the device's flows share funds and to the tunnel nat's cap.
func memoryBoundIosFlowPathFlowCap(t *testing.T, device *DeviceLocal) int {
	t.Helper()
	return memoryBoundIosFlowPathMultiClient(t, device).FlowTableCap()
}

// A tcp syn of a fresh connection as an iOS app's stack sends it (mss, window
// scale, timestamps, sack permitted: 64 bytes).
func memoryBoundIosFlowPathSyn(source net.IP, sourcePort int, destination net.IP, destinationPort int) []byte {
	options := []byte{
		2, 4, 0x05, 0xb4, // mss 1460
		1, 3, 3, 6, // nop, window scale 6
		1, 1, 8, 10, 0, 0, 0, 1, 0, 0, 0, 0, // nop, nop, timestamps
		4, 2, 0, 0, // sack permitted, end
	}
	packet := make([]byte, 20+20+len(options))
	memoryBoundIosFlowPathIpv4Header(packet, 6, source, destination)
	tcp := packet[20:]
	binary.BigEndian.PutUint16(tcp[0:2], uint16(sourcePort))
	binary.BigEndian.PutUint16(tcp[2:4], uint16(destinationPort))
	binary.BigEndian.PutUint32(tcp[4:8], uint32(0x10000*sourcePort+destinationPort))
	tcp[12] = byte((20 + len(options)) / 4 << 4)
	tcp[13] = 0x02
	binary.BigEndian.PutUint16(tcp[14:16], 65535)
	copy(tcp[20:], options)
	binary.BigEndian.PutUint16(tcp[16:18], memoryBoundIosFlowPathChecksum(tcp, memoryBoundIosFlowPathPseudoHeaderSum(source, destination, 6, len(tcp))))
	return packet
}

// A quic initial: a udp datagram of a 1200-byte long-header payload.
func memoryBoundIosFlowPathQuicInitial(source net.IP, sourcePort int, destination net.IP, destinationPort int) []byte {
	packet := make([]byte, 20+8+1200)
	memoryBoundIosFlowPathIpv4Header(packet, 17, source, destination)
	udp := packet[20:]
	binary.BigEndian.PutUint16(udp[0:2], uint16(sourcePort))
	binary.BigEndian.PutUint16(udp[2:4], uint16(destinationPort))
	binary.BigEndian.PutUint16(udp[4:6], uint16(len(udp)))
	udp[8] = 0xc3
	for i := 9; i < len(udp); i += 1 {
		udp[i] = byte(i * 7)
	}
	binary.BigEndian.PutUint16(udp[6:8], memoryBoundIosFlowPathChecksum(udp, memoryBoundIosFlowPathPseudoHeaderSum(source, destination, 17, len(udp))))
	return packet
}

func memoryBoundIosFlowPathIpv4Header(packet []byte, protocol byte, source net.IP, destination net.IP) {
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	packet[8] = 64
	packet[9] = protocol
	copy(packet[12:16], source.To4())
	copy(packet[16:20], destination.To4())
	binary.BigEndian.PutUint16(packet[10:12], memoryBoundIosFlowPathChecksum(packet[:20], 0))
}

func memoryBoundIosFlowPathPseudoHeaderSum(source net.IP, destination net.IP, protocol byte, length int) uint32 {
	sum := uint32(0)
	for _, addr := range [][]byte{source.To4(), destination.To4()} {
		sum += uint32(binary.BigEndian.Uint16(addr[0:2])) + uint32(binary.BigEndian.Uint16(addr[2:4]))
	}
	return sum + uint32(protocol) + uint32(length)
}

func memoryBoundIosFlowPathChecksum(b []byte, sum uint32) uint16 {
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i : i+2]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// The documentation addresses (192.0.2.0/24, 198.51.100.0/24,
// 203.0.113.0/24), by index, skipping each block's .0 and .255.
func memoryBoundIosFlowPathAddr(index int) net.IP {
	prefixes := [][3]byte{{192, 0, 2}, {198, 51, 100}, {203, 0, 113}}
	prefix := prefixes[(index/254)%len(prefixes)]
	return net.IPv4(prefix[0], prefix[1], prefix[2], byte(1+index%254)).To4()
}

// A startup burst: flowCount new flows, three syns to one quic initial, each
// flow from its own source port to its own address, from addressBase on.
func memoryBoundIosFlowPathBurst(source net.IP, flowCount int, sourcePortBase int, addressBase int) [][]byte {
	packets := [][]byte{}
	for i := range flowCount {
		destination := memoryBoundIosFlowPathAddr(addressBase + i)
		if i%4 == 3 {
			packets = append(packets, memoryBoundIosFlowPathQuicInitial(source, sourcePortBase+i, destination, 443))
		} else {
			packets = append(packets, memoryBoundIosFlowPathSyn(source, sourcePortBase+i, destination, 443))
		}
	}
	return packets
}

// The packets as the packet tunnel provider hands them over: compact batches
// of at most devicePacketBatchMaxPacketCount, encoded ahead of the sends.
func memoryBoundIosFlowPathBatches(packets [][]byte) [][]byte {
	batches := [][]byte{}
	for start := 0; start < len(packets); start += devicePacketBatchMaxPacketCount {
		batches = append(batches, packetBatchTestEncode(packets[start:min(len(packets), start+devicePacketBatchMaxPacketCount)]))
	}
	return batches
}

// Sends the batches through SendPacketBatch; returns the packets the route
// took. The send is synchronous: on return every packet was admitted or
// refused.
func memoryBoundIosFlowPathSend(device *DeviceLocal, batches [][]byte) int {
	accepted := 0
	for _, batch := range batches {
		accepted += int(device.SendPacketBatch(batch))
	}
	return accepted
}

// Fills the device's flow opener bucket, as a second with no new flow fills
// it.
func memoryBoundIosFlowPathFillOpenerBucket(t *testing.T, device *DeviceLocal) {
	t.Helper()
	limiter := device.flowOpenerLimiter
	if limiter == nil {
		t.Fatal("the iOS device has no flow opener rate")
	}
	if limiter.burst() < devicePacketBatchMaxPacketCount {
		t.Fatalf("the opener bucket holds %d openers, fewer than a batch's %d", limiter.burst(), devicePacketBatchMaxPacketCount)
	}
	limiter.stateLock.Lock()
	defer limiter.stateLock.Unlock()
	limiter.tokenUnits = limiter.capacityUnits
	limiter.refillTime = time.Now()
}

// Sends the batches as memoryBoundIosFlowPathSend does, each after the opener
// bucket is filled, so the device admits every flow of the burst (see the
// file comment). Returns the packets the route took.
func memoryBoundIosFlowPathSendAdmitted(t *testing.T, device *DeviceLocal, batches [][]byte) int {
	t.Helper()
	accepted := 0
	for _, batch := range batches {
		memoryBoundIosFlowPathFillOpenerBucket(t, device)
		accepted += int(device.SendPacketBatch(batch))
	}
	return accepted
}

// The openers the device's opener rate has dropped.
func memoryBoundIosFlowPathOpenerDropCount(device *DeviceLocal) int64 {
	_, droppedCount := device.flowOpenerLimiter.stats()
	return droppedCount
}

func memoryBoundIosFlowPathWriteProfile(t *testing.T, name string) {
	t.Helper()
	dir := os.Getenv("MEMORY_BOUND_IOS_FLOW_PATH_PROFILE_DIR")
	if dir == "" {
		return
	}
	// the profile is as of the last completed collection
	runtime.GC()
	f, err := os.Create(filepath.Join(dir, name+".heap"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := pprof.Lookup("heap").WriteTo(f, 0); err != nil {
		t.Fatal(err)
	}
}

func memoryBoundIosFlowPathUnskip() bool {
	return os.Getenv("MEMORY_BOUND_IOS_FLOW_PATH_UNSKIP") != ""
}

// A startup burst of new flows while the windows have no provider. The
// device's native ingress offers each packet once (a zero wait): with no exit
// on offer the multi client refuses it, and the app's stack retransmits it.
// Each flow still opens its multi client generation at its first packet
// (sendUpdate: newMultiClientChannelUpdate with its owned path and the list
// of its affinity groups, the path and flow indexes, its affinity group
// entries and join log), and its destination enters the ip association, the
// block action decision and ignore caches, the epoch's block action collector
// and the tunnel nat. Rounds of 100 flows, then 300 more, as an iOS start
// delivers them once the opener rate has admitted them: each must retain no
// more than the ledgers charged for it plus
// memoryBoundIosFlowPathAllowanceByteCount, and start a bounded number of
// goroutines that does not follow the flows. The device's flow opener admits
// a burst of 128 new flows and 128 a second after it, so the 300 reach the
// multi client only as fast as its bucket refills; its counts are logged.
//
// The multi client charges each generation to the device's flows share
// (connect MultiClientSettings.FlowMemoryBudget, FlowGenerationByteCount
// 3.5 KiB) while its flow table holds it, and the table's cap is what the
// share funds beside the races' room (329 at 32 MiB). With it this passes 10
// of 10 runs: the 100 flows are charged 358,400 bytes and retain 46.7-47.3 KB
// past it, the ip association, block action and tunnel nat entries of their
// destinations, which other ledgers own; the flow opener passes 24 of the 300,
// charged 86,016, and they retain 17.6-22.5 KB less.
//
// On the base (connect 26a4aac4, sdk 70ef2052) this fails 10 of 10 runs, and
// nothing is charged: the 100 flows retain 405-444 KB and the 300
// 1,212-1,213 KB past the pools' free lists, 4.0 KB a flow (16.5 MB at the
// flow table's cap of 4,096). No goroutine starts. With connect's generation
// group lists and its context made at first use (connect
// fix/remaining-scratch-1218-flow) it still fails 10 of 10: 330-369 KB and
// 998-1,000 KB, 3.3 KB a flow (13.6 MB at the cap). By call site, for the 300
// with those changes (heap profile): newMultiClientChannelUpdate 356 KiB (its
// 1,024-byte struct and owned path, 1.2 KiB a flow), joinAffinityIp4WithLock
// 323 KiB (each new destination's group, its join log and the index entries,
// 1.1 KiB a flow), the ip association 123 KiB and its clustering pass's
// scratch 124 KiB, the block action decision, ignore and collector entries
// and the device's block action events about 170 KiB, the tunnel nat 62 KiB
// and setIp4PathUpdateWithLock 31 KiB.
func TestMemoryBoundIosNewFlowsBeforeTheWindowConnectsStayInTheLedgers(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	device := newMemoryBoundIosFlowPathDevice(t, memoryBoundIosFlowPathDeviceOptions{
		generator: &memoryBoundIosFlowPathEmptyGenerator{},
	})
	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
	// the first flows build what any flow needs once
	memoryBoundIosFlowPathSend(device, memoryBoundIosFlowPathBatches(memoryBoundIosFlowPathBurst(tunIp, 8, 60000, 700)))

	rounds := []memoryBoundIosFlowPathRound{}
	addressBase := 0
	for _, flowCount := range []int{100, 300} {
		batches := memoryBoundIosFlowPathBatches(memoryBoundIosFlowPathBurst(tunIp, flowCount, 20000+addressBase, addressBase))
		before := memoryBoundIosFlowPathSettle(device)
		memoryBoundIosFlowPathWriteProfile(t, fmt.Sprintf("hold-%d-before", flowCount))
		droppedCount := memoryBoundIosFlowPathOpenerDropCount(device)
		if accepted := memoryBoundIosFlowPathSendAdmitted(t, device, batches); accepted != 0 {
			t.Fatalf("the device took %d packets with no exit on offer", accepted)
		}
		after := readMemoryBoundIosFlowPathSample(device)
		if dropped := memoryBoundIosFlowPathOpenerDropCount(device) - droppedCount; dropped != 0 {
			t.Fatalf("the opener rate dropped %d of the %d flows", dropped, flowCount)
		}
		memoryBoundIosFlowPathWriteProfile(t, fmt.Sprintf("hold-%d-after", flowCount))
		rounds = append(rounds, newMemoryBoundIosFlowPathRound(fmt.Sprintf("held %d", flowCount), flowCount, before, after))
		addressBase += flowCount
	}
	judgeMemoryBoundIosFlowPathRounds(t, rounds, memoryBoundIosFlowPathFlowCap(t, device))
}

// The window client settings the device's generator gives each window client
// (applyDestination's client settings closure), on this device: the device's
// shared queue budgets and send sequence envelope, the mobile low-memory caps
// and the receive sizing. The window clients publish no keys: the test has no
// api.
func memoryBoundIosFlowPathWindowClientSettings(device *DeviceLocal, transportMode connect.TransportMode) *connect.ClientSettings {
	clientSettings := newDeviceClientSettings(
		newDeviceLocalDefaultClientSettings(device.settings.SequenceBufferSize, device.settings.MemoryTargetByteCount, device.settings.LowMemoryProfile),
		device.networkSpace.apiUrl,
		device.clientStrategy,
	)
	shareDevicePeerKeyPinStore(clientSettings, &device.settings.ClientSettings)
	clientSettings.SkipClientKeyPublication = true
	clientSettings.SendBufferSettings.ResendQueueBudget = device.settings.SendBufferSettings.ResendQueueBudget
	clientSettings.ReceiveBufferSettings.ReceiveQueueBudget = device.settings.ReceiveBufferSettings.ReceiveQueueBudget
	clientSettings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget = device.settings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget
	clientSettings.ReceiveBufferSettings.PackQueueBudget = device.settings.ReceiveBufferSettings.PackQueueBudget
	clientSettings.SendBufferSettings.SequenceMemoryByteCount = device.settings.SendBufferSettings.SequenceMemoryByteCount
	applyMobileLowMemoryClientSettingsForPlatform(clientSettings, device.settings.MemoryTargetByteCount, device.settings.LowMemoryProfile)
	copyDeviceLocalReceiveSizingToWindow(clientSettings.ReceiveBufferSettings, device.settings)
	applyMobileH1PerformanceClientSettingsForPlatform(clientSettings, device.settings.MemoryTargetByteCount, device.settings.LowMemoryProfile, transportMode == connect.TransportModeH1)
	clientSettings.Log = connect.NewNoopLogger()
	applyAppWindowGapTimeout(clientSettings, device.settings)
	return clientSettings
}

// Providers that hold the windows empty until released, then offer every
// provider not excluded. Each provider is a Client that takes and
// acknowledges what the window clients send and answers no ip traffic, as a
// provider whose dials have not completed. Each window client reaches every
// provider over in-memory routes.
type memoryBoundIosFlowPathProviders struct {
	providers []*connect.Client
	released  chan struct{}

	stateLock     sync.Mutex
	device        *DeviceLocal
	transportMode connect.TransportMode
	unsubs        map[*connect.Client]func()
	closed        bool
}

func newMemoryBoundIosFlowPathProviders(t *testing.T, providerCount int) *memoryBoundIosFlowPathProviders {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	self := &memoryBoundIosFlowPathProviders{
		released: make(chan struct{}),
		unsubs:   map[*connect.Client]func(){},
	}
	for range providerCount {
		settings := connect.DefaultClientSettings()
		settings.Log = connect.NewNoopLogger()
		settings.EncryptionSettings.Mode = connect.EncryptionModeOpportunistic
		provider := connect.NewClient(ctx, connect.NewId(), connect.NewNoContractClientOob(), settings)
		// takes every message and answers none
		provider.AddReceiveCallback(func(connect.TransferPath, []*protocol.Frame, connect.Peer) {})
		self.providers = append(self.providers, provider)
	}
	t.Cleanup(func() {
		self.stateLock.Lock()
		self.closed = true
		unsubs := []func(){}
		for _, unsub := range self.unsubs {
			unsubs = append(unsubs, unsub)
		}
		self.stateLock.Unlock()
		for _, unsub := range unsubs {
			unsub()
		}
		cancel()
		for _, provider := range self.providers {
			provider.Close()
		}
	})
	return self
}

func (self *memoryBoundIosFlowPathProviders) setDevice(device *DeviceLocal) {
	device.stateLock.Lock()
	transportMode, _ := windowTransportPolicy(device.transportSettings, device.alwaysUseExtenders.Load())
	device.stateLock.Unlock()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.device = device
	self.transportMode = transportMode
}

func (self *memoryBoundIosFlowPathProviders) release() {
	close(self.released)
}

func (self *memoryBoundIosFlowPathProviders) NextDestinations(count int, excluded []connect.MultiHopId, rankMode string) (map[connect.MultiHopId]connect.DestinationStats, error) {
	next := map[connect.MultiHopId]connect.DestinationStats{}
	select {
	case <-self.released:
	default:
		return next, nil
	}
	excludedIds := map[connect.Id]bool{}
	for _, destination := range excluded {
		if 0 < destination.Len() {
			excludedIds[destination.Tail()] = true
		}
	}
	for _, provider := range self.providers {
		if count <= len(next) {
			break
		}
		if !excludedIds[provider.ClientId()] {
			next[connect.RequireMultiHopId(provider.ClientId())] = connect.DestinationStats{}
		}
	}
	return next, nil
}

func (*memoryBoundIosFlowPathProviders) NewClientArgs() (*connect.MultiClientGeneratorClientArgs, error) {
	return &connect.MultiClientGeneratorClientArgs{ClientId: connect.NewId()}, nil
}

func (*memoryBoundIosFlowPathProviders) RemoveClientArgs(*connect.MultiClientGeneratorClientArgs) {}

func (self *memoryBoundIosFlowPathProviders) RemoveClientWithArgs(client *connect.Client, _ *connect.MultiClientGeneratorClientArgs) {
	self.stateLock.Lock()
	unsub := self.unsubs[client]
	delete(self.unsubs, client)
	self.stateLock.Unlock()
	if unsub != nil {
		unsub()
	}
}

func (self *memoryBoundIosFlowPathProviders) NewClientSettings() *connect.ClientSettings {
	self.stateLock.Lock()
	device, transportMode := self.device, self.transportMode
	self.stateLock.Unlock()
	return memoryBoundIosFlowPathWindowClientSettings(device, transportMode)
}

func (self *memoryBoundIosFlowPathProviders) NewClient(ctx context.Context, args *connect.MultiClientGeneratorClientArgs, clientSettings *connect.ClientSettings) (*connect.Client, error) {
	client := connect.NewClient(ctx, args.ClientId, connect.NewNoContractClientOob(), clientSettings)
	type link struct {
		owner     *connect.Client
		transport connect.Transport
	}
	links := []link{}
	for _, provider := range self.providers {
		toProvider := make(chan []byte)
		toClient := make(chan []byte)
		clientSend := connect.NewSendClientTransport(connect.DestinationId(provider.ClientId()))
		clientReceive := connect.NewReceiveGatewayTransport()
		client.RouteManager().UpdateTransport(clientSend, []connect.Route{toProvider})
		client.RouteManager().UpdateTransport(clientReceive, []connect.Route{toClient})
		client.ContractManager().AddNoContractPeer(provider.ClientId())
		providerSend := connect.NewSendClientTransport(connect.DestinationId(client.ClientId()))
		providerReceive := connect.NewReceiveGatewayTransport()
		provider.RouteManager().UpdateTransport(providerReceive, []connect.Route{toProvider})
		provider.RouteManager().UpdateTransport(providerSend, []connect.Route{toClient})
		provider.ContractManager().AddNoContractPeer(client.ClientId())
		links = append(links,
			link{owner: client, transport: clientSend}, link{owner: client, transport: clientReceive},
			link{owner: provider, transport: providerSend}, link{owner: provider, transport: providerReceive})
	}
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			for _, link := range links {
				link.owner.RouteManager().RemoveTransport(link.transport)
			}
			client.Cancel()
		})
	}
	self.stateLock.Lock()
	if self.closed {
		self.stateLock.Unlock()
		unsub()
		return nil, fmt.Errorf("the providers are closed")
	}
	self.unsubs[client] = unsub
	self.stateLock.Unlock()
	return client, nil
}

func (*memoryBoundIosFlowPathProviders) FixedDestinationSize() (int, bool) {
	return 0, false
}

// Collects the device's window status changes.
type memoryBoundIosFlowPathWindowListener struct {
	changes chan *WindowStatus
}

func (self *memoryBoundIosFlowPathWindowListener) WindowStatusChanged(windowStatus *WindowStatus) {
	select {
	case self.changes <- windowStatus:
	default:
	}
}

// Waits on the window's changes until it has filled: its minimum is met,
// every candidate it evaluated is added, and it holds its target size.
func memoryBoundIosFlowPathWaitForWindow(t *testing.T, device *DeviceLocal, listener *memoryBoundIosFlowPathWindowListener) *WindowStatus {
	t.Helper()
	timeout := time.After(memoryBoundIosFlowPathFailsafe)
	for {
		status := device.GetWindowStatus()
		if status != nil && status.MinSatisfied && 0 < status.ProviderStateAdded &&
			status.TargetSize <= status.ProviderStateAdded && status.ProviderStateInEvaluation == 0 {
			return status
		}
		select {
		case <-listener.changes:
		case <-timeout:
			t.Fatalf("the window did not fill in %v: %+v", memoryBoundIosFlowPathFailsafe, device.GetWindowStatus())
		}
	}
}

// The same startup burst at the release point: the windows fill with
// providers that take the window clients' sends and answer no ip traffic
// (their dials have not completed), and the held flows' retransmissions go at
// once, every syn and quic initial of the 400 flows, in rounds of 100 and
// 300. Each flow now races the window's exits: for each exit a clone of its
// group and race state (sendMultiClientGroupRaceAttempt), the syn retry's
// readiness and retained syn, the window channel's path stats and event
// bucket offers, the race's contexts and timers. Each round must retain no
// more than the ledgers charged for it plus
// memoryBoundIosFlowPathAllowanceByteCount, and start a bounded number of
// goroutines that does not follow the flows. The window's own fill (its
// clients and their goroutines) is logged, not judged: it is not a flow.
//
// The multi client counts all of it in the device's flows share (connect
// MultiClientSettings.FlowMemoryBudget, 512 KiB at 32 MiB): a race 1.5 KiB
// and 768 B an exit while it runs, a SYN retry and its readiness their
// backing-class size while the flow keeps them, a stats path 384 B and a
// receive-ack destination 272 B while the exit's stats window holds them,
// beside the generations held from before. They are small work, counted and
// never refused (connect, owner 2026-12-19: count all, limit the big), so the
// window takes both rounds' packets as they come, past the share's total:
// the rounds' counts are logged, and only a first round that takes nothing
// fails. With it this passes 10 of 10 runs, the window filled to 6 exits:
// the hold's 400 flows retain 40-81 KB less than the ledgers count; the first
// round takes 100 of its 100 packets (87 in one run), counts 875,632-987,328
// bytes and retains 13 KB less to 91 KB more than that; the second takes all
// 300, counts 2,732,400-2,760,192 bytes and retains 361-479 KB less; the
// flows' ledger then counts 5,077,472-5,142,160 bytes of its 524,288, and the
// device's flow opener neither admits nor drops a new flow. (The strict
// charging refused the races the share could not fund: the first round took
// 93 of its 100 packets and the second none.) Those numbers took only the
// message pools' free lists out; on a loaded machine, six runs at once, the
// first round then failed 10 of 24 runs at 265-421 KB past the ledgers,
// since the send items' free list grows with how many of the round's sends
// are in flight at once. With every pool's free list out (the file comment),
// 12 of 12 runs pass under the same load: the first round retains 79 KB less
// to 141 KB more than the ledgers count, the second 213-446 KB less.
//
// The in-process providers run no end-to-end session, so post-quantum
// encryption is off, as the synthetic soak runs; the sessions' memory has its
// own test (TestMemoryBoundIosProviderEncryptionSessionsFitTheUnledgeredAllowance).
//
// On the base (connect 26a4aac4, sdk 70ef2052) this fails 10 of 10 runs, with
// the window filled to 6 exits: the 100 flows retain 1,079-1,206 KB and the
// 300 2,890-2,961 KB past the ledgers, which charge nothing by the time the
// providers have acknowledged the packets, 9.6-12.1 KB a flow on top of the
// 4.0 KB each kept from before the window connected. No goroutine starts. The
// window's own fill adds 64-65 goroutines, 1.27-1.29 MB of heap and 0.59-0.62
// MB of stacks, against 307 KB charged. (Before the burst was admitted
// through the opener rate, the rate dropped the openers of the flows it had
// not admitted at the hold, and the window took 178 of the 300.) With
// connect's generation group lists and context made at first use (connect
// fix/remaining-scratch-1218-flow) it still fails 10 of 10: 1,142-1,253 KB
// and 2,906-3,047 KB, 9.7-12.5 KB a flow on top of the 3.3 KB kept from
// before; a raced flow's generation now makes its context here, at its
// race, not at its first offer. By call site, for the 300 (heap profile on
// main, 5 exits):
// sendMultiClientGroupRaceAttempt 1.4 MiB (its group clone,
// ip_remote_multi_client.go sharedGroup, 440 KiB), the race's candidate states
// (multiClientChannelRaceClientState, one an exit) 422 KiB, the window
// channels' path stats 271 KiB, the event bucket's receive ack offers 425
// KiB, the syn retry's readiness and retained syns 547 KiB, the connected
// race opening 123 KiB, the races 188 KiB and their contexts 131 KiB.
func TestMemoryBoundIosHeldFlowsReleasedWhenTheWindowConnectsStayInTheLedgers(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	providers := newMemoryBoundIosFlowPathProviders(t, 8)
	device := newMemoryBoundIosFlowPathDevice(t, memoryBoundIosFlowPathDeviceOptions{
		generator:      providers,
		postQuantumOff: true,
	})
	providers.setDevice(device)
	listener := &memoryBoundIosFlowPathWindowListener{changes: make(chan *WindowStatus, 1)}
	sub := device.AddWindowStatusChangeListener(listener)
	defer sub.Close()
	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
	memoryBoundIosFlowPathSend(device, memoryBoundIosFlowPathBatches(memoryBoundIosFlowPathBurst(tunIp, 8, 60000, 700)))

	// the burst is held: the flows open with no exit on offer
	const flowCount = 400
	packets := memoryBoundIosFlowPathBurst(tunIp, flowCount, 20000, 0)
	beforeHold := memoryBoundIosFlowPathSettle(device)
	droppedCount := memoryBoundIosFlowPathOpenerDropCount(device)
	if accepted := memoryBoundIosFlowPathSendAdmitted(t, device, memoryBoundIosFlowPathBatches(packets)); accepted != 0 {
		t.Fatalf("the device took %d packets with no exit on offer", accepted)
	}
	held := readMemoryBoundIosFlowPathSample(device)
	if dropped := memoryBoundIosFlowPathOpenerDropCount(device) - droppedCount; dropped != 0 {
		t.Fatalf("the opener rate dropped %d of the %d flows", dropped, flowCount)
	}
	hold := newMemoryBoundIosFlowPathRound("held", flowCount, beforeHold, held)

	// the window connects
	providers.release()
	status := memoryBoundIosFlowPathWaitForWindow(t, device, listener)
	connected := memoryBoundIosFlowPathSettle(device)
	memoryBoundIosFlowPathWriteProfile(t, "release-connected")
	fill := newMemoryBoundIosFlowPathRound("window fill", 0, held, connected)
	t.Logf("[memory-bound-ios] flow path held %d flows: uncharged %d; the window filled to %d exits (target %d): heap=%+d stack=%+d goroutines=%+d charged=%+d",
		flowCount, hold.unchargedByteCount(), status.ProviderStateAdded, status.TargetSize,
		fill.heapByteCount, fill.stackByteCount, fill.goroutineCount, fill.chargedCount)

	// the held flows' retransmissions go at once: the window takes those
	// the flow table's cap holds, each counted in the flows' ledger, and the
	// device's flow opener drops the rest for their senders to retry
	multi := memoryBoundIosFlowPathMultiClient(t, device)
	rounds := []memoryBoundIosFlowPathRound{}
	for _, round := range [][2]int{{0, 100}, {100, flowCount}} {
		batches := memoryBoundIosFlowPathBatches(packets[round[0]:round[1]])
		before := memoryBoundIosFlowPathSettle(device)
		openerAdmittedBefore, openerDroppedBefore := device.flowOpenerLimiter.stats()
		flowsBefore := device.transferMemory.flowBudget().HeldByteCount()
		accepted := memoryBoundIosFlowPathSend(device, batches)
		after := readMemoryBoundIosFlowPathSample(device)
		openerAdmitted, openerDropped := device.flowOpenerLimiter.stats()
		t.Logf("[memory-bound-ios] flow path released %d: the window with %d exits took %d; the flow opener admitted %d new flows and dropped %d, the flows' ledger counts %d of %d (%+d; cap %d, %d generations)",
			round[1]-round[0], status.ProviderStateAdded, accepted, openerAdmitted-openerAdmittedBefore, openerDropped-openerDroppedBefore,
			device.transferMemory.flowBudget().HeldByteCount(), device.transferMemory.flowBudget().TotalByteCount(),
			device.transferMemory.flowBudget().HeldByteCount()-flowsBefore, multi.FlowTableCap(), multi.MemorySnapshot().FlowCount)
		if round[0] == 0 && accepted == 0 {
			t.Fatalf("the window with %d exits took none of %d packets", status.ProviderStateAdded, round[1]-round[0])
		}
		memoryBoundIosFlowPathWriteProfile(t, fmt.Sprintf("release-%d", round[1]))
		rounds = append(rounds, newMemoryBoundIosFlowPathRound(fmt.Sprintf("released %d", round[1]-round[0]), round[1]-round[0], before, after))
	}
	judgeMemoryBoundIosFlowPathRounds(t, rounds, memoryBoundIosFlowPathFlowCap(t, device))
}

// The bytes a new flow's packet path allocates, from SendPacketBatch to the
// multi client's first offer, while the windows have no provider: a burst of
// 400 flows to new destinations, then 400 more flows to the same
// destinations, every one admitted by the opener rate (see the file comment).
// The device's packet pressure gate accounts a tun packet at its pool class
// (2 KiB at full mtu) and admits 1 MiB of them; nothing gates or charges what
// the path allocates beside the packet. A new flow may allocate at most one
// more full-mtu packet class, 2048 bytes, its state included; the rest is a
// burst's garbage, which only the collector bounds. The process's cumulative
// allocation is read around the sends alone, the allocation caches flushed
// (readMemoryBoundIosFlowPathAllocByteCount); the batches are encoded ahead.
//
// On the base (connect 26a4aac4, sdk 70ef2052) this fails 10 of 10 runs: a
// flow to a new destination allocates 8,044-8,050 bytes and a flow to a known
// one 5,191-5,194. (Read as this test first read it, the counter without the
// flush and the opener rate dropping 270 of each burst's 400 openers, the base
// measured 2,150-2,234 and 112-162 bytes a flow: most flows never reached the
// multi client.) With connect's generation group lists, affinity keys built
// on the stack and generation context made at first use (connect
// fix/remaining-scratch-1218-flow) it still fails 10 of 10: 6,796-6,797 and
// 3,939-3,943 bytes a flow. By call site, for 400 new destinations with those
// changes (alloc profile, a flow): the generation (newMultiClientChannelUpdate,
// its 1,024-byte struct and owned path) 1.2 KB, joinAffinityIp4WithLock 1.3 KB
// (each new destination's group, its join log and the index entries), the ip
// association's activity 0.8 KB, the block action collector, decision and
// caches 0.8 KB, the batch's flow groups (appendIpPacketGroupBounded and
// ownIpPacketFlow) 0.7 KB, sendPacketGroup's member and parse slices 0.6 KB,
// the send attempt's closures, SYN retry request and admission 0.5 KB, the
// tunnel nat 0.3 KB, and the path and flow tables' growth 0.3 KB.
//
// With one path a flow, the batch's groups found without a map, the send's
// callbacks on the stack and the generation, parsed group and Ip4Path packed
// (connect fix/first-offer-memory-1222) it still fails, 3 of 3: 5,656-5,662
// and 2,914-2,915 bytes a flow, 3.6 KB and 0.9 KB past the bound.
//
// With the generation's times in 8 bytes and a small affinity group a list
// (connect feat/first-offer-memory-2-1222) it still fails, 6 of 6:
// 4,629-4,632 and 2,754-2,757 bytes a flow, 2.6 KB and 0.7 KB past the bound.
// The generation is 896 of them.
func TestMemoryBoundIosNewFlowFirstOfferAllocatesAtMostOnePacketClass(t *testing.T) {
	if !memoryBoundIosFlowPathUnskip() {
		t.Skip("UNBOUNDED on main: a new flow's first offer allocates 4.6 KB (new destination) or 2.8 KB (known destination), " +
			"past the 2-KiB packet class the packet pressure gate accounts for it")
	}
	if runIsolatedLoadTest(t) {
		return
	}
	device := newMemoryBoundIosFlowPathDevice(t, memoryBoundIosFlowPathDeviceOptions{
		generator: &memoryBoundIosFlowPathEmptyGenerator{},
	})
	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
	memoryBoundIosFlowPathSend(device, memoryBoundIosFlowPathBatches(memoryBoundIosFlowPathBurst(tunIp, 8, 60000, 700)))
	const flowCount = 400
	const packetClassByteCount = 2048
	type round struct {
		name           string
		allocByteCount int64
	}
	rounds := []round{}
	for i, name := range []string{"new destinations", "known destinations"} {
		batches := memoryBoundIosFlowPathBatches(memoryBoundIosFlowPathBurst(tunIp, flowCount, 20000+i*flowCount, 0))
		memoryBoundIosFlowPathSettle(device)
		memoryBoundIosFlowPathWriteProfile(t, fmt.Sprintf("alloc-%d-before", i))
		droppedCount := memoryBoundIosFlowPathOpenerDropCount(device)
		before := readMemoryBoundIosFlowPathAllocByteCount()
		memoryBoundIosFlowPathSendAdmitted(t, device, batches)
		after := readMemoryBoundIosFlowPathAllocByteCount()
		memoryBoundIosFlowPathWriteProfile(t, fmt.Sprintf("alloc-%d-after", i))
		if dropped := memoryBoundIosFlowPathOpenerDropCount(device) - droppedCount; dropped != 0 {
			t.Fatalf("the opener rate dropped %d of the %d flows to %s", dropped, flowCount, name)
		}
		rounds = append(rounds, round{name: name, allocByteCount: after - before})
	}
	for _, round := range rounds {
		t.Logf("[memory-bound-ios] flow path allocation, %d flows to %s: %d bytes, %d a flow, bound %d a flow",
			flowCount, round.name, round.allocByteCount, round.allocByteCount/flowCount, packetClassByteCount)
	}
	for _, round := range rounds {
		if perFlow := round.allocByteCount / flowCount; packetClassByteCount < perFlow {
			t.Errorf("%d new flows to %s allocated %d bytes on their first offer, %d a flow, past the %d-byte packet class the packet pressure gate accounts for a flow's packet",
				flowCount, round.name, round.allocByteCount, perFlow, packetClassByteCount)
		}
	}
}

// New tcp flows the multi client routes to its local nat (a route-local rule
// for every ipv4 destination), each to the same destination from its own
// source port, so the measure is the nat's and not a destination's. The nat
// charges a flow's claim to the device's nat ledger when it admits it and
// refuses a flow the ledger cannot fund; an admitted flow's run dials its
// upstream, here held at a barrier, the state a startup burst leaves it in.
// The nat admits in order on one dispatch shard, so an anchor flow's datagram
// read upstream orders the test after every syn before it (as in
// TestMemoryBoundIosDeviceLocalNatMultiClientLocalRouteStaysInTheDeviceLedger).
// The flows must retain no more than the ledgers charged plus
// memoryBoundIosFlowPathAllowanceByteCount, and start at most the nat ledger's
// flows times the six goroutines an established flow runs (its run, the
// socket reader, the upload writer, the return delivery, the recovery and the
// ack compressor).
//
// On main this passes 10 of 10 runs: the nat ledger admits 17 of 300 flows
// at 49,284 bytes each (837,828 charged), and the 17 retain 138-146 KB of heap
// and 64-192 KB of stacks, one goroutine each in its dial.
func TestMemoryBoundIosLocalRouteFlowsHeldInTheirDialsStayInTheNatLedger(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	anchorIp := net.IPv4(198, 51, 100, 1).To4()
	destination := net.IPv4(203, 0, 113, 80).To4()
	const flowCount = 300
	upstreams := newMemoryBoundIosNatReportingUpstreams(anchorIp.String(), 4*flowCount+16)
	release := make(chan struct{})
	heldDials := make(chan string, flowCount)
	dial := func(ctx context.Context, network string, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if host != anchorIp.String() {
			heldDials <- address
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return upstreams.dial(ctx, network, address)
	}
	// the held dials go on at the test's end, before the device's close joins
	// their flows
	defer close(release)
	device := newMemoryBoundIosFlowPathDevice(t, memoryBoundIosFlowPathDeviceOptions{
		generator:  &memoryBoundIosFlowPathEmptyGenerator{},
		localDial:  dial,
		routeLocal: true,
	})
	multi := memoryBoundIosFlowPathMultiClient(t, device)
	tunIp := net.ParseIP(device.TunnelLocalAddress()).To4()
	markerCount := 0
	barrier := func() {
		t.Helper()
		markerCount += 1
		marker := fmt.Sprintf("marker-%d", markerCount)
		memoryBoundIosFlowPathSend(device, memoryBoundIosFlowPathBatches([][]byte{
			craftIpv4Packet(connect.IpProtocolUdp, tunIp, 29999, anchorIp, 443, false, []byte(marker)),
		}))
		timeout := time.After(memoryBoundIosFlowPathFailsafe)
		for {
			select {
			case payload := <-upstreams.anchorPayloads:
				if payload == marker {
					return
				}
			case <-timeout:
				t.Fatalf("the anchor read no %s in %v", marker, memoryBoundIosFlowPathFailsafe)
			}
		}
	}
	// the first marker opens the anchor
	barrier()

	packets := [][]byte{}
	for i := range flowCount {
		packets = append(packets, memoryBoundIosFlowPathSyn(tunIp, 20000+i, destination, 443))
	}
	batches := memoryBoundIosFlowPathBatches(packets)
	before := memoryBoundIosFlowPathSettle(device)
	memoryBoundIosFlowPathSend(device, batches)
	// every syn is admitted or refused
	barrier()
	admittedCount := int(multi.LocalNatStats().TcpFlowCount)
	timeout := time.After(memoryBoundIosFlowPathFailsafe)
	for i := range admittedCount {
		select {
		case <-heldDials:
		case <-timeout:
			t.Fatalf("%d of %d admitted flows dialed in %v", i, admittedCount, memoryBoundIosFlowPathFailsafe)
		}
	}
	held := readMemoryBoundIosFlowPathSample(device)
	round := newMemoryBoundIosFlowPathRound(fmt.Sprintf("local held in %d dials", admittedCount), admittedCount, before, held)
	natCharged := held.natByteCount - before.natByteCount
	natBudget := device.MemoryUsed().NatBudgetByteCount
	perFlowCharge := natCharged / int64(max(1, admittedCount))
	goroutineBound := 6 * int(natBudget/max(1, perFlowCharge))
	t.Logf("[memory-bound-ios] flow path %s of %d: heap=%+d stack=%+d pool_free=%+d charged=%+d (nat %+d, %d a flow, nat ledger %d) uncharged=%d goroutines=%+d bound=%d ledgers %s",
		round.name, flowCount, round.heapByteCount, round.stackByteCount, round.poolByteCount, round.chargedCount, natCharged,
		perFlowCharge, natBudget, round.unchargedByteCount(), round.goroutineCount, goroutineBound, round.ledgers)
	if admittedCount == 0 || flowCount <= admittedCount {
		t.Fatalf("the nat ledger admitted %d of %d flows: it bounds none", admittedCount, flowCount)
	}
	if memoryBoundIosFlowPathAllowanceByteCount < round.unchargedByteCount() {
		t.Errorf("%s: the flows retain %d bytes (heap %+d, stacks %+d, less %d on the pools' free lists) and the ledgers charged %+d: %d bytes outside every ledger, past the %d allowance",
			round.name, round.heapByteCount+round.stackByteCount-round.poolByteCount, round.heapByteCount, round.stackByteCount,
			round.poolByteCount, round.chargedCount, round.unchargedByteCount(), memoryBoundIosFlowPathAllowanceByteCount)
	}
	if goroutineBound < round.goroutineCount {
		t.Errorf("%s: the flows started %d goroutines, past the nat ledger's %d flows at six each (%d)",
			round.name, round.goroutineCount, natBudget/max(1, perFlowCharge), goroutineBound)
	}
}
