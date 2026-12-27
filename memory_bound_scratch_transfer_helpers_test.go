package sdk

// Helpers of the transfer data path's scratch bounds
// (memory_bound_scratch_transfer_test.go).
//
// One iOS window client (the device's client to one provider) and its
// provider run in a synctest bubble, in a process of the test's own
// (runIsolatedLoadTest), joined by in-memory h3 routes the test owns. Nothing
// moves between them unless the test moves it, so a measured window holds
// only the window client's own work: the test hands it a send, a Pack, an
// acknowledgement or a clock step, waits for the bubble's quiescence, and
// takes what it wrote. The provider's work happens outside the windows, and
// its timers are long, so it never acts inside one.
//
// The window client's settings are the device's: the packet tunnel's device
// settings at its 32-MiB target (iosPacketTunnelMemoryTargetByteCount, the
// iOS policy), its transfer memory tree, and the steps the device's window
// client factory and the multi client channel apply, post-quantum encryption
// on, as by default (EncryptionModeRequired). What differs is at a boundary
// outside the transfer path: the platform's key api is not in the bubble (the
// peer key fetchers are off, so the session seals classically with the
// identity its contract carries); contracts come from an in-memory control
// service that signs them for their destination, and the bubble's clock,
// which starts in 2000, is told contracts are on; the device takes the
// provider's contracts as a provide mode's, not as companions; the control
// ping and the client key publication are off; and the device's sends carry
// no ip flow scheduling key (an unexported option of the multi client
// channel), so they share one flow queue.

