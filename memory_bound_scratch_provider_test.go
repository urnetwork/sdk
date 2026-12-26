package sdk

// Memory bounds of the scratch the provider and the local route allocate in
// the iOS packet tunnel at 32/32. The extension is killed near a 50-MiB
// footprint, and the ledgers charge only what an owner holds on purpose
// (owner 2026-12-17: "the budget can't work if it doesn't count the real
// memory usage", "We need memory bounds tests for all the scratch"). These
// are the bar for the fix that has every operation reserve its measured
// scratch and goroutine stacks before it starts.
//
// The area: the local route (the provider's fallback nat and the multi
// client's local nat, built by providerLocalUserNatSettingsForProfile on the
// device's nat ledger), the provider (the exit nat and RemoteUserNatProvider
// the device's ensureRemoteUserNatProviderWithLock builds, with the provider
// client's settings and budgets), and the tunnel nat. A phone carries no
// extender role (device_local_extender_mobile.go), so there is none to bound.
//
// Each test runs in a fresh process of this binary (runProviderScratchTest), so
// goroutines earlier tests left behind neither allocate in its window nor
// hold heap in its readings. Two kinds:
//   - an operation's allocation: the heap bytes one run of it allocates,
//     exact (ReadMemStats), over count runs after warm runs, must be within
//     the ledger bytes it reserves (cumulative, so a claim taken and given
//     back counts);
//   - a held load: N operations held at a barrier, then a collection; the
//     live heap and goroutine stacks they add must be within what the ledgers
//     hold for them plus a fixed allowance, and their goroutines within a
//     count derived from those charges, however many were offered. Where a
//     ledger can refuse, more is offered than it admits.
//
// Every operation here is charged its measured heap and goroutine stacks: a
// nat flow its state and its goroutines' stacks (connect TcpBufferSettings,
// UdpBufferSettings), a tunnel nat flow its state and its tables' entries
// (connect TunnelNatSettings, on the device's tunnel nat share).

import (
	"net"
	"net/netip"
	"strconv"
	"testing"

	"github.com/urnetwork/connect"
)

// What a held load's readings move by that no operation owns, 80 KiB:
//   - heap, 16 KiB: goroutine descriptors (about 440 bytes each) that the
//     scheduler either reuses from its free list or allocates, the doubling
//     of the nats' flow and source maps, the timer heap and the fixture's own
//     barrier values. Over ten fresh processes each load's heap reading
//     spread by at most 15.7 KB (providerScratchReadHeld collects twice, so
//     no pool's victim cache is counted).
//   - stacks, 64 KiB: stacks are counted in 32-KiB spans that several small
//     stacks share, so a reading moves in 32-KiB steps whether or not a
//     goroutine was added. A load that adds no goroutine read -32 to +64 KiB
//     (local route udp flows in flight, tunnel nat flows held).
const providerScratchInFlightAllowance = (16 + 64) * 1024

// The processors a test's process runs on: one, so that a reading is the same
// on any host, as for the device's scratch (scratchDeviceProcessorCount). The
// runtime hands out goroutine stacks from 32-KiB spans it keeps for each
// processor, and all of a span counts as stacks while one stack in it is in
// use. So the same goroutines read more the more processors they started on:
// four downloads' 24 goroutines 96 KiB of stacks on 1 processor, 64 to 192 on
// an iPhone's 6 and 64 to 288 on 10, the most an iPad has.
//
// The median of each load is the same on 1 and 6 processors, within 5% of its
// bound. In 30 runs of each test, no load went past 0.90 of its bound on 1
// processor, 0.92 on 6 and 1.01 on 10.
const providerScratchProcessorCount = 1

// Runs the calling test's body in a process of its own (runIsolatedLoadTest),
// on providerScratchProcessorCount processors, and reports whether the caller
// should return because that process ran it.
func runProviderScratchTest(t *testing.T) bool {
	t.Helper()
	return runIsolatedLoadTestWithEnv(t, "GOMAXPROCS="+strconv.Itoa(providerScratchProcessorCount))
}

// A loopback peer's own cost for each connection it accepts and holds: the
// net.TCPConn, its netFD and poll.FD, and the two addresses, about 0.5 KiB.
// The peer serves a held connection with no goroutine of its own.
const providerScratchPeerConnectionAllowance = 1024

