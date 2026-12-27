//go:build !ios_extension

// The tests of device_rpc_provider_state_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_rpc_provider_state_test.go
// builds there.
package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Defect 1: a browser-state remote of a providing device reads the provider
// packet stats -- the data a provider app shows as provided -- from the getter
// and through the contract view controller, which polls that getter. Before,
// the getter answered nil whenever no synchronous rpc service was published,
// which for a browser remote is always.
func TestBrowserStateRemoteReadsProviderPacketStats(t *testing.T) {
	_, deviceLocal, deviceRemote := testingNewBrowserStateProviderPair(t)
	listener := newTestingProviderContractDetailsListener()
	sub := deviceRemote.AddProviderIngressContractDetailsChangeListener(listener)
	defer sub.Close()

	// the traffic of an earlier provider generation, which the device's
	// provider packet stats carry for the life of the device
	func() {
		deviceLocal.stateLock.Lock()
		defer deviceLocal.stateLock.Unlock()
		deviceLocal.providerPacketStatsBase = connect.PacketStats{
			RemoteEgressPacketCount:  3,
			RemoteEgressByteCount:    3 * 1024,
			RemoteIngressPacketCount: 7,
			RemoteIngressByteCount:   7 * 1024,
		}
	}()
	want := deviceLocal.GetProviderPacketStats()
	testingProviderStateBarrier(t, deviceLocal, listener)

	got := deviceRemote.GetProviderPacketStats()
	if got == nil {
		t.Fatal("the browser-state remote read no provider packet stats")
	}
	connect.AssertEqual(t, got.RemoteEgressByteCount, want.RemoteEgressByteCount)
	connect.AssertEqual(t, got.RemoteIngressByteCount, want.RemoteIngressByteCount)
	connect.AssertEqual(t, got.RemoteEgressPacketCount, want.RemoteEgressPacketCount)
	connect.AssertEqual(t, got.RemoteIngressPacketCount, want.RemoteIngressPacketCount)

	vc := deviceRemote.OpenContractViewController()
	defer deviceRemote.CloseContractViewController(vc)
	// a sample made now polls the getter above
	vc.sample()
	vcPacketStats := vc.GetProviderPacketStats()
	if vcPacketStats == nil {
		t.Fatal("the contract view controller read no provider packet stats")
	}
	connect.AssertEqual(t, vcPacketStats.RemoteEgressByteCount, want.RemoteEgressByteCount)
	connect.AssertEqual(t, vcPacketStats.RemoteIngressByteCount, want.RemoteIngressByteCount)
}

// Defect 2: a browser-state remote of a device serving a client reads the
// provider contract rows and stats of both directions, and the provider
// contract details view controller built on it counts the client. Before, the
// getters answered nil, so the controller -- which reads the rows back from
// the getters whenever a listener fires -- showed no client served.
func TestBrowserStateRemoteReadsProviderContracts(t *testing.T) {
	_, deviceLocal, deviceRemote := testingNewBrowserStateProviderPair(t)
	ingressListener := newTestingProviderContractDetailsListener()
	ingressSub := deviceRemote.AddProviderIngressContractDetailsChangeListener(ingressListener)
	defer ingressSub.Close()
	egressListener := newTestingProviderContractDetailsListener()
	egressSub := deviceRemote.AddProviderEgressContractDetailsChangeListener(egressListener)
	defer egressSub.Close()

	vc := deviceRemote.OpenProviderContractDetailsViewController()
	defer deviceRemote.CloseContractDetailsViewController(vc)
	rowsChanged := make(chan struct{}, 1)
	rowsSub := vc.AddContractRowsListener(&testing_contractRowsListener{
		onChange: func() {
			select {
			case rowsChanged <- struct{}{}:
			default:
			}
		},
	})
	defer rowsSub.Close()
	vc.Start()

	provider := connect.NewId()
	client := connect.NewId()
	stream := connect.NewId()
	ingressContractId := connect.NewId()
	egressContractId := connect.NewId()
	deviceLocal.updateProviderContractStatsEvents([]*connect.ContractStatsEvent{
		{
			ContractId:         ingressContractId,
			Receive:            true,
			Path:               connect.TransferPath{SourceId: client, DestinationId: provider, StreamId: stream},
			TransferByteCount:  64 * 1024,
			UsedByteCount:      4 * 1024,
			UsedByteCountDelta: 4 * 1024,
			Open:               true,
		},
		{
			ContractId:         egressContractId,
			Receive:            false,
			Companion:          true,
			Path:               connect.TransferPath{SourceId: provider, DestinationId: client, StreamId: stream},
			TransferByteCount:  64 * 1024,
			UsedByteCount:      2 * 1024,
			UsedByteCountDelta: 2 * 1024,
			Open:               true,
		},
	})
	ingressListener.waitForContract(t, ingressContractId)
	egressListener.waitForContract(t, egressContractId)

	ingressRow := testingContractDetailsRow(deviceRemote.GetProviderIngressContractDetails(), ingressContractId)
	if ingressRow == nil {
		t.Fatalf("the browser-state remote read no ingress row, read %v", deviceRemote.GetProviderIngressContractDetails())
	}
	egressRow := testingContractDetailsRow(deviceRemote.GetProviderEgressContractDetails(), egressContractId)
	if egressRow == nil {
		t.Fatalf("the browser-state remote read no egress row, read %v", deviceRemote.GetProviderEgressContractDetails())
	}
	connect.AssertEqual(t, ingressRow, testingContractDetailsRow(deviceLocal.GetProviderIngressContractDetails(), ingressContractId))
	connect.AssertEqual(t, egressRow, testingContractDetailsRow(deviceLocal.GetProviderEgressContractDetails(), egressContractId))
	// the path that names the client, and the stream the contract rides
	if path := ingressRow.ContractTransferPath; path == nil || path.SourceId.Cmp(newId(client)) != 0 || path.StreamId.Cmp(newId(stream)) != 0 {
		t.Fatalf("the ingress row lost its path: %+v", path)
	}
	connect.AssertEqual(t, deviceRemote.GetProviderIngressContractStats(), deviceLocal.GetProviderIngressContractStats())
	connect.AssertEqual(t, deviceRemote.GetProviderEgressContractStats(), deviceLocal.GetProviderEgressContractStats())

	// the controller's rows follow; the client is one row with one contract in
	// each direction
	timeout := time.After(testingScaled(60 * time.Second))
	for {
		row := testing_rowForClient(vc.GetContractRows(), client.String())
		if row != nil && row.ReceiveContracts.Len() == 1 && row.SendContracts.Len() == 1 {
			break
		}
		select {
		case <-rowsChanged:
		case <-timeout:
			t.Fatalf("the provider contract details controller never showed the client, rows %d", vc.GetContractRows().Len())
		}
	}
}