import (
	"context"
	"fmt"
	"net"
	"os"
	"reflect"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// An ip packet a phone sends at its mtu: 1400 bytes, in the 2-KiB pool class.
const scratchTransferPacketByteCount = 1400

// The bytes, beside the ledger's charges, that the test may see retained
// after a collection without blaming the transfer path: the runtime's own
// growth for the window (a span of each small size class the owners used
// first, the scheduler's and timers' slices, a stack the collection has not
// yet shrunk) and the test's own slices. 64 KiB, a five-hundredth of the
// 32-MiB target.
const scratchTransferRetainedAllowanceByteCount = 64 * 1024

// Sets the process up as the packet tunnel does (SetMemoryLimit at its 32-MiB
// Go soft limit) without the runtime limit and the idle trimmer: the pool
// free lists and the process memory budget the connect defaults scale with.
// The process is the test's own (runIsolatedLoadTest).
func scratchTransferSetIosProcess(t *testing.T) {
	t.Helper()
	limit := int64(32 * 1024 * 1024)
	setMessagePoolsForMemoryLimit(limit)
	connect.WarmMessagePoolsTo(mobilePacketPoolWarmByteCount)
	previous := connect.MemoryBudget()
	connect.SetMemoryBudget(limit)
	t.Cleanup(func() { connect.SetMemoryBudget(previous) })
}

// The settings of one of the iOS device's window clients, and the device's
// transfer memory tree its budgets belong to.
func scratchTransferIosWindowClientSettings() (*connect.ClientSettings, *deviceLocalTransferMemory) {
	deviceSettings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(
		iosPacketTunnelMemoryTargetByteCount, "ios", false,
	)
	memory := newDeviceLocalTransferMemoryForPlatform(deviceSettings, true)
	configureDeviceLocalClientMemoryForPlatform(deviceSettings, memory, true)

	// DeviceLocal's window client factory (the api generator's settings func)
	clientSettings := newDeviceClientSettings(
		newDeviceLocalDefaultClientSettings(
			deviceSettings.SequenceBufferSize,
			deviceSettings.MemoryTargetByteCount,
			deviceSettings.LowMemoryProfile,
		),
		"",
		nil,
	)
	clientSettings.SkipClientKeyPublication = true
	clientSettings.SendBufferSettings.ResendQueueBudget = deviceSettings.SendBufferSettings.ResendQueueBudget
	clientSettings.ReceiveBufferSettings.ReceiveQueueBudget = deviceSettings.ReceiveBufferSettings.ReceiveQueueBudget
	clientSettings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget = deviceSettings.ReceiveBufferSettings.ReceiveHeadRecoveryBudget
	clientSettings.ReceiveBufferSettings.PackQueueBudget = deviceSettings.ReceiveBufferSettings.PackQueueBudget
	clientSettings.SendBufferSettings.SequenceMemoryByteCount = deviceSettings.SendBufferSettings.SequenceMemoryByteCount
	applyMobileLowMemoryClientSettingsForPlatform(
		clientSettings,
		deviceSettings.MemoryTargetByteCount,
		deviceSettings.LowMemoryProfile,
	)
	copyDeviceLocalReceiveSizingToWindow(clientSettings.ReceiveBufferSettings, deviceSettings)
	applyMobileH1PerformanceClientSettingsForPlatform(
		clientSettings,
		deviceSettings.MemoryTargetByteCount,
		deviceSettings.LowMemoryProfile,
		false,
	)
	applyAppWindowGapTimeout(clientSettings, deviceSettings)

	// the multi client channel (newMultiClientChannel)
	multiClientSettings := connect.DefaultMultiClientSettings()
	applyMobileLowMemoryMultiClientSettingsForPlatform(
		multiClientSettings,
		deviceSettings.MemoryTargetByteCount,
		deviceSettings.LowMemoryProfile,
	)
	applyDeviceLocalWindowClientSettings(multiClientSettings, deviceSettings)
	clientSettings.SendBufferSettings.AckTimeout = multiClientSettings.AckTimeout
	clientSettings.SendBufferSettings.WarmAckTimeout = multiClientSettings.WarmAckTimeout
	encryption := *clientSettings.EncryptionSettings
	encryption.Mode = connect.EncryptionModeRequired
	encryption.EncryptionControlUseCompanion = false
	// the platform's key api is outside the bubble
	encryption.NewPeerClientPublicKeyFetcher = nil
	encryption.NewPeerClientKeyHistoryFetcher = nil
	encryption.NewPeerClientKeyHistoryResultFetcher = nil
	encryption.NewPeerClientKeyListingFetcher = nil
	clientSettings.EncryptionSettings = &encryption

	clientSettings.ControlPingTimeout = 0
	// the bubble's clock starts in 2000, before contracts were enabled
	clientSettings.ContractManagerSettings.NetworkEventTimeEnableContracts = time.Unix(0, 0)
	clientSettings.Log = connect.NewNoopLogger()
	return clientSettings, memory
}

// The provider's settings. Its timers are longer than any measured window,
// so it acts only on what the test moves to it, it resends a Pack the device
// refused between windows, and it acknowledges at once.
func scratchTransferPeerClientSettings() *connect.ClientSettings {
	settings := connect.DefaultClientSettings()
	settings.EncryptionSettings.Mode = connect.EncryptionModeOpportunistic
	settings.EncryptionSettings.EncryptionControlUseCompanion = false
	settings.SendBufferSettings.AckTimeout = time.Hour
	settings.SendBufferSettings.IdleTimeout = time.Hour
	settings.SendBufferSettings.MinResendInterval = 100 * time.Millisecond
	settings.SendBufferSettings.RttMinResendInterval = 100 * time.Millisecond
	settings.SendBufferSettings.MaxResendInterval = time.Second
	settings.ReceiveBufferSettings.GapTimeout = time.Hour
	settings.ReceiveBufferSettings.IdleTimeout = time.Hour
	settings.ReceiveBufferSettings.AckCompressTimeout = 0
	settings.ControlPingTimeout = 0
	settings.ContractManagerSettings.NetworkEventTimeEnableContracts = time.Unix(0, 0)
	settings.Log = connect.NewNoopLogger()
	return settings
}

// An h3 send route to every destination but the platform's control.
type scratchTransferDataTransport struct {
	transportId connect.Id
}

func (self *scratchTransferDataTransport) TransportId() connect.Id { return self.transportId }
func (self *scratchTransferDataTransport) TransportType() connect.TransportType {
	return connect.TransportTypeH3
}
func (self *scratchTransferDataTransport) Priority() int   { return 100 }
func (self *scratchTransferDataTransport) Weight() float32 { return 0 }
func (self *scratchTransferDataTransport) CanEvalRouteWeight(stats *connect.RouteStats, remainingStats map[connect.Transport]*connect.RouteStats) bool {
	return true
}
func (self *scratchTransferDataTransport) RouteWeight(stats *connect.RouteStats, remainingStats map[connect.Transport]*connect.RouteStats) float32 {
	return 1.0 / float32(1+len(remainingStats))
}
func (self *scratchTransferDataTransport) MatchesSend(destination connect.TransferPath) bool {
	return destination.DestinationId != connect.ControlId
}
func (self *scratchTransferDataTransport) MatchesReceive(destination connect.TransferPath) bool {
	return false
}
func (self *scratchTransferDataTransport) Downgrade(source connect.TransferPath) {}

// The platform's control, which the test sinks.
type scratchTransferControlTransport struct {
	transportId connect.Id
}

func (self *scratchTransferControlTransport) TransportId() connect.Id { return self.transportId }
func (self *scratchTransferControlTransport) Priority() int           { return connect.TransportMaxPriority }
func (self *scratchTransferControlTransport) Weight() float32         { return 0 }
func (self *scratchTransferControlTransport) CanEvalRouteWeight(stats *connect.RouteStats, remainingStats map[connect.Transport]*connect.RouteStats) bool {
	return true
}
func (self *scratchTransferControlTransport) RouteWeight(stats *connect.RouteStats, remainingStats map[connect.Transport]*connect.RouteStats) float32 {
	return 1.0
}
func (self *scratchTransferControlTransport) MatchesSend(destination connect.TransferPath) bool {
	return destination.DestinationId == connect.ControlId
}
func (self *scratchTransferControlTransport) MatchesReceive(destination connect.TransferPath) bool {
	return false
}
func (self *scratchTransferControlTransport) Downgrade(source connect.TransferPath) {}

// The platform's contract service in memory: grants each contract a client
// asks for, signed with its destination's provide key, synchronously. Takes
// the request frames and lends the results for the callback.
type scratchTransferGrantingOob struct {
	sourceId connect.Id
	// the destination's provide key and client public key, looked up when a
	// contract is asked for
	destination func(destinationId connect.Id) (secretKey []byte, publicKey []byte, ok bool)
}

func (self *scratchTransferGrantingOob) SendControl(frames []*protocol.Frame, callback func([]*protocol.Frame, error)) {
	var out []*protocol.Frame
	defer func() {
		for _, frame := range frames {
			connect.MessagePoolReturn(frame.MessageBytes)
		}
		for _, frame := range out {
			connect.MessagePoolReturn(frame.MessageBytes)
		}
	}()
	for _, frame := range frames {
		message, err := connect.FromFrame(frame)
		if err != nil {
			continue
		}
		createContract, ok := message.(*protocol.CreateContract)
		if !ok {
			continue
		}
		destinationId, err := connect.IdFromBytes(createContract.DestinationId)
		if err != nil {
			continue
		}
		secretKey, publicKey, ok := self.destination(destinationId)
		if !ok {
			continue
		}
		storedContractBytes, err := connect.ProtoMarshal(&protocol.StoredContract{
			ContractId:                 connect.NewId().Bytes(),
			TransferByteCount:          createContract.TransferByteCount,
			SourceId:                   self.sourceId.Bytes(),
			DestinationId:              destinationId.Bytes(),
			DestinationClientPublicKey: publicKey,
		})
		if err != nil {
			continue
		}
		hmac := connect.SignStoredContract(connect.DefaultContractManagerSettings(), secretKey, storedContractBytes)
		resultFrame, err := connect.ToFrame(&protocol.CreateContractResult{
			Contract: &protocol.Contract{
				StoredContractBytes: storedContractBytes,
				StoredContractHmac:  hmac,
				ProvideMode:         protocol.ProvideMode_Network,
			},
		}, connect.DefaultProtocolVersion)
		connect.MessagePoolReturn(storedContractBytes)
		if err != nil {
			continue
		}
		out = append(out, resultFrame)
	}
	if callback != nil {
		connect.HandleError(func() {
			callback(out, nil)
		})
	}
}

// The window client (device) and its provider (peer), in the caller's bubble.
type scratchTransferPair struct {
	t      *testing.T
	cancel context.CancelFunc
	memory *deviceLocalTransferMemory
	// the window client's settings
	settings *connect.ClientSettings
	device   *connect.Client
	peer     *connect.Client

	deviceOut     connect.Route
	deviceIn      connect.Route
	deviceControl connect.Route
	peerOut       connect.Route
	peerIn        connect.Route
	peerControl   connect.Route

	// ip frames the device's tun write and the provider's egress took
	deviceReceiveCount atomic.Int64
	peerReceiveCount   atomic.Int64
	// device sends acknowledged, and those that ended with an error
	deviceAckCount      atomic.Int64
	deviceAckErrorCount atomic.Int64
	// when set, the device's tun write blocks on it, as the tun's synchronous
	// handoff does when the tun is full
	tunHold atomic.Pointer[chan struct{}]

	devicePacket []byte
	peerPacket   []byte
	// one ack callback and one NoAck option list for every send, so a
	// measured window holds only what the send path allocates
	deviceAckCallback func(error)
	peerAckCallback   func(error)
	noAckOpts         []any
}

// Deeper than any window writes, so a route write never waits.
const scratchTransferRouteDepth = 8192

// Builds the pair in the caller's bubble, with contracts both ways, and
// closes it, returning every wire left on a route, at cleanup.
func newScratchTransferPair(t *testing.T) *scratchTransferPair {
	t.Helper()
	settings, memory := scratchTransferIosWindowClientSettings()
	return newScratchTransferPairOf(t, settings, memory, scratchTransferPeerClientSettings())
}

// The same pair over the window client's settings, whose budgets are of memory, and the provider's.
func newScratchTransferPairOf(t *testing.T, settings *connect.ClientSettings, memory *deviceLocalTransferMemory, peerSettings *connect.ClientSettings) *scratchTransferPair {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	pair := &scratchTransferPair{
		t:             t,
		cancel:        cancel,
		memory:        memory,
		settings:      settings,
		deviceOut:     make(connect.Route, scratchTransferRouteDepth),
		deviceIn:      make(connect.Route, scratchTransferRouteDepth),
		deviceControl: make(connect.Route, scratchTransferRouteDepth),
		peerOut:       make(connect.Route, scratchTransferRouteDepth),
		peerIn:        make(connect.Route, scratchTransferRouteDepth),
		peerControl:   make(connect.Route, scratchTransferRouteDepth),
		devicePacket: craftIpv4Packet(
			connect.IpProtocolTcp,
			net.IPv4(192, 0, 2, 10), 40000,
			net.IPv4(198, 51, 100, 20), 443,
			false, make([]byte, scratchTransferPacketByteCount-40),
		),
		peerPacket: craftIpv4Packet(
			connect.IpProtocolTcp,
			net.IPv4(198, 51, 100, 20), 443,
			net.IPv4(192, 0, 2, 10), 40000,
			false, make([]byte, scratchTransferPacketByteCount-40),
		),
	}
	pair.deviceAckCallback = func(err error) {
		if err != nil {
			pair.deviceAckErrorCount.Add(1)
		} else {
			pair.deviceAckCount.Add(1)
		}
	}
	pair.peerAckCallback = func(error) {}
	pair.noAckOpts = []any{connect.NoAck()}
	if len(pair.devicePacket) != scratchTransferPacketByteCount {
		t.Fatalf("packet is %d bytes", len(pair.devicePacket))
	}
	deviceId := connect.NewId()
	peerId := connect.NewId()
	deviceOob := &scratchTransferGrantingOob{
		sourceId: deviceId,
		destination: func(destinationId connect.Id) ([]byte, []byte, bool) {
			secretKey, ok := pair.peer.ContractManager().GetProvideSecretKey(protocol.ProvideMode_Network)
			return secretKey, pair.peer.ClientKeyManager().PublicKey(), ok
		},
	}
	peerOob := &scratchTransferGrantingOob{
		sourceId: peerId,
		destination: func(destinationId connect.Id) ([]byte, []byte, bool) {
			secretKey, ok := pair.device.ContractManager().GetProvideSecretKey(protocol.ProvideMode_Network)
			return secretKey, pair.device.ClientKeyManager().PublicKey(), ok
		},
	}
	provideModes := map[protocol.ProvideMode]bool{protocol.ProvideMode_Network: true}

	pair.device = connect.NewClient(ctx, deviceId, deviceOob, settings)
	pair.peer = connect.NewClient(ctx, peerId, peerOob, peerSettings)
	for _, side := range []struct {
		client  *connect.Client
		out     connect.Route
		in      connect.Route
		control connect.Route
	}{
		{client: pair.device, out: pair.deviceOut, in: pair.deviceIn, control: pair.deviceControl},
		{client: pair.peer, out: pair.peerOut, in: pair.peerIn, control: pair.peerControl},
	} {
		side.client.RouteManager().UpdateTransport(&scratchTransferDataTransport{transportId: connect.NewId()}, []connect.Route{side.out})
		side.client.RouteManager().UpdateTransport(&scratchTransferControlTransport{transportId: connect.NewId()}, []connect.Route{side.control})
		side.client.RouteManager().UpdateTransport(connect.NewReceiveGatewayTransportWithType(connect.TransportTypeH3), []connect.Route{side.in})
		side.client.ContractManager().SetProvideModes(provideModes)
	}
	pair.device.AddReceiveCallback(func(source connect.TransferPath, frames []*protocol.Frame, peer connect.Peer) {
		if hold := pair.tunHold.Load(); hold != nil {
			<-*hold
		}
		for _, frame := range frames {
			if frame.MessageType == protocol.MessageType_IpIpPacketFromProvider {
				pair.deviceReceiveCount.Add(1)
			}
		}
	})
	pair.peer.AddReceiveCallback(func(source connect.TransferPath, frames []*protocol.Frame, peer connect.Peer) {
		for _, frame := range frames {
			if frame.MessageType == protocol.MessageType_IpIpPacketToProvider {
				pair.peerReceiveCount.Add(1)
			}
		}
	})
	t.Cleanup(func() {
		if hold := pair.tunHold.Swap(nil); hold != nil {
			close(*hold)
		}
		cancel()
		for _, client := range []*connect.Client{pair.device, pair.peer} {
			if err := client.CloseAndWait(context.Background()); err != nil {
				t.Errorf("close client: %v", err)
			}
		}
		for _, route := range []connect.Route{pair.deviceOut, pair.deviceIn, pair.deviceControl, pair.peerOut, pair.peerIn, pair.peerControl} {
			scratchTransferReturnWires(scratchTransferTakeWires(route))
		}
	})
	synctest.Wait()
	return pair
}

// Takes every wire waiting on a route, without blocking.
func scratchTransferTakeWires(route connect.Route) [][]byte {
	var wires [][]byte
	for {
		select {
		case wire := <-route:
			wires = append(wires, wire)
		default:
			return wires
		}
	}
}

// Returns wires the test took to the pool: the path lost them.
func scratchTransferReturnWires(wires [][]byte) {
	for _, wire := range wires {
		connect.MessagePoolReturn(wire)
	}
}

// Puts wires on a route that has room for them; the route takes them.
func (self *scratchTransferPair) put(route connect.Route, wires [][]byte) {
	self.t.Helper()
	for _, wire := range wires {
		select {
		case route <- wire:
		default:
			self.t.Fatalf("route full")
		}
	}
}

// Moves everything each side wrote to the other, and sinks what they wrote
// to the platform's control, until neither writes more.
func (self *scratchTransferPair) exchange() {
	for {
		synctest.Wait()
		toPeer := scratchTransferTakeWires(self.deviceOut)
		toDevice := scratchTransferTakeWires(self.peerOut)
		scratchTransferReturnWires(scratchTransferTakeWires(self.deviceControl))
		scratchTransferReturnWires(scratchTransferTakeWires(self.peerControl))
		if len(toPeer) == 0 && len(toDevice) == 0 {
			return
		}
		self.put(self.peerIn, toPeer)
		self.put(self.deviceIn, toDevice)
	}
}

// Exchanges, and steps the clock count times by step, exchanging after each.
func (self *scratchTransferPair) settle(step time.Duration, count int) {
	self.exchange()
	for range count {
		time.Sleep(step)
		self.exchange()
	}
}

// A pooled copy of the device's ip packet in the frame the multi client
// channel sends it in (ipPacketToProviderFrame).
func (self *scratchTransferPair) deviceFrame() *protocol.Frame {
	packet := connect.MessagePoolGet(len(self.devicePacket))
	copy(packet, self.devicePacket)
	return &protocol.Frame{MessageType: protocol.MessageType_IpIpPacketToProvider, MessageBytes: packet, Raw: true}
}

// A pooled copy of the provider's ip packet in its return frame
// (ipPacketFromProviderFrame).
func (self *scratchTransferPair) peerFrame() *protocol.Frame {
	packet := connect.MessagePoolGet(len(self.peerPacket))
	copy(packet, self.peerPacket)
	return &protocol.Frame{MessageType: protocol.MessageType_IpIpPacketFromProvider, MessageBytes: packet, Raw: true}
}

// The device's send of one ip frame to its provider, as the multi client
// channel sends it: tcp with transfer acknowledgement, udp without. The send
// takes the frame on success; on refusal the caller still owns it.
func (self *scratchTransferPair) deviceSend(frame *protocol.Frame, ack bool, timeout time.Duration) bool {
	var opts []any
	if !ack {
		opts = self.noAckOpts
	}
	ok, _ := self.device.SendWithTimeoutDetailed(frame, self.peer.ClientId(), self.deviceAckCallback, timeout, opts...)
	return ok
}

// The provider's send of one ip frame back to the device.
func (self *scratchTransferPair) peerSend(frame *protocol.Frame, ack bool) bool {
	var opts []any
	if !ack {
		opts = self.noAckOpts
	}
	ok, _ := self.peer.SendWithTimeoutDetailed(frame, self.device.ClientId(), self.peerAckCallback, time.Second, opts...)
	return ok
}

// Sends until both directions deliver and acknowledge: the device's contract
// and its sealed session to the provider, the provider's contract back. Then
// checks that what the device sends is sealed, and steps the clock past the
// sessions' establishment window (EncryptionSettings.TlsTimeout), whose
// identity proof resends (resendIdentityProofForEstablishment) belong to the
// establishment, not to the steady state the windows measure.
func (self *scratchTransferPair) establish() {
	self.t.Helper()
	for range 200 {
		if 4 <= self.peerReceiveCount.Load() && 4 <= self.deviceReceiveCount.Load() &&
			int64(4) <= self.deviceAckCount.Load() {
			break
		}
		// refused until the session seals; the tun's sender retries
		if frame := self.deviceFrame(); !self.deviceSend(frame, true, time.Second) {
			connect.MessagePoolReturn(frame.MessageBytes)
		}
		if frame := self.peerFrame(); !self.peerSend(frame, true) {
			connect.MessagePoolReturn(frame.MessageBytes)
		}
		self.settle(10*time.Millisecond, 10)
	}
	if self.peerReceiveCount.Load() < 4 || self.deviceReceiveCount.Load() < 4 || self.deviceAckCount.Load() < 4 {
		self.t.Fatalf("pair did not establish: provider received %d, device received %d, device acks %d (errors %d)",
			self.peerReceiveCount.Load(), self.deviceReceiveCount.Load(), self.deviceAckCount.Load(), self.deviceAckErrorCount.Load())
	}
	// what the device sends now is sealed
	frame := self.deviceFrame()
	if !self.deviceSend(frame, true, time.Second) {
		self.t.Fatalf("send refused after establishing")
	}
	synctest.Wait()
	wires := scratchTransferTakeWires(self.deviceOut)
	sealed := 0
	for _, wire := range wires {
		transferFrame := &protocol.TransferFrame{}
		if err := connect.ProtoUnmarshal(wire, transferFrame); err == nil && len(transferFrame.EncryptedTransferFrame) != 0 {
			sealed += 1
		}
	}
	if len(wires) == 0 || sealed != len(wires) {
		self.t.Fatalf("device wrote %d wires, %d sealed", len(wires), sealed)
	}
	self.put(self.peerIn, wires)
	self.settle(10*time.Millisecond, 10)
	self.settle(time.Second, int(self.settings.EncryptionSettings.TlsTimeout/time.Second)+2)
}

// Steps the pair until every device send is acknowledged and every Pack is
// delivered both ways.
func (self *scratchTransferPair) settleAcknowledged(sentCount int64) {
	self.t.Helper()
	for range 400 {
		if sentCount <= self.deviceAckCount.Load()+self.deviceAckErrorCount.Load() {
			break
		}
		self.settle(10*time.Millisecond, 1)
	}
	self.settle(10*time.Millisecond, 10)
	if self.deviceAckCount.Load()+self.deviceAckErrorCount.Load() < sentCount {
		self.t.Fatalf("%d of %d device sends completed", self.deviceAckCount.Load()+self.deviceAckErrorCount.Load(), sentCount)
	}
}

// Cumulative counters around a measured window.
type scratchTransferSample struct {
	allocByteCount        uint64
	allocObjectCount      uint64
	goroutineCreatedCount uint64
	// cumulative reservations of the device's whole transfer root
	ledgerReservedByteCount connect.ByteCount
	// and of its send resend, receive and Pack queue budgets
	resendReservedByteCount  connect.ByteCount
	receiveReservedByteCount connect.ByteCount
	packReservedByteCount    connect.ByteCount
	poolCreatedCount         uint64
}

// Reads the counters. The allocation counters are read last when a window
// begins and first when it ends, so the reads of the others, which may
// allocate, stay outside the window.
func (self *scratchTransferPair) sample(begin bool) scratchTransferSample {
	var sample scratchTransferSample
	var memStats runtime.MemStats
	if !begin {
		runtime.ReadMemStats(&memStats)
	}
	goroutines := []metrics.Sample{{Name: "/sched/goroutines-created:goroutines"}}
	metrics.Read(goroutines)
	sample.goroutineCreatedCount = goroutines[0].Value.Uint64()
	sample.ledgerReservedByteCount, _ = self.memory.root.Counts()
	sample.resendReservedByteCount, _ = self.settings.SendBufferSettings.ResendQueueBudget.Counts()
	sample.receiveReservedByteCount, _ = self.settings.ReceiveBufferSettings.ReceiveQueueBudget.Counts()
	sample.packReservedByteCount, _ = self.settings.ReceiveBufferSettings.PackQueueBudget.Counts()
	sample.poolCreatedCount = connect.GetMessagePoolAggregateStats().Created
	if begin {
		runtime.ReadMemStats(&memStats)
	}
	sample.allocByteCount = memStats.TotalAlloc
	sample.allocObjectCount = memStats.Mallocs
	return sample
}

// Measures windows of the device's own work: the counters around each, and
// the bytes each allocation site took in it.
type scratchTransferMeter struct {
	pair    *scratchTransferPair
	cost    scratchTransferCost
	sites   scratchTransferProfile
	profile scratchTransferProfile
	before  scratchTransferSample
	// pool buffers created and dropped in the windows, by size class
	poolClassCreatedCounts map[int]uint64
	poolClassDroppedCounts map[int]int64
	poolClassBefore        map[int]scratchTransferPoolClass
	// pool buffers dropped from the first window's begin to the last one's
	// end, between the windows too
	poolSpanBegun         bool
	poolSpanDroppedBefore uint64
	poolSpanDroppedCount  uint64
}

// A meter with no windows.
func newScratchTransferMeter(pair *scratchTransferPair) *scratchTransferMeter {
	return &scratchTransferMeter{
		pair:                   pair,
		sites:                  scratchTransferProfile{},
		poolClassCreatedCounts: map[int]uint64{},
		poolClassDroppedCounts: map[int]int64{},
	}
}

// A pool size class's cumulative counts: the buffers it created, and the
// returns its free list had no room for, which it dropped for the collector.
type scratchTransferPoolClass struct {
	created uint64
	dropped uint64
}

// Every pool size class's counts.
func scratchTransferPoolClasses() map[int]scratchTransferPoolClass {
	classes := map[int]scratchTransferPoolClass{}
	for _, class := range connect.GetMessagePoolClassStats() {
		classes[class.Size] = scratchTransferPoolClass{created: class.Created, dropped: class.Dropped}
	}
	return classes
}

// Leaves the runtime's shared cache of wait records (sudogs) with enough for
// every P. A goroutine that blocks takes a record for each channel it waits
// on from its P's cache, or from the shared one when its P has none, or else
// allocates it, and the record then stays cached: the runtime's start, not an
// operation's cost. In about one run in seventy the windows' goroutines moved
// to a P that had none, and up to eight records of 112 bytes read as the
// operations' own. One wait on more channels than a P caches (128) leaves the
// rest shared. Called in the bubble, before a window's counters.
func warmScratchTransferWaitRecords() {
	const processorWaitRecordCount = 128
	wake := make(chan struct{})
	cases := make([]reflect.SelectCase, (runtime.GOMAXPROCS(0)+1)*processorWaitRecordCount)
	for i := range cases {
		cases[i] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(wake)}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		reflect.Select(cases)
	}()
	synctest.Wait()
	close(wake)
	<-done
}