// The stack each goroutine an operation holds must be charged at least: the
// stack the collector leaves a goroutine of these paths (4.5-6.7 KiB on
// average over the local route's established TCP flows), rounded down to a
// page.
const providerScratchGoroutineStackByteCount = 4 * 1024

// The most goroutines a held load's charges pay for. The charges are bounded
// by the ledgers, so this count is too, however many operations were offered.
func providerScratchGoroutineBound(chargedBytes int64) int {
	return int(max(0, chargedBytes) / providerScratchGoroutineStackByteCount)
}

// A new UDP flow on the local route: its datagram, the flow's socket and
// registration with the shared reader, and the echo's return.
func TestMemoryBoundScratchProviderLocalRouteUdpFlowOpenAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 4, 16
	route := newProviderScratchLocalRoute(t, 1+warmCount+count, nil)
	echo := newProviderScratchUdpPeer(t, false, 1)
	payload := make([]byte, 64)
	port := providerScratchFirstPort + 1
	open := func(int) {
		providerScratchSendOwned(t, route.send, providerScratchUdp4Packet(port, echo.port, payload), "a new flow's datagram")
		route.returns.next(t, port, "the new flow's echo")
		port += 1
	}
	for index := range warmCount {
		open(index)
	}
	measureProviderScratchPerOp(route.ios, count, open).check(t, "local route udp flow open", 0)
}

// One datagram and its echo on an open local-route UDP flow.
func TestMemoryBoundScratchProviderLocalRouteUdpDatagramAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 16, 256
	route := newProviderScratchLocalRoute(t, 2, nil)
	echo := newProviderScratchUdpPeer(t, false, 1)
	payload := make([]byte, 512)
	port := providerScratchFirstPort + 1
	roundTrip := func(int) {
		providerScratchSendOwned(t, route.send, providerScratchUdp4Packet(port, echo.port, payload), "a datagram")
		route.returns.next(t, port, "the datagram's echo")
	}
	for index := range warmCount {
		roundTrip(index)
	}
	measureProviderScratchPerOp(route.ios, count, roundTrip).check(t, "local route udp datagram", 0)
}

// Local-route UDP flows held with a datagram each at a peer that has not
// answered, more offered than the nat ledger admits: about 270 at a flow's
// 4-KiB claim (connect UdpBufferSettings.FlowMemoryByteCount). They share the
// nat's readers, so they add no goroutine.
func TestMemoryBoundScratchProviderLocalRouteUdpFlowsInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const offered = 384
	route := newProviderScratchLocalRoute(t, 2+offered, nil)
	echo := newProviderScratchUdpPeer(t, false, 1)
	held := newProviderScratchUdpPeer(t, true, offered)
	payload := make([]byte, 64)
	// one flow kept from before the baseline starts the shared readers
	warmPort := providerScratchFirstPort + 1
	providerScratchSendOwned(t, route.send, providerScratchUdp4Packet(warmPort, echo.port, payload), "the warm flow's datagram")
	route.returns.next(t, warmPort, "the warm flow's echo")
	baseFlowCount := route.nat.FlowStats().UdpFlowCount

	baseline := beginProviderScratchInFlight(route.ios)
	for index := range offered {
		providerScratchOffer(route.send, providerScratchUdp4Packet(warmPort+1+index, held.port, payload))
	}
	route.fence(t)
	admitted := int(route.nat.FlowStats().UdpFlowCount - baseFlowCount)
	for range admitted {
		providerScratchWait(t, held.arrived, "a held flow's datagram at the peer")
	}
	result := baseline.end(route.ios, offered, admitted)
	result.check(t, "local route udp flows in flight", providerScratchInFlightAllowance, providerScratchGoroutineBound(result.chargedBytes))
	if admitted == offered {
		t.Errorf("the nat ledger admitted all %d flows offered; the bound must offer more than it admits", offered)
	}
}

