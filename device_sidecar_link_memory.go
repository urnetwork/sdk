//go:build !js

// What a link to another device of the network takes of this device's memory: the same pools, packet counts and carrier
// budgets as the VPN's own window clients (device_local.go's window clients), so a network with links holds no more than
// the target the app gave its device. A phone's VPN runs in a process the system ends past about 50 MB, where one client
// on connect's defaults may hold several MB of received and unacknowledged packets for itself.
//
//	packets    each link's client draws its send, receive and hand-off queues from the device's one set of pools, and
//	           on a low-memory device takes a phone's counts
//	carriers   each link's transports count into the device's dial and transport budgets, on its own way to the
//	           platform, as the VPN's do
//	direct     a direct connection takes its receive window from the device's pool for them. With the pool full a link
//	           stays on the relay, which any later room changes
//	count      in the iOS tunnel, whose process holds about 1 MiB a link beside those pools, all networks together have
//	           at most LinkMemoryMax links and one that replaces another, and none is added while the memory brake is
//	           engaged (memory_brake.go). A refused one is asked for again after LinkDownTimeout
//	flows      a link's flow table and packet groups are a phone's on a phone; its flows keep §17.5's idles

package sdk

import (
	"errors"
	"maps"
	"sync"

	"github.com/urnetwork/connect"
)

// How many links at once may be direct on a device that isn't low on memory, each on a network peer's receive window.
const deviceBridgeLinkDirectMaxCount = 8

// The links' one pool for direct connections, made at the first link.
type deviceBridgeLinkWebRtc struct {
	once                   sync.Once
	receiveBufferByteCount ByteCount
	budget                 *connect.TransferMemoryBudget
}

// The process has no memory for another link now.
var errDeviceBridgeLinkMemory = errors.New("no memory for another link in this process")

// Counts a link in, for every network's role together, or refuses it: a process with no bound on its links takes each.
// release gives its place back, once.
func (self *deviceLocalForwardingHost) admitLink(brake *memoryBrake) (release func(), err error) {
	if self.bridgeSettings == nil || self.bridgeSettings.LinkMemoryMax <= 0 {
		return func() {}, nil
	}
	if state, _ := brake.snapshot(); state == memoryBrakeEngaged {
		return nil, errDeviceBridgeLinkMemory
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.bridgeSettings.LinkMemoryMax+1 <= self.linkCount {
		return nil, errDeviceBridgeLinkMemory
	}
	self.linkCount += 1
	return sync.OnceFunc(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.linkCount -= 1
	}), nil
}

// One receive window and the pool that every link of the host takes it from.
func (self *deviceLocalForwardingHost) linkWebRtcBudget(settings *DeviceLocalSettings) (ByteCount, *connect.TransferMemoryBudget) {
	self.linkWebRtc.once.Do(func() {
		self.linkWebRtc.receiveBufferByteCount, self.linkWebRtc.budget = deviceBridgeLinkWebRtcBudget(settings)
	})
	return self.linkWebRtc.receiveBufferByteCount, self.linkWebRtc.budget
}

// The pool that the direct connections of this device's links take their receive windows from, and one window: on a
// low-memory device the one that the VPN's take theirs from.
func deviceBridgeLinkWebRtcBudget(settings *DeviceLocalSettings) (receiveBufferByteCount ByteCount, budget *connect.TransferMemoryBudget) {
	if settings == nil || settings.WebRtcSettings == nil {
		return deviceLocalNetworkPeerP2pReceiveBufferByteCount,
			connect.NewTransferMemoryBudget(deviceBridgeLinkDirectMaxCount * deviceLocalNetworkPeerP2pReceiveBufferByteCount)
	}
	budget = settings.WebRtcSettings.MemoryBudget
	if settings.LowMemoryProfile && budget != nil {
		return settings.WebRtcSettings.ReceiveBufferSize, budget
	}
	receiveBufferByteCount = max(settings.WebRtcSettings.ReceiveBufferSize, deviceLocalNetworkPeerP2pReceiveBufferByteCount)
	var parent *connect.TransferMemoryBudget
	if budget != nil {
		parent = budget.Parent()
	}
	return receiveBufferByteCount, connect.NewTransferMemoryBudgetWithParent(deviceBridgeLinkDirectMaxCount*receiveBufferByteCount, parent)
}

// The settings of the window client of a link to target, held to this device's memory.
func (self *DeviceLocal) bridgeLinkClientSettings(apiUrl string, clientStrategy *connect.ClientStrategy, target connect.Id,
	webRtcReceiveBufferByteCount ByteCount, webRtcBudget *connect.TransferMemoryBudget,
) *connect.ClientSettings {
	settings := self.settings
	if settings == nil {
		return newDeviceClientSettings(connect.DefaultClientSettings(), apiUrl, clientStrategy)
	}
	client := newDeviceClientSettings(
		newDeviceLocalDefaultClientSettings(settings.SequenceBufferSize, settings.MemoryTargetByteCount, settings.LowMemoryProfile),
		apiUrl,
		clientStrategy,
	)
	client.PlatformClock = self.platformClock
	client.Log = self.log
	// before the phone's counts, which read whether a pool is there
	if own := settings.SendBufferSettings; own != nil {
		client.SendBufferSettings.ResendQueueBudget = own.ResendQueueBudget
		client.SendBufferSettings.SequenceMemoryByteCount = own.SequenceMemoryByteCount
	}
	if own := settings.ReceiveBufferSettings; own != nil {
		client.ReceiveBufferSettings.ReceiveQueueBudget = own.ReceiveQueueBudget
		client.ReceiveBufferSettings.ReceiveHeadRecoveryBudget = own.ReceiveHeadRecoveryBudget
		client.ReceiveBufferSettings.PackQueueBudget = own.PackQueueBudget
		client.ReceiveBufferSettings.SuccessorBudget = own.SuccessorBudget
	}
	countDeviceStreamAuthorizationsIn(client, self.transferMemory.dialBudget())
	applyMobileLowMemoryClientSettingsForPlatform(client, settings.MemoryTargetByteCount, settings.LowMemoryProfile)
	copyDeviceLocalReceiveSizingToWindow(client.ReceiveBufferSettings, settings)
	applyDeviceLocalDestinationWebRtcSettings(client.WebRtcSettings, true, &target, webRtcReceiveBufferByteCount, webRtcBudget)
	if own := settings.WebRtcSettings; own != nil {
		client.WebRtcSettings.UseEgressOnlyIceInterfaces = own.UseEgressOnlyIceInterfaces
	}
	return client
}

// Holds a link's multi client to this device's memory, its window and its flows' idles as the bridge set them.
func (self *DeviceLocal) applyBridgeLinkMemory(link *connect.MultiClientSettings) {
	settings := self.settings
	if settings == nil {
		return
	}
	windowSizes, tcpIdleTimeout := maps.Clone(link.WindowSizes), link.TcpSequenceIdleTimeout
	applyMobileLowMemoryMultiClientSettingsForPlatform(link, settings.MemoryTargetByteCount, settings.LowMemoryProfile)
	link.WindowSizes, link.TcpSequenceIdleTimeout = windowSizes, tcpIdleTimeout
	link.LocalUserNatSettings = deviceMultiClientLocalUserNatSettings(settings, self.transferMemory, self.log)
	// the uploads fit what the packet gate lets out, which a link's packets pass as an exit's do
	link.EgressMaxOutstandingByteCount = self.mobilePacketPressure.maxByteCount()
	link.PlatformClock = self.platformClock
	link.Log = self.log
}