// Begins a window. The profile and pool reads come before the counters, so
// their allocations stay outside the window.
func (self *scratchTransferMeter) begin() {
	warmScratchTransferWaitRecords()
	if scratchTransferSitesEnabled() {
		self.profile = readScratchTransferProfile()
	}
	self.poolClassBefore = scratchTransferPoolClasses()
	if !self.poolSpanBegun {
		self.poolSpanBegun = true
		self.poolSpanDroppedBefore = connect.GetMessagePoolAggregateStats().Dropped
	}
	self.before = self.pair.sample(true)
}

// Takes another meter's cost and sites from this one's: an idle control's of
// the same span, so what remains is the operations' own.
func (self *scratchTransferMeter) subtract(other *scratchTransferMeter) {
	positive := func(a uint64, b uint64) uint64 {
		if a < b {
			return 0
		}
		return a - b
	}
	self.cost.allocByteCount = positive(self.cost.allocByteCount, other.cost.allocByteCount)
	self.cost.allocObjectCount = positive(self.cost.allocObjectCount, other.cost.allocObjectCount)
	self.cost.goroutineCreatedCount = positive(self.cost.goroutineCreatedCount, other.cost.goroutineCreatedCount)
	self.cost.poolCreatedCount = positive(self.cost.poolCreatedCount, other.cost.poolCreatedCount)
	self.cost.poolDroppedCount -= other.cost.poolDroppedCount
	self.cost.ledgerReservedCount -= other.cost.ledgerReservedCount
	self.cost.resendReservedCount -= other.cost.resendReservedCount
	self.cost.receiveReservedCount -= other.cost.receiveReservedCount
	self.cost.packReservedCount -= other.cost.packReservedCount
	for site, byteCount := range other.sites {
		self.sites[site] -= byteCount
		if self.sites[site] <= 0 {
			delete(self.sites, site)
		}
	}
}