// A new TCP flow on the local route: its SYN, the dial, the flow's workers,
// the SYN-ACK and the ACK that establishes it. Every flow opened stays open,
// ten in all, within the 17 the nat ledger holds at a flow's lifetime claim
// with its goroutines' stacks (connect TcpBufferSettings.FlowStackByteCount).
func TestMemoryBoundScratchProviderLocalRouteTcpFlowOpenAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 2, 8
	route := newProviderScratchLocalRoute(t, 1+warmCount+count, nil)
	peer := newProviderScratchTcpPeer(t, true, warmCount+count)
	port := providerScratchFirstPort + 1
	open := func(int) {
		providerScratchTcpOpen(t, route.send, route.returns, port, peer.port)
		providerScratchWait(t, peer.accepted, "the peer's accept")
		port += 1
	}
	for index := range warmCount {
		open(index)
	}
	measureProviderScratchPerOp(route.ios, count, open).check(t, "local route tcp flow open", providerScratchPeerConnectionAllowance)
}

// One 512-byte segment and its echo on an established local-route TCP flow,
// with the ACKs that keep it moving.
func TestMemoryBoundScratchProviderLocalRouteTcpSegmentAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 16, 128
	route := newProviderScratchLocalRoute(t, 2, nil)
	peer := newProviderScratchTcpPeer(t, false, 1)
	flow := providerScratchTcpOpen(t, route.send, route.returns, providerScratchFirstPort+1, peer.port)
	providerScratchWait(t, peer.accepted, "the peer's accept")
	payload := make([]byte, 512)
	echo := func(int) {
		providerScratchTcpEcho(t, route.send, route.returns, flow, payload)
	}
	for index := range warmCount {
		echo(index)
	}
	measureProviderScratchPerOp(route.ios, count, echo).check(t, "local route tcp segment", 0)
}

// Local-route TCP flows whose dials are held at the device's local dial seam,
// more SYNs offered than the nat ledger admits.
func TestMemoryBoundScratchProviderLocalRouteTcpDialsInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const offered = 64
	dials := newProviderScratchHeldDials(1, offered+1)
	route := newProviderScratchLocalRoute(t, 2+offered, dials.settings())
	t.Cleanup(dials.open)
	peer := newProviderScratchTcpPeer(t, true, offered+1)
	// one flow, through the dial that passes, kept from before the baseline
	warmPort := providerScratchFirstPort + 1
	providerScratchTcpOpen(t, route.send, route.returns, warmPort, peer.port)
	providerScratchWait(t, peer.accepted, "the warm flow's accept")
	baseFlowCount := route.nat.FlowStats().TcpFlowCount

	baseline := beginProviderScratchInFlight(route.ios)
	for index := range offered {
		providerScratchOffer(route.send, providerScratchTcp4Packet(warmPort+1+index, peer.port, providerScratchTcpIsn, 0, providerScratchTcpSyn, nil))
	}
	route.fence(t)
	admitted := int(route.nat.FlowStats().TcpFlowCount - baseFlowCount)
	for range admitted {
		providerScratchWait(t, dials.started, "a held dial")
	}
	result := baseline.end(route.ios, offered, admitted)
	result.check(t, "local route tcp dials in flight", providerScratchInFlightAllowance, providerScratchGoroutineBound(result.chargedBytes))
	if admitted == offered {
		t.Errorf("the nat ledger admitted all %d SYNs offered; the bound must offer more than it admits", offered)
	}
}

// Established local-route TCP flows held idle at a peer that reads nothing,
// more SYNs offered than the nat ledger admits.
func TestMemoryBoundScratchProviderLocalRouteTcpFlowsInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const offered = 64
	route := newProviderScratchLocalRoute(t, 2+offered, nil)
	peer := newProviderScratchTcpPeer(t, true, offered+1)
	warmPort := providerScratchFirstPort + 1
	providerScratchTcpOpen(t, route.send, route.returns, warmPort, peer.port)
	providerScratchWait(t, peer.accepted, "the warm flow's accept")
	route.returns.drainSynAcks()
	baseFlowCount := route.nat.FlowStats().TcpFlowCount
	flows := make(map[int]*providerScratchTcpFlow, offered)
	for index := range offered {
		port := warmPort + 1 + index
		flows[port] = &providerScratchTcpFlow{sourcePort: port, peerPort: peer.port, seq: providerScratchTcpIsn + 1}
	}

	baseline := beginProviderScratchInFlight(route.ios)
	for index := range offered {
		providerScratchOffer(route.send, providerScratchTcp4Packet(warmPort+1+index, peer.port, providerScratchTcpIsn, 0, providerScratchTcpSyn, nil))
	}
	route.fence(t)
	admitted := int(route.nat.FlowStats().TcpFlowCount - baseFlowCount)
	route.returns.establishAnnounced(t, route.send, route.fence, flows, admitted)
	for range admitted {
		providerScratchWait(t, peer.accepted, "an admitted flow's accept")
	}
	route.fence(t)
	result := baseline.end(route.ios, offered, admitted)
	result.check(t, "local route tcp flows in flight",
		providerScratchInFlightAllowance+int64(admitted)*providerScratchPeerConnectionAllowance,
		providerScratchGoroutineBound(result.chargedBytes))
	if admitted == offered {
		t.Errorf("the nat ledger admitted all %d SYNs offered; the bound must offer more than it admits", offered)
	}
}

