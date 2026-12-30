//go:build !ios_extension

// The tests of device_remote_read_storm_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_remote_read_storm_test.go
// builds there.
package sdk

import (
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The ios log: an app with the identity view controller open, whose store reads
// the own identity and the rows again at each tell, and several providers that
// stay as they are. The requests end once the app has them.
func TestDeviceRemoteIdentityViewControllerEndsItsReadsWithSeveralProviders(t *testing.T) {
	backend := &stormTestDeviceRpc{providerIdentities: stormTestProviderIdentities(5)}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		vc := newPostQuantumIdentityViewController(remote.ctx, remote)
		defer vc.Close()
		var rows stormTestShared[*PostQuantumIdentityRowList]
		sub := vc.AddPostQuantumIdentityListener(stormTestListener(func() {
			rows.update(func(*PostQuantumIdentityRowList) *PostQuantumIdentityRowList {
				vc.GetOwnIdentity()
				return vc.GetProviderIdentityRows()
			})
		}))
		defer sub.Close()
		vc.Start()

		time.Sleep(5 * stormTestChangedInterval)
		synctest.Wait()
		settledIdentityCalls := backend.callCount("GetProviderIdentities")
		settledKeyCalls := backend.callCount("GetPublicIdentityKey")
		if rows := rows.get(); rows == nil || rows.Len() != 5 {
			t.Fatal("the app does not have the 5 providers")
		}
		// the first read, and the one after its tell
		if settledIdentityCalls != 2 || settledKeyCalls != 2 {
			t.Errorf("the app asked for the providers %d times and for its key %d times while nothing changed, want 2 of each",
				settledIdentityCalls, settledKeyCalls)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if calls := backend.callCount("GetProviderIdentities"); calls != settledIdentityCalls {
			t.Errorf("the app asked for the providers %d more times in a minute while nothing changed", calls-settledIdentityCalls)
		}
	})
}

// The same loop of the peer list: the peer view controller reads the peers in
// the tell itself.
func TestDeviceRemotePeerViewControllerEndsItsReadsWithSeveralPeers(t *testing.T) {
	peers := []*NetworkPeerRpc{}
	for i := range 4 {
		peers = append(peers, &NetworkPeerRpc{ClientId: connect.NewId(), ProvideEnabled: true, DeviceName: fmt.Sprintf("device %d", i)})
	}
	backend := &stormTestDeviceRpc{}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		// The peers wait until the view has started and drawn the empty list.
		// Peers that came before would be all the view draws: it leaves out the
		// opening read's older list (PeerViewController.update).
		started := make(chan struct{})
		backend.networkPeers = func(call int) *NetworkPeersRpc {
			<-started
			return &NetworkPeersRpc{Connected: stormTestTurned(peers, call), DisconnectedCount: 1}
		}
		vc := newPeerViewController(remote.ctx, remote)
		defer vc.Close()
		var redraws atomic.Int32
		sub := vc.AddPeersListener(stormTestListener(func() { redraws.Add(1) }))
		defer sub.Close()
		vc.Start()
		close(started)

		time.Sleep(time.Minute)
		synctest.Wait()
		if count := vc.GetPeerCount(); count != 4 {
			t.Fatalf("the app has %d peers, want 4", count)
		}
		// the first read only: a tell hands the view its peers
		// (PeerViewController.update); the empty list, then the peers
		if calls := backend.callCount("GetNetworkPeers"); calls != 1 {
			t.Errorf("the app asked for the peers %d times in a minute while nothing changed, want 1", calls)
		}
		if redraws := redraws.Load(); redraws != 2 {
			t.Errorf("the app drew the peers %d times while nothing changed, want 2", redraws)
		}
	})
}

// The contract details screen, which reads both directions at each tell, at
// most once a second: it read and drew every second with no traffic at all.
func TestDeviceRemoteContractDetailsEndTheirReadsWithSeveralContracts(t *testing.T) {
	contracts := []*ContractDetailsRpc{}
	for range 3 {
		contractId := connect.NewId()
		contracts = append(contracts, &ContractDetailsRpc{
			ContractId:            &contractId,
			ContractUsedByteCount: 1024,
			ContractByteCount:     4096,
			Status:                ContractStatusOpen,
		})
	}
	for _, provider := range []bool{false, true} {
		backend := &stormTestDeviceRpc{contractDetails: func(call int) []*ContractDetailsRpc {
			return stormTestTurned(contracts, call)
		}}
		egressMethod, ingressMethod := "GetEgressContractDetails", "GetIngressContractDetails"
		if provider {
			egressMethod, ingressMethod = "GetProviderEgressContractDetails", "GetProviderIngressContractDetails"
		}
		runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
			vc := newContractDetailsViewController(remote.ctx, remote, provider)
			defer vc.Close()
			vc.Start()

			time.Sleep(time.Minute)
			synctest.Wait()
			for _, method := range []string{egressMethod, ingressMethod} {
				// the first read, the recompute after its tell, and at most one
				// for the other direction's
				if calls := backend.callCount(method); calls < 1 || 3 < calls {
					t.Errorf("the contract details called %s %d times in a minute while nothing changed, want at most 3", method, calls)
				}
			}
		})
	}
}