// Ends a window of operationCount operations.
func (self *scratchTransferMeter) end(operationCount int) {
	after := self.pair.sample(false)
	self.cost.add(self.before, after, operationCount)
	for size, class := range scratchTransferPoolClasses() {
		before := self.poolClassBefore[size]
		self.poolClassCreatedCounts[size] += class.created - before.created
		dropped := int64(class.dropped - before.dropped)
		self.poolClassDroppedCounts[size] += dropped
		self.cost.poolDroppedCount += dropped
	}
	self.poolSpanDroppedCount = connect.GetMessagePoolAggregateStats().Dropped - self.poolSpanDroppedBefore
	if !scratchTransferSitesEnabled() {
		return
	}
	profile := readScratchTransferProfile()
	for site, byteCount := range profile {
		if site == "" {
			continue
		}
		if delta := byteCount - self.profile[site]; 0 < delta {
			self.sites[site] += delta
		}
	}
}

// What a window cost, per operation.
type scratchTransferCost struct {
	operationCount        int
	allocByteCount        uint64
	allocObjectCount      uint64
	goroutineCreatedCount uint64
	ledgerReservedCount   connect.ByteCount
	resendReservedCount   connect.ByteCount
	receiveReservedCount  connect.ByteCount
	packReservedCount     connect.ByteCount
	poolCreatedCount      uint64
	// pool buffers returned past their free lists, for the collector
	poolDroppedCount int64
}

