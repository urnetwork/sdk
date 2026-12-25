//go:build !ios

package sdk

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// A full tunnel packet, as a download brings them.
const waitingMessagesPayloadByteCount = 1400

// Longer than any wait these tests expect; only a hang reaches it.
const waitingMessagesWatchdog = 60 * time.Second

func waitingMessagesPhoneSettings(target ByteCount) *DeviceLocalSettings {
	settings := defaultDeviceLocalSettingsWithProfile(target, true)
	settings.HostedIncompatible = true
	settings.KeepWindowClientKeysLocal = true
	return settings
}

// The profile of a computer's app, which hands its target to the public
// constructor.
func waitingMessagesDesktopSettings(target ByteCount) *DeviceLocalSettings {
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(target, "linux")
	settings.HostedIncompatible = true
	settings.KeepWindowClientKeysLocal = true
	return settings
}

// Offers packets of one download to a real window client of the device while
// the app is busy with the first one, up to the first packet the client does
// not take. Returns how many wait then, and what the device counts for them.
func testingWaitingMessagesTaken(t *testing.T, settings *DeviceLocalSettings) (waiting int, countedByteCount ByteCount) {
	t.Helper()
	clientSettings := testingWindowClientSettings(t, settings)
	receive := clientSettings.ReceiveBufferSettings
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source, sequence := connect.NewId(), connect.NewId()
	outcomes := make(chan bool, 1)
	receive.ProgressObserver = func(event connect.TransferProgressEvent) {
		if event.Stage == "receive_pack_end" && event.PeerId == source {
			select {
			case outcomes <- event.Success:
			case <-ctx.Done():
			}
		}
	}
	client := connect.NewClient(ctx, connect.NewId(), connect.NewNoContractClientOob(), clientSettings)
	client.ContractManager().AddNoContractPeer(source)
	incoming, outgoing := make(connect.Route), make(connect.Route)
	_, transport, properties := h1OwnerRelayTransports(client.ClientId())
	client.RouteManager().UpdateTransportWithProperties(transport, []connect.Route{incoming}, properties)
	client.RouteManager().UpdateTransport(connect.NewSendGatewayTransport(), []connect.Route{outgoing})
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
	entered, release := make(chan struct{}, 1), make(chan struct{})
	client.AddReceiveCallback(func(path connect.TransferPath, _ []*protocol.Frame, _ connect.Peer) {
		if path.SourceId != source {
			return
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	})
	defer func() {
		close(release)
		join, cancelJoin := context.WithTimeout(context.Background(), waitingMessagesWatchdog)
		defer cancelJoin()
		if err := client.CloseAndWait(join); err != nil {
			t.Error(err)
		}
		cancel()
		<-drained
		for _, budget := range []*connect.TransferMemoryBudget{receive.PackQueueBudget, receive.ReceiveQueueBudget} {
			if budget != nil && budget.UsedByteCount() != 0 {
				t.Errorf("%d bytes stay counted after the client closed", budget.UsedByteCount())
			}
		}
	}()
	offer := func(number int) bool {
		t.Helper()
		wire, err := connect.ProtoMarshal(&protocol.TransferFrame{
			TransferPath: connect.TransferPath{SourceId: source, DestinationId: client.ClientId()}.ToProtobuf(),
			Pack: &protocol.Pack{MessageId: connect.NewId().Bytes(), SequenceId: sequence.Bytes(),
				SequenceNumber: uint64(number), Head: number == 0,
				Frames: []*protocol.Frame{{MessageType: protocol.MessageType_TestSimpleMessage,
					MessageBytes: make([]byte, waitingMessagesPayloadByteCount)}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case incoming <- wire:
		case <-time.After(waitingMessagesWatchdog):
			t.Fatal("the client stopped reading its carrier")
		}
		select {
		case taken := <-outcomes:
			return taken
		case <-time.After(waitingMessagesWatchdog):
			t.Fatal("the client did not decide on a packet")
			return false
		}
	}
	if !offer(0) {
		t.Fatal("the first packet was refused")
	}
	select {
	case <-entered:
	case <-time.After(waitingMessagesWatchdog):
		t.Fatal("the first packet did not reach the app")
	}
	// every limit under test is far below this
	for number := 1; number < 1<<16; number++ {
		if !offer(number) {
			budget := receive.ReceiveQueueBudget
			if parent := budget.Parent(); parent != nil {
				budget = parent
			}
			return number - 1, budget.UsedByteCount()
		}
	}
	t.Fatal("the client took packets without a limit")
	return 0, 0
}

// Root cause: a computer's device had no budget for the packets that wait for
// their connection, so each connection kept connect's small fixed limit
// whatever memory the device was given. After a lost packet the ones behind it
// arrive at once, and the computer refused a part of them that a phone with a
// quarter of its memory takes.
func TestComputerTakesTheBurstASmallerPhoneTakes(t *testing.T) {
	phone, _ := testingWaitingMessagesTaken(t, waitingMessagesPhoneSettings(32*1024*1024))
	desktop, countedByteCount := testingWaitingMessagesTaken(t, waitingMessagesDesktopSettings(128*1024*1024))
	if desktop < phone {
		t.Fatalf("a computer with 128 MiB takes %d packets at once, a phone with 32 MiB takes %d", desktop, phone)
	}
	if heldByteCount := ByteCount(desktop * waitingMessagesPayloadByteCount); countedByteCount < heldByteCount {
		t.Fatalf("the computer holds %d bytes of waiting packets and counts %d", heldByteCount, countedByteCount)
	}
}

// The budget for waiting packets comes from the memory target alone. The
// phones' sizes are literal: they are the ones the phones had before computers
// got theirs.
func TestWaitingPacketsBudgetFollowsTheMemoryTarget(t *testing.T) {
	const mib = ByteCount(1024 * 1024)
	for _, target := range []ByteCount{128 * mib, 256 * mib} {
		receive := testingWindowClientSettings(t, waitingMessagesDesktopSettings(target)).ReceiveBufferSettings
		pack, queue := receive.PackQueueBudget, receive.ReceiveQueueBudget
		if pack == nil {
			t.Fatalf("a computer with %d MiB has no budget for waiting packets", target/mib)
		}
		if share := target / 16; pack.TotalByteCount() < share {
			t.Errorf("a computer with %d MiB keeps %d bytes for waiting packets, want at least %d", target/mib, pack.TotalByteCount(), share)
		}
		if pack.Parent() == nil || pack.Parent() != queue.Parent() || pack.Parent().TotalByteCount() > target {
			t.Errorf("a computer with %d MiB does not count its waiting packets with the others it received", target/mib)
		}
	}
	for _, phone := range []struct{ target, pack, queue ByteCount }{
		{target: 24 * mib, pack: 1635778, queue: 1635778},
		{target: 32 * mib, pack: 2181038, queue: 7633633},
		{target: 64 * mib, pack: 4362076, queue: 15267266},
	} {
		receive := testingWindowClientSettings(t, waitingMessagesPhoneSettings(phone.target)).ReceiveBufferSettings
		if pack, queue := receive.PackQueueBudget.TotalByteCount(), receive.ReceiveQueueBudget.TotalByteCount(); pack != phone.pack || queue != phone.queue {
			t.Errorf("a phone with %d MiB: waiting %d, received %d; want %d and %d", phone.target/mib, pack, queue, phone.pack, phone.queue)
		}
	}
	receive := testingWindowClientSettings(t, waitingMessagesDesktopSettings(0)).ReceiveBufferSettings
	if receive.PackQueueBudget != nil || receive.ReceiveQueueBudget.Parent() != nil {
		t.Error("a device without a memory target got a budget for waiting packets")
	}
}