// Local-route TCP flows each holding a 24-KiB download the device has
// received and not acknowledged: the return path's replay owners.
func TestMemoryBoundScratchProviderLocalRouteTcpDownloadsInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const flowCount = 4
	const download = 24 * 1024
	route := newProviderScratchLocalRoute(t, 2+flowCount, nil)
	peer := newProviderScratchTcpPeerWithDownload(t, true, flowCount+1, download)
	receive := func(flow *providerScratchTcpFlow) {
		for received := 0; received < download; {
			returned := route.returns.next(t, flow.sourcePort, "the download")
			if returned.flags&providerScratchTcpRst != 0 {
				t.Fatalf("the nat reset flow %d", flow.sourcePort)
			}
			if returned.payloadLength == 0 || returned.seq != flow.ack {
				continue
			}
			received += returned.payloadLength
			flow.ack += uint32(returned.payloadLength)
		}
	}
	// one download received and acknowledged before the baseline
	warm := providerScratchTcpOpen(t, route.send, route.returns, providerScratchFirstPort+1, peer.port)
	providerScratchWait(t, peer.accepted, "the warm flow's accept")
	receive(warm)
	providerScratchSendOwned(t, route.send, providerScratchTcp4Packet(warm.sourcePort, warm.peerPort, warm.seq, warm.ack, providerScratchTcpAck, nil), "the warm download's ACK")
	route.fence(t)

	baseline := beginProviderScratchInFlight(route.ios)
	for index := range flowCount {
		flow := providerScratchTcpOpen(t, route.send, route.returns, providerScratchFirstPort+2+index, peer.port)
		providerScratchWait(t, peer.accepted, "a flow's accept")
		receive(flow)
	}
	route.fence(t)
	result := baseline.end(route.ios, flowCount, flowCount)
	result.check(t, "local route tcp downloads in flight unacknowledged",
		providerScratchInFlightAllowance+flowCount*providerScratchPeerConnectionAllowance,
		providerScratchGoroutineBound(result.chargedBytes))
}

// Providing turned on and back off: the exit nat and provider graph built by
// the device, then closed and joined.
func TestMemoryBoundScratchProviderProvideCycleAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 1, 4
	ios := newProviderScratchIos(t)
	provider := newProviderScratchProvider(t, ios, 1, false)
	cycle := func(int) {
		provider.provide(t)
		provider.stopProviding(t)
	}
	for index := range warmCount {
		cycle(index)
	}
	measureProviderScratchPerOp(ios, count, cycle).check(t, "provider provide cycle", 0)
}

// What the device holds while providing over what it holds paused: the exit
// nat, the provider, their workers and the security policy's tables.
func TestMemoryBoundScratchProviderProvidingOverPausedInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	ios := newProviderScratchIos(t)
	provider := newProviderScratchProvider(t, ios, 1, false)
	baseline := beginProviderScratchInFlight(ios)
	provider.provide(t)
	result := baseline.end(ios, 1, 1)
	result.check(t, "provider providing over paused", providerScratchInFlightAllowance, providerScratchGoroutineBound(result.chargedBytes))
}

// One datagram from a source through the provider and its exit nat, and the
// echo's return through the provider client to the source's route.
func TestMemoryBoundScratchProviderUdpDatagramAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 16, 256
	ios := newProviderScratchIos(t)
	provider := newProviderScratchProvider(t, ios, 2, true)
	echo := newProviderScratchUdpPeer(t, false, 1)
	source := provider.addSource(t)
	payload := make([]byte, 512)
	port := providerScratchFirstPort + 1
	roundTrip := func(int) {
		provider.receive(source, providerScratchUdp4Packet(port, echo.port, payload))
		provider.returns.next(t, port, "the datagram's echo at the exit nat")
		providerScratchWait(t, provider.sent, "the echo's return on the source's route")
	}
	for index := range warmCount {
		roundTrip(index)
	}
	measureProviderScratchPerOp(ios, count, roundTrip).check(t, "provider udp datagram", 0)
}