// Adds a window's counters.
func (self *scratchTransferCost) add(before scratchTransferSample, after scratchTransferSample, operationCount int) {
	self.operationCount += operationCount
	self.allocByteCount += after.allocByteCount - before.allocByteCount
	self.allocObjectCount += after.allocObjectCount - before.allocObjectCount
	self.goroutineCreatedCount += after.goroutineCreatedCount - before.goroutineCreatedCount
	self.ledgerReservedCount += after.ledgerReservedByteCount - before.ledgerReservedByteCount
	self.resendReservedCount += after.resendReservedByteCount - before.resendReservedByteCount
	self.receiveReservedCount += after.receiveReservedByteCount - before.receiveReservedByteCount
	self.packReservedCount += after.packReservedByteCount - before.packReservedByteCount
	self.poolCreatedCount += after.poolCreatedCount - before.poolCreatedCount
}

// Heap bytes allocated per operation.
func (self scratchTransferCost) perOperationByteCount() uint64 {
	return self.allocByteCount / uint64(max(1, self.operationCount))
}

// Bytes the device's transfer root reserved per operation.
func (self scratchTransferCost) perOperationChargedByteCount() connect.ByteCount {
	return self.ledgerReservedCount / connect.ByteCount(max(1, self.operationCount))
}

func (self scratchTransferCost) String() string {
	operationCount := connect.ByteCount(max(1, self.operationCount))
	return fmt.Sprintf("ops=%d alloc_bytes=%d alloc_objects=%d per_op_bytes=%d per_op_objects=%.1f goroutines_created=%d per_op_charged=%d "+
		"(resend=%d receive=%d pack=%d) pool_created=%d pool_dropped=%d",
		self.operationCount, self.allocByteCount, self.allocObjectCount, self.perOperationByteCount(),
		float64(self.allocObjectCount)/float64(max(1, self.operationCount)),
		self.goroutineCreatedCount, self.perOperationChargedByteCount(),
		self.resendReservedCount/operationCount, self.receiveReservedCount/operationCount, self.packReservedCount/operationCount,
		self.poolCreatedCount, self.poolDroppedCount)
}

