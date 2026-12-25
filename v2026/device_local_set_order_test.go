package sdk

import (
	"slices"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Open contracts that move no bytes, `count` in each direction, put into the
// device as the contract stats epoch does. Enough of them that two walks of
// one map practically never list them the same.
func testing_addIdleContracts(device *DeviceLocal, count int) {
	us := connect.NewId()
	events := []*connect.ContractStatsEvent{}
	for range count {
		for _, receive := range []bool{false, true} {
			path := connect.TransferPath{SourceId: us, DestinationId: connect.NewId()}
			if receive {
				path = path.Reverse()
			}
			events = append(events, &connect.ContractStatsEvent{
				ContractId:        connect.NewId(),
				Receive:           receive,
				Path:              path,
				TransferByteCount: 10000,
				UsedByteCount:     1000,
				Open:              true,
			})
		}
	}
	device.updateContractStatsEvents(events)
}

// The device's contracts, its provide secret keys and its network peers are
// sets it keeps in maps. Each reading lists them in id order, so a set that
// did not change reads the same.
func TestDeviceLocalListsSetsInIdOrder(t *testing.T) {
	pair := newTestingBlockActionWindowPair(t)
	testing_addIdleContracts(pair.device, 100)
	pair.device.SetProvideMode(ProvideModePublic)
	pair.device.InitProvideSecretKeys()

	for range 20 {
		for _, details := range []*ContractDetailsList{
			pair.device.GetEgressContractDetails(),
			pair.device.GetIngressContractDetails(),
		} {
			if details.Len() != 100 {
				t.Fatalf("%d contracts listed, want 100", details.Len())
			}
			if !slices.IsSortedFunc(details.getAll(), func(a *ContractDetails, b *ContractDetails) int {
				return a.ContractId.Cmp(b.ContractId)
			}) {
				t.Fatal("the contracts are not listed in id order")
			}
		}
		secretKeys := pair.device.GetProvideSecretKeys()
		if secretKeys.Len() < 2 {
			t.Fatalf("%d provide secret keys listed, want one for each mode", secretKeys.Len())
		}
		if !slices.IsSortedFunc(secretKeys.getAll(), func(a *ProvideSecretKey, b *ProvideSecretKey) int {
			return a.ProvideMode - b.ProvideMode
		}) {
			t.Fatal("the provide secret keys are not listed in mode order")
		}
	}
}

// Runs `start`, and returns once the background reads it started have landed
// and the listeners they tell were told. The bound ends a broken run.
func testingDeviceRemoteReadsEnded(t *testing.T, remote *DeviceRemote, start func()) {
	t.Helper()
	testingDeviceRemoteGetAfterRead(t, remote, func() struct{} {
		if start != nil {
			start()
			start = nil
		}
		return struct{}{}
	})
	reports := func() *DeviceRemoteRpc {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return remote.reports
	}()
	if reports == nil || !reports.drain() {
		t.Fatal("the connection to the device ended")
	}
}