// A new source's first datagram through the provider and its echo's return:
// the source's lifecycle, its exit flow, and its return path.
func TestMemoryBoundScratchProviderSourceOpenAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 2, 10
	ios := newProviderScratchIos(t)
	provider := newProviderScratchProvider(t, ios, 1+warmCount+count, true)
	echo := newProviderScratchUdpPeer(t, false, 1)
	sources := make([]connect.TransferPath, warmCount+count)
	for index := range sources {
		sources[index] = provider.addSource(t)
	}
	payload := make([]byte, 64)
	next := 0
	open := func(int) {
		port := providerScratchFirstPort + 1 + next
		provider.receive(sources[next], providerScratchUdp4Packet(port, echo.port, payload))
		provider.returns.next(t, port, "the new source's echo at the exit nat")
		providerScratchWait(t, provider.sent, "the echo's return on the new source's route")
		next += 1
	}
	for index := range warmCount {
		open(index)
	}
	measureProviderScratchPerOp(ios, count, open).check(t, "provider source open", 0)
}

// Sources held with a datagram each at a peer that has not answered, more
// offered than the provider admits: more than the ledger of the exit nat's
// connections can hold at what one source's flow claims for its life. One
// source's flow, echoed before the baseline, starts the exit nat's shared
// readers, which the nat's fixed claim paid for before the baseline too. Never
// fewer than 512: a phone's provider admits 245 to 343.
func TestMemoryBoundScratchProviderSourcesInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	ios := newProviderScratchIos(t)
	claimByteCount := providerLocalUserNatSettingsForProfile(
		ios.providerShare,
		ios.settings.MemoryTargetByteCount,
		true,
		connect.NewNoopLogger(),
		ios.settings.ProviderDialContextSettings,
	).UdpBufferSettings.FlowMemoryByteCount
	most := int(ios.memory.natFlows.TotalByteCount() / claimByteCount)
	offered := max(512, most+most/4)
	provider := newProviderScratchProvider(t, ios, 2+offered, true)
	echo := newProviderScratchUdpPeer(t, false, 1)
	held := newProviderScratchUdpPeer(t, true, offered)
	sources := make([]connect.TransferPath, offered)
	for index := range sources {
		sources[index] = provider.addSource(t)
	}
	payload := make([]byte, 64)
	warmPort := providerScratchFirstPort + 1 + offered
	provider.receive(provider.addSource(t), providerScratchUdp4Packet(warmPort, echo.port, payload))
	provider.returns.next(t, warmPort, "the warm source's echo at the exit nat")
	providerScratchWait(t, provider.sent, "the warm echo's return on its source's route")
	provider.fence(t)
	baseFlowCount := provider.exitNat.FlowStats().UdpFlowCount

	baseline := beginProviderScratchInFlight(ios)
	admitted := 0
	for index := range offered {
		provider.receive(sources[index], providerScratchUdp4Packet(providerScratchFirstPort+1+index, held.port, payload))
		if (index+1)%providerScratchFenceEvery != 0 && index+1 < offered {
			continue
		}
		provider.fence(t)
		// The peer has these before the next are offered: its socket buffer
		// holds fewer than the ledger can admit.
		for open := int(provider.exitNat.FlowStats().UdpFlowCount - baseFlowCount); admitted < open; admitted += 1 {
			providerScratchWait(t, held.arrived, "a held source's datagram at the peer")
		}
	}
	result := baseline.end(ios, offered, admitted)
	result.check(t, "provider sources in flight", providerScratchInFlightAllowance, providerScratchGoroutineBound(result.chargedBytes))
	if admitted == offered {
		t.Errorf("the provider admitted all %d sources offered; the bound must offer more than it admits", offered)
	}
}