// Judges a per-operation cost: what one operation allocates must fit what it
// is charged, and it starts no goroutine.
func (self scratchTransferCost) judge(t *testing.T, operation string) {
	t.Helper()
	self.judgeAllocation(t, operation)
	if self.goroutineCreatedCount != 0 {
		t.Errorf("%s started %d goroutines over %d operations", operation, self.goroutineCreatedCount, self.operationCount)
	}
}

// Judges what one operation allocates against what it is charged, and logs
// the cost, goroutines included.
func (self scratchTransferCost) judgeAllocation(t *testing.T, operation string) {
	t.Helper()
	t.Logf("[scratch-transfer] %s %s", operation, self)
	if connect.ByteCount(self.perOperationByteCount()) > self.perOperationChargedByteCount() {
		t.Errorf("%s allocates %d bytes an operation, charged %d", operation, self.perOperationByteCount(), self.perOperationChargedByteCount())
	}
}

// The bytes the message pools may retain at the packet tunnel's 32-MiB limit:
// a sixteenth of it (setMessagePoolsForMemoryLimit).
const scratchTransferPoolShareByteCount = connect.ByteCount(32*1024*1024) / 16

// Judges the pools over a per-operation measurement. The steady windows'
// operations, and the pair's work between them, take their buffers from the
// free lists and give them back there, so from the first window to the last
// the pools drop no buffer for the collector: a class whose free list does
// not cover the working set drops a root for each one returned past it, in the
// window or, for the roots a window took and the pair still held, after it.
// And what the free lists retain stays inside their share of the limit.
func (self *scratchTransferMeter) judgePools(t *testing.T, operation string) {
	t.Helper()
	retained := connect.GetMessagePoolAggregateStats().RetainedByteCount
	t.Logf("[scratch-transfer] %s pools dropped %d buffers over %d operations, %d from the first window to the last, retain %d bytes (share %d)",
		operation, self.cost.poolDroppedCount, self.cost.operationCount, self.poolSpanDroppedCount, retained, scratchTransferPoolShareByteCount)
	if self.poolSpanDroppedCount != 0 {
		t.Errorf("%s: the pools dropped %d buffers from the first window to the last, %d in the windows' %d operations, past the free lists",
			operation, self.poolSpanDroppedCount, self.cost.poolDroppedCount, self.cost.operationCount)
	}
	if scratchTransferPoolShareByteCount < retained {
		t.Errorf("%s left the pools retaining %d bytes, past their %d share", operation, retained, scratchTransferPoolShareByteCount)
	}
}

