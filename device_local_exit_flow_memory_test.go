package sdk

import (
	"net"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

// A phone that shares its connection, on the packet tunnel's memory policy, with
// the exit it builds and others' connections through it.
type sharingPhone struct {
	t            *testing.T
	device       *DeviceLocal
	memory       *deviceLocalTransferMemory
	exit         *connect.LocalUserNat
	upstreams    *memoryBoundIosNatUpstreams
	clients      []connect.TransferPath
	attemptCount int
}

func newSharingPhone(t *testing.T, clientCount int) *sharingPhone {
	t.Helper()
	memoryBoundIosNatSetProcessTarget(t)
	self := &sharingPhone{t: t, upstreams: newMemoryBoundIosNatReportingUpstreams("", 1024)}
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "android", true)
	settings.DisableLogging = true
	// the brake measures the process, which here is every other test's too
	settings.memoryBrake = nil
	settings.ProviderDialContextSettings = &connect.DialContextSettings{DialContext: self.upstreams.dial}
	self.device = newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), settings, true)
	self.memory = self.device.transferMemory
	self.device.stateLock.Lock()
	defer self.device.stateLock.Unlock()
	self.device.provideMode = ProvideModePublic
	self.device.applyProvideMemorySharesWithLock(true)
	if err := self.device.ensureRemoteUserNatProviderWithLock(); err != nil {
		t.Fatalf("the phone built no exit: %v", err)
	}
	self.exit = self.device.remoteUserNatProviderLocalUserNat
	for range clientCount {
		self.clients = append(self.clients, connect.SourceId(connect.NewId()))
	}
	return self
}

// Opens a connection of the next client, and tells whether it found room.
func (self *sharingPhone) open() bool {
	self.t.Helper()
	client := self.attemptCount % len(self.clients)
	self.attemptCount += 1
	refused := self.exit.FlowStats().TcpFlowLedgerRefusalCount
	packet := connect.MessagePoolCopy(memoryBoundIosNatTcpPacket(
		net.IPv4(192, 0, 2, 10).To4(), 10000+self.attemptCount, net.IPv4(203, 0, 113, byte(1+client)).To4(), 443,
	))
	if !self.exit.SendPacket(self.clients[client], protocol.ProvideMode_Network, packet, time.Second) {
		connect.MessagePoolReturn(packet)
		return false
	}
	failsafe := time.After(30 * time.Second)
	for {
		select {
		case <-self.upstreams.dials:
			self.requireWithinLimits()
			return true
		case <-time.After(time.Millisecond):
			if refused < self.exit.FlowStats().TcpFlowLedgerRefusalCount {
				self.requireWithinLimits()
				return false
			}
		case <-failsafe:
			self.t.Fatalf("connection %d neither opened nor was refused", self.attemptCount)
		}
	}
}

func (self *sharingPhone) requireWithinLimits() {
	self.t.Helper()
	for name, ledger := range map[string]*connect.TransferMemoryBudget{
		"root": self.memory.root, "client": self.memory.client, "provider": self.memory.provider, "exit": self.memory.nat,
	} {
		if ledger.TotalByteCount() < ledger.UsedByteCount() {
			self.t.Fatalf("after connection %d the %s ledger holds %d of %d bytes", self.attemptCount, name, ledger.UsedByteCount(), ledger.TotalByteCount())
		}
	}
}

// Takes what a ledger has left but for a packet's room.
func (self *sharingPhone) fill(ledger *connect.TransferMemoryBudget) {
	self.t.Helper()
	if others := ledger.Available() - connect.NatFixedClaimProgressByteCount(); 0 < others {
		if !ledger.TryReserve(others) {
			self.t.Fatalf("a ledger with %d bytes free refused %d", ledger.Available(), others)
		}
		self.t.Cleanup(func() { ledger.Release(others) })
	}
}

// Two others' pages of eight names each, with their lookups and what they load
// next, have room beside one another, also while a download holds what the exit
// may hold of data.
func TestSharingPhoneHasRoomForOthersPages(t *testing.T) {
	const pageConnectionCount = 12
	phone := newSharingPhone(t, 2)
	for index := range pageConnectionCount {
		if !phone.open() {
			t.Fatalf("connection %d of two pages found no room", index+1)
		}
	}
	phone.fill(phone.memory.nat)
	for index := range pageConnectionCount {
		if !phone.open() {
			t.Fatalf("connection %d beside a download found no room", index+1)
		}
	}
}

// A phone whose room for others is full, connections and data, still takes what
// is next in its own downloads and sends its own connects.
func TestSharingPhoneKeepsRoomForItsOwnTraffic(t *testing.T) {
	const ownByteCount = 2 * 1024 * 1024
	phone := newSharingPhone(t, 10)
	openCount := 0
	for phone.open() {
		openCount += 1
	}
	phone.fill(phone.memory.nat)
	phone.fill(phone.memory.provider)
	for phone.open() {
		openCount += 1
	}
	t.Logf("%d connections of others are open, and the root holds %d of %d bytes", openCount, phone.memory.root.UsedByteCount(), phone.memory.root.TotalByteCount())
	client := &phone.device.settings.ClientSettings
	reserve := func(name string, ledger *connect.TransferMemoryBudget, byteCount ByteCount) {
		if !ledger.TryReserve(byteCount) {
			t.Fatalf("the phone's own %s found no room for %d bytes, %d are free", name, byteCount, ledger.Available())
		}
		t.Cleanup(func() { ledger.Release(byteCount) })
	}
	reserve("connect", client.SendBufferSettings.ResendQueueBudget, 4*1024)
	reserve("next message", client.ReceiveBufferSettings.ReceiveQueueBudget, 64*1024)
	reserve("traffic", phone.memory.client, ownByteCount-(4+64)*1024)
	phone.requireWithinLimits()
}