// Flows whose SYN-ACKs are all there at the start are established with at most
// providerScratchFenceEvery ACKs between fences, which the exit nat's queue
// holds.
func TestProviderScratchEstablishAnnouncedFences(t *testing.T) {
	const flowCount = 5*providerScratchFenceEvery + 1
	const peerPort = 443
	returns := newProviderScratchReturns(providerScratchFirstPort, flowCount, 1)
	flows := make(map[int]*providerScratchTcpFlow, flowCount)
	for index := range flowCount {
		port := providerScratchFirstPort + index
		flows[port] = &providerScratchTcpFlow{sourcePort: port, peerPort: peerPort, seq: providerScratchTcpIsn + 1}
		synAck := providerScratchTcp4Packet(peerPort, port, 1, providerScratchTcpIsn+1, providerScratchTcpSyn|providerScratchTcpAck, nil)
		returns.receive(synAck)
		connect.MessagePoolReturn(synAck)
	}
	sent, unfenced, most := 0, 0, 0
	send := func(packet []byte) bool {
		connect.MessagePoolReturn(packet)
		sent += 1
		unfenced += 1
		most = max(most, unfenced)
		return true
	}
	returns.establishAnnounced(t, send, func(*testing.T) { unfenced = 0 }, flows, flowCount)
	if sent != flowCount {
		t.Errorf("%d ACKs sent for %d flows", sent, flowCount)
	}
	if providerScratchFenceEvery < most {
		t.Errorf("%d ACKs sent without a fence between them, want at most %d", most, providerScratchFenceEvery)
	}
}

// Established TCP flows of one source through the provider, held idle at a
// peer that reads nothing, more SYNs offered than the nat ledger admits.
func TestMemoryBoundScratchProviderTcpFlowsInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const offered = 32
	ios := newProviderScratchIos(t)
	provider := newProviderScratchProvider(t, ios, 2+offered, true)
	peer := newProviderScratchTcpPeer(t, true, offered+1)
	source := provider.addSource(t)
	send := provider.sendFrom(source)
	provider.fence(t)
	warmPort := providerScratchFirstPort + 1
	providerScratchTcpOpen(t, send, provider.returns, warmPort, peer.port)
	providerScratchWait(t, peer.accepted, "the warm flow's accept")
	provider.fence(t)
	provider.returns.drainSynAcks()
	baseFlowCount := provider.exitNat.FlowStats().TcpFlowCount
	flows := make(map[int]*providerScratchTcpFlow, offered)
	for index := range offered {
		port := warmPort + 1 + index
		flows[port] = &providerScratchTcpFlow{sourcePort: port, peerPort: peer.port, seq: providerScratchTcpIsn + 1}
	}

	baseline := beginProviderScratchInFlight(ios)
	for index := range offered {
		provider.receive(source, providerScratchTcp4Packet(warmPort+1+index, peer.port, providerScratchTcpIsn, 0, providerScratchTcpSyn, nil))
		if (index+1)%providerScratchFenceEvery == 0 {
			provider.fence(t)
		}
	}
	provider.fence(t)
	admitted := int(provider.exitNat.FlowStats().TcpFlowCount - baseFlowCount)
	provider.returns.establishAnnounced(t, send, provider.fence, flows, admitted)
	for range admitted {
		providerScratchWait(t, peer.accepted, "an admitted flow's accept")
	}
	provider.fence(t)
	result := baseline.end(ios, offered, admitted)
	result.check(t, "provider tcp flows in flight",
		providerScratchInFlightAllowance+int64(admitted)*providerScratchPeerConnectionAllowance,
		providerScratchGoroutineBound(result.chargedBytes))
	if admitted == offered {
		t.Errorf("the nat ledger admitted all %d SYNs offered; the bound must offer more than it admits", offered)
	}
}