// What the process retains after two collections, and the device's ledger.
type scratchTransferRetained struct {
	heapByteCount int64
	// stack memory, in use and cached
	stackByteCount int64
	// goroutines of the caller's bubble
	goroutineCount int
	// the device's transfer root
	ledgerUsedByteCount connect.ByteCount
	// the message pools' free lists, a process resource with its own bound
	poolFreeByteCount connect.ByteCount
	// Packs queued in the device's sequence channels
	queuedPackCount int64
}

// Reads what is retained at the bubble's quiescence, after two collections.
func (self *scratchTransferPair) retained() scratchTransferRetained {
	self.t.Helper()
	runtime.GC()
	runtime.GC()
	samples := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
	}
	metrics.Read(samples)
	return scratchTransferRetained{
		heapByteCount:       int64(samples[0].Value.Uint64()),
		stackByteCount:      int64(samples[1].Value.Uint64()),
		goroutineCount:      memoryBoundIosBubbleGoroutineCount(self.t),
		ledgerUsedByteCount: self.memory.root.HeldByteCount(),
		poolFreeByteCount:   connect.GetMessagePoolAggregateStats().RetainedByteCount,
		queuedPackCount:     self.device.MemoryOwnerCensus().QueuedPacks,
	}
}

// One in-flight round: n operations held at a barrier, measured against the
// pre-load baseline.
type scratchTransferInFlight struct {
	operationCount int
	// operations offered to the path: the sends it took in, or the Packs the
	// provider wrote to it
	admittedCount int
	before        scratchTransferRetained
	held          scratchTransferRetained
}

// Retained by the held operations: heap and stacks, less the growth of the
// pool free lists.
func (self scratchTransferInFlight) retainedByteCount() int64 {
	return self.held.heapByteCount - self.before.heapByteCount +
		self.held.stackByteCount - self.before.stackByteCount -
		int64(self.held.poolFreeByteCount-self.before.poolFreeByteCount)
}

// What the device's transfer root holds for the held operations.
func (self scratchTransferInFlight) chargedByteCount() int64 {
	return int64(self.held.ledgerUsedByteCount - self.before.ledgerUsedByteCount)
}

// What the held operations retain past what the ledger holds for them.
func (self scratchTransferInFlight) unchargedByteCount() int64 {
	return self.retainedByteCount() - self.chargedByteCount()
}

// The bubble's goroutines the held operations added.
func (self scratchTransferInFlight) goroutineCount() int {
	return self.held.goroutineCount - self.before.goroutineCount
}

func (self scratchTransferInFlight) String() string {
	return fmt.Sprintf("n=%d admitted=%d queued=%d heap=%d stack=%d pool_free=%d retained=%d charged=%d uncharged=%d per_admitted_uncharged=%d goroutines=%d",
		self.operationCount, self.admittedCount, self.held.queuedPackCount-self.before.queuedPackCount,
		self.held.heapByteCount-self.before.heapByteCount,
		self.held.stackByteCount-self.before.stackByteCount,
		int64(self.held.poolFreeByteCount-self.before.poolFreeByteCount),
		self.retainedByteCount(), self.chargedByteCount(),
		self.retainedByteCount()-self.chargedByteCount(),
		(self.retainedByteCount()-self.chargedByteCount())/int64(max(1, self.admittedCount)),
		self.goroutineCount())
}

