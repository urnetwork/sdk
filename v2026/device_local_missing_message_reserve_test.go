package sdk

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// A full tunnel packet, as a download brings them.
const missingMessagePayloadByteCount = 1400

// The settings of a window client of the device, and the device's budgets, as
// DeviceLocal builds them while it provides for nobody. Every channel in them
// belongs to the caller's bubble.
func missingMessageWindowClientSettings(settings *DeviceLocalSettings) *connect.ClientSettings {
	settings.AllowProvider = false
	phone, target := settings.LowMemoryProfile, settings.MemoryTargetByteCount
	memory := newDeviceLocalTransferMemoryForPlatform(settings, phone)
	configureDeviceLocalClientMemoryForPlatform(settings, memory, phone)
	device := &DeviceLocal{settings: settings, transferMemory: memory}
	device.applyProvideMemorySharesWithLock(false)

	clientSettings := newDeviceClientSettings(
		newDeviceLocalDefaultClientSettings(settings.SequenceBufferSize, target, phone), "", nil,
	)
	shared, receive := settings.ReceiveBufferSettings, clientSettings.ReceiveBufferSettings
	clientSettings.SendBufferSettings.ResendQueueBudget = settings.SendBufferSettings.ResendQueueBudget
	receive.ReceiveQueueBudget = shared.ReceiveQueueBudget
	receive.ReceiveHeadRecoveryBudget = shared.ReceiveHeadRecoveryBudget
	receive.PackQueueBudget = shared.PackQueueBudget
	applyMobileLowMemoryClientSettingsForPlatform(clientSettings, target, phone)
	copyDeviceLocalReceiveSizingToWindow(receive, settings)

	clientSettings.EncryptionSettings.Mode = connect.EncryptionModeOff
	clientSettings.SkipClientKeyPublication = true
	clientSettings.ControlPingTimeout = 0
	// the bubble's clock starts before contracts were enabled
	clientSettings.ContractManagerSettings.NetworkEventTimeEnableContracts = time.Unix(0, 0)
	clientSettings.Log = connect.NewNoopLogger()
	return clientSettings
}

// One sender to the device. It repeats a message with the message's own id.
type missingMessageSender struct {
	sourceId   connect.Id
	sequenceId connect.Id
	contract   *protocol.Frame
	messageIds map[int]connect.Id
}

// A real window client of the device, with the wire in the test's hands.
type missingMessageFixture struct {
	t        *testing.T
	settings *connect.ClientSettings
	client   *connect.Client
	incoming connect.Route
	// what one message takes of the device's receive budget
	messageByteCount ByteCount

	stateLock sync.Mutex
	// messages the app got, by sender
	delivered map[connect.Id]int
	// senders whose messages the app keeps waiting until release closes
	busy    map[connect.Id]bool
	release chan struct{}
}

func (self *missingMessageFixture) deliveredCount(sender *missingMessageSender) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.delivered[sender.sourceId]
}

// A sender with a contract the device granted.
func (self *missingMessageFixture) newSender() *missingMessageSender {
	self.t.Helper()
	sender := &missingMessageSender{sourceId: connect.NewId(), sequenceId: connect.NewId(), messageIds: map[int]connect.Id{}}
	secretKey, ok := self.client.ContractManager().GetProvideSecretKey(protocol.ProvideMode_Network)
	if !ok {
		self.t.Fatal("the client has no key for contracts")
	}
	storedContractBytes, err := connect.ProtoMarshal(&protocol.StoredContract{
		ContractId:                 connect.NewId().Bytes(),
		TransferByteCount:          1 << 30,
		SourceId:                   sender.sourceId.Bytes(),
		DestinationId:              self.client.ClientId().Bytes(),
		DestinationClientPublicKey: self.client.ClientKeyManager().PublicKey(),
	})
	if err != nil {
		self.t.Fatal(err)
	}
	sender.contract, err = connect.ToFrame(&protocol.Contract{
		StoredContractBytes: storedContractBytes,
		StoredContractHmac:  connect.SignStoredContract(self.settings.ContractManagerSettings, secretKey, storedContractBytes),
		ProvideMode:         protocol.ProvideMode_Network,
	}, connect.DefaultProtocolVersion)
	connect.MessagePoolReturn(storedContractBytes)
	if err != nil {
		self.t.Fatal(err)
	}
	return sender
}

