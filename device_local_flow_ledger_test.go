package sdk

// The window multi client's flows' ledger (DeviceLocalSettings.flowMemoryTargetFraction):
// a slice of its own taken out of the transfer root, as the connect ledger
// is, so the transfer data and the flows never take each other's room.

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// At the iOS packet tunnel's 32/32 the flows' ledger is 512 KiB, a sixty-fourth
// of the target, its own root, and out of the transfer root: a root filled to
// its total by the client's owners leaves the flows their whole ledger, and
// flows filling their ledger leave the root's owners theirs. The device's
// memory total counts it beside the root, and its window multi client counts
// its flows in it, with the tunnel nat's cap, 1,169 generations, as its flow
// table's plain count cap.
func TestDeviceLocalFlowLedgerIsASliceOfItsOwnOutOfTheRoot(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &memoryBoundIosFlowPathEmptyGenerator{}
	}
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	memory := device.transferMemory
	flows := memory.flowBudget()
	if flows == nil || flows.TotalByteCount() != 512*1024 || flows.Parent() != nil {
		t.Fatalf("the flows' ledger is %v, want its own root of 512 KiB", flows)
	}
	_, clientShare, _, providerShare := deviceMemoryShares(device.settings)
	if got, want := memory.root.TotalByteCount(), clientShare+providerShare-memory.dialBudget().TotalByteCount()-flows.TotalByteCount(); got != want {
		t.Fatalf("the transfer root holds %d, want %d: the connect ledger and the flows come out of it", got, want)
	}

	// a full root leaves the flows their ledger, and full flows the root
	rootFree := memory.root.Available()
	if !memory.client.TryReserve(rootFree) || memory.root.Available() != 0 || !flows.TryReserve(flows.TotalByteCount()) {
		t.Fatal("the root's owners and the flows did not each fill their own")
	}
	usage := device.MemoryUsed()
	if usage.TotalByteCount != usage.DnsByteCount+usage.TransferRootUsedByteCount+usage.DialLedgerUsedByteCount+
		int64(flows.TotalByteCount())+usage.PlatformTransportUsedByteCount {
		t.Fatalf("the device's memory total %d does not count the flows' %d beside the root", usage.TotalByteCount, flows.TotalByteCount())
	}
	memory.client.Release(rootFree)
	flows.Release(flows.TotalByteCount())

	device.SetConnectLocation(testingStoredLocation("flow-ledger"))
	multi := memoryBoundIosFlowPathMultiClient(t, device)
	if got := multi.FlowTableCap(); got != 1169 {
		t.Fatalf("the flow table's cap is %d, want the tunnel nat's 1,169", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := device.CloseAndWait(ctx); err != nil {
		t.Fatal(err)
	}
}