// Judges in-flight rounds: what the held operations retain fits their ledger
// charges and the allowance, and their goroutines stay within goroutineBound
// however many operations are held.
func judgeScratchTransferInFlight(t *testing.T, operation string, goroutineBound int, rounds []scratchTransferInFlight) {
	t.Helper()
	for _, round := range rounds {
		t.Logf("[scratch-transfer] %s in flight %s", operation, round)
	}
	for _, round := range rounds {
		if round.chargedByteCount()+scratchTransferRetainedAllowanceByteCount < round.retainedByteCount() {
			t.Errorf("%d %s in flight (%d admitted) retain %d bytes, charged %d (allowance %d)",
				round.operationCount, operation, round.admittedCount, round.retainedByteCount(), round.chargedByteCount(),
				scratchTransferRetainedAllowanceByteCount)
		}
		if goroutineBound < round.goroutineCount() {
			t.Errorf("%d %s in flight hold %d goroutines, past %d", round.operationCount, operation, round.goroutineCount(), goroutineBound)
		}
	}
}

// The heap profile of the process: bytes by allocation site.
type scratchTransferProfile map[string]int64

// Set, the per-operation tests profile every allocation and log the top
// sites of their windows. Off by default: the profile and the collections
// that publish it take a minute a test.
const scratchTransferSitesEnv = "URNETWORK_TEST_SCRATCH_SITES"

// Whether the sites are on.
func scratchTransferSitesEnabled() bool {
	return os.Getenv(scratchTransferSitesEnv) != ""
}

// Records every allocation in the profile from now on, when the sites are
// on; set before the first window.
func scratchTransferEnableProfile() {
	if scratchTransferSitesEnabled() {
		runtime.MemProfileRate = 1
	}
}

// The cumulative bytes each site allocated, published by two collections.
func readScratchTransferProfile() scratchTransferProfile {
	runtime.GC()
	runtime.GC()
	var records []runtime.MemProfileRecord
	n, _ := runtime.MemProfile(nil, true)
	for {
		records = make([]runtime.MemProfileRecord, n+64)
		var ok bool
		n, ok = runtime.MemProfile(records, true)
		if ok {
			records = records[:n]
			break
		}
	}
	profile := scratchTransferProfile{}
	for _, record := range records {
		profile[scratchTransferSite(record.Stack())] += record.AllocBytes
	}
	return profile
}

// The first frame of a stack outside the runtime and the standard
// containers, with its caller in the urnetwork code when the frame is not.
// Empty for the measurement's own reads.
func scratchTransferSite(stack []uintptr) string {
	functions := []string{}
	lines := []int{}
	frames := runtime.CallersFrames(stack)
	for {
		frame, more := frames.Next()
		if strings.Contains(frame.Function, "ScratchTransferProfile") || strings.Contains(frame.Function, "scratchTransferSite") ||
			strings.Contains(frame.Function, "scratchTransferPair).sample") || strings.Contains(frame.Function, "scratchTransferMeter") {
			return ""
		}
		functions = append(functions, frame.Function)
		lines = append(lines, frame.Line)
		if !more {
			break
		}
	}
	site := ""
	for i, function := range functions {
		if function == "" || strings.HasPrefix(function, "runtime.") || strings.HasPrefix(function, "internal/") ||
			strings.HasPrefix(function, "sync.") || strings.HasPrefix(function, "reflect.") {
			continue
		}
		name := fmt.Sprintf("%s:%d", strings.TrimPrefix(function, "github.com/urnetwork/"), lines[i])
		urnetwork := strings.HasPrefix(function, "github.com/urnetwork/")
		if site == "" {
			site = name
			if urnetwork {
				return site
			}
		} else if urnetwork {
			return site + " <- " + name
		}
	}
	if site == "" {
		return "runtime"
	}
	return site
}

// Logs the pool buffers a meter's windows created, and the top sites by
// bytes when the sites are on.
func logScratchTransferTopSites(t *testing.T, operation string, meter *scratchTransferMeter) {
	t.Helper()
	type site struct {
		name      string
		byteCount int64
	}
	sites := []site{}
	for name, byteCount := range meter.sites {
		sites = append(sites, site{name: name, byteCount: byteCount})
	}
	slices.SortFunc(sites, func(a site, b site) int {
		if a.byteCount != b.byteCount {
			if a.byteCount < b.byteCount {
				return 1
			}
			return -1
		}
		return strings.Compare(a.name, b.name)
	})
	operationCount := int64(max(1, meter.cost.operationCount))
	sizes := []int{}
	classes := map[int]*connect.MessagePoolClassStats{}
	for _, class := range connect.GetMessagePoolClassStats() {
		classes[class.Size] = class
		if meter.poolClassCreatedCounts[class.Size] != 0 || meter.poolClassDroppedCounts[class.Size] != 0 {
			sizes = append(sizes, class.Size)
		}
	}
	slices.Sort(sizes)
	for _, size := range sizes {
		var capacity, retained int
		if class := classes[size]; class != nil {
			capacity, retained = class.Capacity, class.Retained
		}
		t.Logf("[scratch-transfer] %s pool buffers created: %d of %d bytes, dropped %d (free list capacity %d, retained %d)",
			operation, meter.poolClassCreatedCounts[size], size, meter.poolClassDroppedCounts[size], capacity, retained)
	}
	for i, site := range sites[:min(len(sites), 12)] {
		t.Logf("[scratch-transfer] %s top site %d: %d bytes (%d per op) %s",
			operation, i+1, site.byteCount, site.byteCount/operationCount, site.name)
	}
}