// Writes the numbered message to the device, which has not looked at it yet.
func (self *missingMessageFixture) write(sender *missingMessageSender, number int) {
	self.t.Helper()
	messageId, ok := sender.messageIds[number]
	if !ok {
		messageId = connect.NewId()
		sender.messageIds[number] = messageId
	}
	pack := &protocol.Pack{
		MessageId:      messageId.Bytes(),
		SequenceId:     sender.sequenceId.Bytes(),
		SequenceNumber: uint64(number),
		Frames: []*protocol.Frame{{
			MessageType:  protocol.MessageType_IpIpPacketFromProvider,
			Raw:          true,
			MessageBytes: make([]byte, missingMessagePayloadByteCount),
		}},
	}
	if number == 0 {
		pack.Head, pack.ContractFrame = true, sender.contract
	}
	wire, err := connect.ProtoMarshal(&protocol.TransferFrame{
		TransferPath: connect.TransferPath{SourceId: sender.sourceId, DestinationId: self.client.ClientId()}.ToProtobuf(),
		Pack:         pack,
	})
	if err != nil {
		self.t.Fatal(err)
	}
	self.incoming <- wire
}

// Whether the device's receive budget has no room for one more message.
func (self *missingMessageFixture) full() bool {
	budget := self.settings.ReceiveBufferSettings.ReceiveQueueBudget
	return 0 < self.messageByteCount && budget.TotalByteCount()-budget.UsedByteCount() < self.messageByteCount
}

// Senders lose their second message each and go on until the device has no
// room left. The device keeps what it got for them until the lost one comes.
func (self *missingMessageFixture) fill() []*missingMessageSender {
	self.t.Helper()
	const batch = 8
	receive := self.settings.ReceiveBufferSettings
	senders := []*missingMessageSender{}
	for !self.full() {
		if len(senders) == 8 {
			self.t.Fatalf("%d senders do not fill the device: %d of %d bytes", len(senders),
				receive.ReceiveQueueBudget.UsedByteCount(), receive.ReceiveQueueBudget.TotalByteCount())
		}
		sender := self.newSender()
		senders = append(senders, sender)
		self.write(sender, 0)
		synctest.Wait()
		for number := 2; !self.full() && ByteCount(number*missingMessagePayloadByteCount) < receive.ReceiveQueueMaxByteCount; number += batch {
			usedByteCount := receive.ReceiveQueueBudget.UsedByteCount()
			for offset := range batch {
				self.write(sender, number+offset)
			}
			synctest.Wait()
			// a sender's first messages also reserve the room of the lost one
			if 2 < number {
				self.messageByteCount = max(self.messageByteCount,
					(receive.ReceiveQueueBudget.UsedByteCount()-usedByteCount)/batch)
			}
		}
	}
	return senders
}

// The sender's messages come up to the numbered one, each repeated twice if
// the device does not take it. Returns whether the app got them all.
func (self *missingMessageFixture) goesOn(sender *missingMessageSender, last int) bool {
	self.t.Helper()
	for number := self.deliveredCount(sender); number <= last; number++ {
		for range 3 {
			if number < self.deliveredCount(sender) {
				break
			}
			self.write(sender, number)
			synctest.Wait()
		}
		if self.deliveredCount(sender) <= number {
			return false
		}
	}
	return true
}

// While other connections fill the device's memory, one connection's lost
// message comes again. The connection has nothing behind the loss that could
// have kept room for it.
func testingMissingMessage(t *testing.T, newSettings func() *DeviceLocalSettings) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		settings := missingMessageWindowClientSettings(newSettings())
		receive := settings.ReceiveBufferSettings
		fixture := &missingMessageFixture{
			t:         t,
			settings:  settings,
			client:    connect.NewClient(ctx, connect.NewId(), connect.NewNoContractClientOob(), settings),
			incoming:  make(connect.Route, 1),
			delivered: map[connect.Id]int{},
			busy:      map[connect.Id]bool{},
			release:   make(chan struct{}),
		}
		client := fixture.client
		outgoing := make(connect.Route)
		client.RouteManager().UpdateTransport(connect.NewReceiveGatewayTransportWithType(connect.TransportTypeH1), []connect.Route{fixture.incoming})
		client.RouteManager().UpdateTransport(connect.NewSendGatewayTransport(), []connect.Route{outgoing})
		client.ContractManager().SetProvideModes(map[protocol.ProvideMode]bool{protocol.ProvideMode_Network: true})
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			for {
				select {
				case wire := <-outgoing:
					connect.MessagePoolReturn(wire)
				case <-ctx.Done():
					return
				}
			}
		}()
		client.AddReceiveCallback(func(path connect.TransferPath, frames []*protocol.Frame, _ connect.Peer) {
			fixture.stateLock.Lock()
			fixture.delivered[path.SourceId] += len(frames)
			busy := fixture.busy[path.SourceId]
			fixture.stateLock.Unlock()
			if busy {
				select {
				case <-fixture.release:
				case <-ctx.Done():
				}
			}
		})
		defer func() {
			cancel()
			if err := client.CloseAndWait(context.Background()); err != nil {
				t.Error(err)
			}
			<-drained
			for _, budget := range []*connect.TransferMemoryBudget{
				receive.ReceiveQueueBudget, receive.ReceiveHeadRecoveryBudget, receive.PackQueueBudget, receive.ReceiveQueueBudget.Parent(),
			} {
				if budget != nil && budget.UsedByteCount() != 0 {
					t.Errorf("%d bytes stay counted after the client closed", budget.UsedByteCount())
				}
			}
		}()

		connection := fixture.newSender()
		if !fixture.goesOn(connection, 0) {
			t.Fatal("the connection's first message was refused")
		}
		waiting := fixture.fill()
		t.Logf("%d connections fill %d bytes, %d for each message", len(waiting),
			receive.ReceiveQueueBudget.TotalByteCount(), fixture.messageByteCount)

		// the connection's second message is lost: the third comes first
		fixture.write(connection, 2)
		synctest.Wait()
		if !fixture.goesOn(connection, 4) {
			t.Errorf("the connection stands still at message %d while others wait for a lost message",
				fixture.deliveredCount(connection))
		}

		// the others get their lost message, but the app is busy with it
		fixture.stateLock.Lock()
		for _, sender := range waiting {
			fixture.busy[sender.sourceId] = true
		}
		fixture.stateLock.Unlock()
		for _, sender := range waiting {
			fixture.write(sender, 1)
			synctest.Wait()
			if fixture.deliveredCount(sender) < 2 {
				t.Fatal("a connection that kept room for its lost message did not get it")
			}
		}
		later := fixture.fill()
		if !fixture.goesOn(connection, 8) {
			t.Errorf("the connection stands still at message %d while the app is busy with others",
				fixture.deliveredCount(connection))
		}

		// with the others' memory free again, nothing else holds it up
		close(fixture.release)
		for _, sender := range later {
			fixture.write(sender, 1)
		}
		synctest.Wait()
		if fixture.full() {
			t.Fatal("the others keep their memory")
		}
		if !fixture.goesOn(connection, 12) {
			t.Fatalf("the connection stands still at message %d with free memory", fixture.deliveredCount(connection))
		}
	})
}