// TCP flows of one source through the provider whose dials are held at the
// device's provider dial seam, more SYNs offered than the nat ledger admits.
func TestMemoryBoundScratchProviderTcpDialsInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const offered = 32
	dials := newProviderScratchHeldDials(1, offered+1)
	ios := newProviderScratchIos(t)
	ios.settings.ProviderDialContextSettings = dials.settings()
	provider := newProviderScratchProvider(t, ios, 2+offered, true)
	t.Cleanup(dials.open)
	peer := newProviderScratchTcpPeer(t, true, offered+1)
	source := provider.addSource(t)
	send := provider.sendFrom(source)
	provider.fence(t)
	warmPort := providerScratchFirstPort + 1
	providerScratchTcpOpen(t, send, provider.returns, warmPort, peer.port)
	providerScratchWait(t, peer.accepted, "the warm flow's accept")
	provider.fence(t)
	baseFlowCount := provider.exitNat.FlowStats().TcpFlowCount

	baseline := beginProviderScratchInFlight(ios)
	for index := range offered {
		provider.receive(source, providerScratchTcp4Packet(warmPort+1+index, peer.port, providerScratchTcpIsn, 0, providerScratchTcpSyn, nil))
		if (index+1)%providerScratchFenceEvery == 0 {
			provider.fence(t)
		}
	}
	provider.fence(t)
	admitted := int(provider.exitNat.FlowStats().TcpFlowCount - baseFlowCount)
	for range admitted {
		providerScratchWait(t, dials.started, "a held dial")
	}
	result := baseline.end(ios, offered, admitted)
	result.check(t, "provider tcp dials in flight", providerScratchInFlightAllowance, providerScratchGoroutineBound(result.chargedBytes))
	if admitted == offered {
		t.Errorf("the nat ledger admitted all %d SYNs offered; the bound must offer more than it admits", offered)
	}
}

// The device's tunnel nat as the iOS packet tunnel builds it
// (deviceTunnelNatSettings), its flows charged to the fixture's tunnel nat
// share, with its tun's address mapped.
func newProviderScratchTunnelNat(t *testing.T, ios *providerScratchIos) *connect.TunnelNat {
	t.Helper()
	tunnelNat := connect.NewTunnelNatWithSettings(deviceTunnelNatSettings(ios.memory, connect.NewNoopLogger()))
	local := netip.AddrFrom4([4]byte(providerScratchSourceIp))
	unmap, err := tunnelNat.Map([]netip.Addr{local})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unmap)
	return tunnelNat
}

// count UDP datagrams from the tunnel nat's mapped address that each open a
// flow, built before any measurement so the test allocates nothing in the
// window.
func providerScratchTunnelNatPackets(count int) [][]byte {
	remote := net.IPv4(198, 51, 100, 7).To4()
	packets := make([][]byte, count)
	for index := range packets {
		// a new flow per datagram: a source port and a remote port of its own
		sourcePort := 10000 + index%50000
		remotePort := 443 + index/50000
		pooled := providerScratchUdp4PacketFrom(providerScratchSourceIp, sourcePort, remote, remotePort, []byte("scratch"))
		packets[index] = append([]byte(nil), pooled...)
		connect.MessagePoolReturn(pooled)
	}
	return packets
}

// A new flow's first datagram through the tunnel nat: its draw of an address
// and port, and its entries in the flow tables.
func TestMemoryBoundScratchProviderTunnelNatFlowOpenAllocation(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	const warmCount, count = 64, 1024
	ios := newProviderScratchIos(t)
	tunnelNat := newProviderScratchTunnelNat(t, ios)
	if tunnelNat.MaxFlowCount() < warmCount+count {
		t.Fatalf("the tunnel nat holds up to %d flows, fewer than the %d the test opens without an eviction", tunnelNat.MaxFlowCount(), warmCount+count)
	}
	packets := providerScratchTunnelNatPackets(warmCount + count)
	next := 0
	open := func(int) {
		if !tunnelNat.Egress(packets[next]) {
			t.Fatalf("the tunnel nat dropped flow %d", next)
		}
		next += 1
	}
	for index := range warmCount {
		open(index)
	}
	measureProviderScratchPerOp(ios, count, open).check(t, "tunnel nat flow open", 0)
}

// Tunnel nat flows held, twice its cap offered: a full table evicts, so the
// flows held stay at its cap.
func TestMemoryBoundScratchProviderTunnelNatFlowsInFlight(t *testing.T) {
	if runProviderScratchTest(t) {
		return
	}
	ios := newProviderScratchIos(t)
	tunnelNat := newProviderScratchTunnelNat(t, ios)
	offered := 2 * tunnelNat.MaxFlowCount()
	packets := providerScratchTunnelNatPackets(offered)
	baseline := beginProviderScratchInFlight(ios)
	admitted := 0
	for _, packet := range packets {
		if tunnelNat.Egress(packet) {
			admitted += 1
		}
	}
	result := baseline.end(ios, offered, admitted)
	result.check(t, "tunnel nat flows held", providerScratchInFlightAllowance, providerScratchGoroutineBound(result.chargedBytes))
}