// A phone keeps a reserve for a connection's missing message.
func TestPhoneConnectionGoesOnWhileOthersHoldTheMemory(t *testing.T) {
	testingMissingMessage(t, func() *DeviceLocalSettings {
		return defaultDeviceLocalSettingsWithProfile(32*1024*1024, true)
	})
}

// A computer has to do the same. Root cause: once its device counted what it
// receives in one budget, a connection had no room of its own any more. One
// fast connection with a lost message could take the whole budget, and every
// other connection that missed a message then waited until it was free again.
func TestComputerConnectionGoesOnWhileOthersHoldTheMemory(t *testing.T) {
	// the computer apps' process budget, which sizes what one connection holds
	previous := connect.MemoryBudget()
	connect.SetMemoryBudget(384 * 1024 * 1024)
	defer connect.SetMemoryBudget(previous)
	testingMissingMessage(t, func() *DeviceLocalSettings {
		return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(128*1024*1024, "linux")
	})
}

// The window clients that a computer's device really builds share one reserve,
// and it follows the budget beside it when the device starts and stops
// providing: a larger one would never be used.
func TestComputerWindowClientsShareTheMissingMessageReserve(t *testing.T) {
	newSettings := func() *DeviceLocalSettings {
		return defaultDeviceLocalSettingsWithMemoryTargetForPlatform(128*1024*1024, "linux")
	}
	check := func(when string, receive *connect.ReceiveBufferSettings) {
		t.Helper()
		reserve, queue := receive.ReceiveHeadRecoveryBudget, receive.ReceiveQueueBudget
		if reserve == nil {
			t.Fatalf("%s: a computer has no reserve for a missing message", when)
		}
		if reserve == queue || reserve.Parent() == nil || reserve.Parent() != queue.Parent() {
			t.Errorf("%s: the reserve is not beside the budget of the received messages", when)
		}
		if reserve.TotalByteCount() != queue.TotalByteCount() {
			t.Errorf("%s: the reserve has %d bytes, the budget beside it %d", when, reserve.TotalByteCount(), queue.TotalByteCount())
		}
	}
	window := newSettings()
	window.HostedIncompatible = true
	window.KeepWindowClientKeysLocal = true
	check("window client", testingWindowClientSettings(t, window).ReceiveBufferSettings)

	settings := newSettings()
	settings.AllowProvider = true
	configureDeviceLocalClientMemoryForPlatform(settings, nil, false)
	device := &DeviceLocal{settings: settings}
	for _, provideActive := range []bool{false, true, false} {
		device.applyProvideMemorySharesWithLock(provideActive)
		check("provide changed", settings.ReceiveBufferSettings)
	}
	// a computer's provider has a receive budget of its own, without a parent
	provider := newDeviceClientSettings(&settings.ClientSettings, "", nil)
	_, _, _, providerShare := deviceMemoryShares(settings)
	configureDeviceLocalProviderMemory(provider, providerShare, nil)
	if provider.ReceiveBufferSettings.ReceiveHeadRecoveryBudget != nil {
		t.Error("the provider took the reserve of the device's own traffic")
	}
}
