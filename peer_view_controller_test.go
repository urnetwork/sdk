//go:build !ios_extension

package sdk

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

type testPeersListener struct {
	peers chan *NetworkPeerList
}

func (self *testPeersListener) PeersChanged(peers *NetworkPeerList) {
	select {
	case self.peers <- peers:
	default:
	}
}

// TestPeerViewControllerFilter asserts the peer view controller surfaces only
// the connected peers with provide enabled, keeps the filtered set current as
// peers start providing and disconnect, and fans changes out to its listeners.
func TestPeerViewControllerFilter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.Verbose = false
	settings.NetworkPeersEpoch = 100 * time.Millisecond

	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "device", device)

	vc := device.OpenPeerViewController()
	defer device.CloseViewController(vc)

	listener := &testPeersListener{peers: make(chan *NetworkPeerList, 16)}
	sub := vc.AddPeersListener(listener)
	defer sub.Close()
	vc.Start()

	providerClient := device.providerClientSnapshot()
	connect.AssertNotEqual(t, providerClient, nil)

	// waits until the filtered set satisfies the condition, waking on the
	// listener fan-out
	waitForFilteredPeers := func(cond func(peers *NetworkPeerList) bool) {
		endTime := time.Now().Add(5 * time.Second)
		for {
			if cond(vc.GetPeers()) {
				return
			}
			if endTime.Before(time.Now()) {
				t.Fatalf("timeout waiting for filtered peers, have %d", vc.GetPeerCount())
			}
			select {
			case <-listener.peers:
			case <-time.After(100 * time.Millisecond):
			}
		}
	}

	// a providing peer and a connected-but-not-providing peer
	providePeerClientId := connect.NewId()
	idlePeerClientId := connect.NewId()
	testing_injectNetworkPeersUpdate(providerClient, []*protocol.NetworkPeer{
		{
			ClientId:     providePeerClientId.Bytes(),
			ProvideModes: []protocol.ProvideMode{protocol.ProvideMode_Network},
			DeviceName:   "provider peer",
		},
		{
			ClientId:     idlePeerClientId.Bytes(),
			ProvideModes: []protocol.ProvideMode{protocol.ProvideMode_Stream},
		},
	})

	// only the provide-enabled peer is surfaced in the connectable list, but
	// the connected count includes BOTH online peers
	waitForFilteredPeers(func(peers *NetworkPeerList) bool { return peers.Len() == 1 })
	peers := vc.GetPeers()
	connect.AssertEqual(t, peers.Len(), 1)
	connect.AssertEqual(t, vc.GetPeerCount(), 1)
	connect.AssertEqual(t, vc.GetConnectedCount(), 2)
	peer := peers.Get(0)
	connect.AssertEqual(t, peer.ClientId.Cmp(newId(providePeerClientId)), 0)
	connect.AssertEqual(t, peer.DeviceName, "provider peer")
	connect.AssertEqual(t, peer.ProvideEnabled, true)

	// the idle peer starting to provide joins the filtered set
	testing_injectNetworkPeersUpdate(providerClient, []*protocol.NetworkPeer{
		{
			ClientId:     idlePeerClientId.Bytes(),
			ProvideModes: []protocol.ProvideMode{protocol.ProvideMode_Network, protocol.ProvideMode_Stream},
		},
	})
	waitForFilteredPeers(func(peers *NetworkPeerList) bool { return peers.Len() == 2 })
	connect.AssertEqual(t, vc.GetPeerCount(), 2)
	connect.AssertEqual(t, vc.GetConnectedCount(), 2)

	// a disconnect drops the peer from the filtered set
	disconnectTime := uint64(time.Now().UnixMilli())
	testing_injectNetworkPeersUpdate(providerClient, []*protocol.NetworkPeer{
		{
			ClientId:       providePeerClientId.Bytes(),
			DisconnectTime: &disconnectTime,
		},
	})
	waitForFilteredPeers(func(peers *NetworkPeerList) bool { return peers.Len() == 1 })
	connect.AssertEqual(t, vc.GetPeers().Get(0).ClientId.Cmp(newId(idlePeerClientId)), 0)
	// the disconnected peer leaves the connected count too
	connect.AssertEqual(t, vc.GetConnectedCount(), 1)
}

// A device whose network peers a test hands over, counting its reads.
type testingPeersDevice struct {
	Device
	api          *Api
	networkPeers *NetworkPeers
	readCount    int
	// runs inside each read, before it answers the peers as they were
	duringRead func()
	listeners  *connect.CallbackList[NetworkPeersChangeListener]
}

func newTestingPeersDevice(networkPeers *NetworkPeers) *testingPeersDevice {
	return &testingPeersDevice{
		networkPeers: networkPeers,
		listeners:    connect.NewCallbackList[NetworkPeersChangeListener](),
	}
}

func (self *testingPeersDevice) GetApi() *Api { return self.api }

func (self *testingPeersDevice) GetNetworkPeers() *NetworkPeers {
	self.readCount += 1
	networkPeers := self.networkPeers
	if self.duringRead != nil {
		self.duringRead()
	}
	return networkPeers
}

func (self *testingPeersDevice) AddNetworkPeersChangeListener(listener NetworkPeersChangeListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Hands the peers over as a change of the device.
func (self *testingPeersDevice) change(networkPeers *NetworkPeers) {
	self.networkPeers = networkPeers
	for _, listener := range self.listeners.Get() {
		listener.NetworkPeersChanged(networkPeers)
	}
}

// The client ids each change told the listener, in order.
type testingPeersChangedListener struct {
	told [][]string
}

func (self *testingPeersChangedListener) PeersChanged(peers *NetworkPeerList) {
	self.told = append(self.told, testingPeerClientIds(peers))
}

func testingPeerClientIds(peers *NetworkPeerList) []string {
	clientIds := []string{}
	for _, peer := range peers.getAll() {
		clientIds = append(clientIds, peer.ClientId.String())
	}
	return clientIds
}

// Connected peers with their own copies, as each reading of a device makes
// them, in the order given.
func testingNetworkPeers(disconnectedCount int, peers ...*NetworkPeer) *NetworkPeers {
	networkPeers := &NetworkPeers{
		Connected:         NewNetworkPeerList(),
		DisconnectedCount: disconnectedCount,
	}
	for _, peer := range peers {
		peerCopy := *peer
		peerCopy.ClientId = newId(peer.ClientId.toConnectId())
		peerCopy.Roles = NewStringList()
		peerCopy.Roles.Add("role1")
		networkPeers.Connected.Add(&peerCopy)
	}
	return networkPeers
}

// Each change the device reports costs no read of the device, and a report of
// the same peers, in whatever order, tells the listeners nothing. On a remote
// device a read can tell the change again, so a controller that reads on each
// change, and tells each one, keeps that circle going.
func TestPeerViewControllerTellsOnlyAChangeAndReadsOnce(t *testing.T) {
	provider1 := &NetworkPeer{ClientId: NewId(), ProvideEnabled: true, DeviceName: "provider 1"}
	provider2 := &NetworkPeer{ClientId: NewId(), ProvideEnabled: true, DeviceName: "provider 2"}
	provider3 := &NetworkPeer{ClientId: NewId(), ProvideEnabled: true, DeviceName: "provider 3"}
	idle := &NetworkPeer{ClientId: NewId(), DeviceName: "idle"}

	device := newTestingPeersDevice(testingNetworkPeers(0, provider1, idle, provider2, provider3))
	vc := newPeerViewController(context.Background(), device)
	listener := &testingPeersChangedListener{}
	vc.AddPeersListener(listener)
	vc.Start()
	connect.AssertEqual(t, len(listener.told), 1)
	connect.AssertEqual(t, device.readCount, 1)

	for range 10 {
		device.change(testingNetworkPeers(0, provider3, provider2, idle, provider1))
		device.change(testingNetworkPeers(0, provider2, provider1, provider3, idle))
		// the disconnected peers are no part of what the controller answers
		device.change(testingNetworkPeers(1, idle, provider1, provider2, provider3))
	}
	connect.AssertEqual(t, device.readCount, 1)
	connect.AssertEqual(t, len(listener.told), 1)
	sortedClientIds := slices.Sorted(slices.Values([]string{
		provider1.ClientId.String(), provider2.ClientId.String(), provider3.ClientId.String(),
	}))
	connect.AssertEqual(t, testingPeerClientIds(vc.GetPeers()), sortedClientIds)

	// every change of what the getters answer is told: a name, a peer that
	// stops providing, one that does not provide coming online, and a device
	// without a provider
	renamed1 := *provider1
	renamed1.DeviceName = "renamed"
	device.change(testingNetworkPeers(0, provider2, &renamed1, provider3, idle))
	connect.AssertEqual(t, len(listener.told), 2)
	stopped2 := *provider2
	stopped2.ProvideEnabled = false
	device.change(testingNetworkPeers(0, &stopped2, &renamed1, provider3, idle))
	connect.AssertEqual(t, len(listener.told), 3)
	connect.AssertEqual(t, vc.GetPeerCount(), 2)
	connect.AssertEqual(t, vc.GetConnectedCount(), 4)
	idle2 := &NetworkPeer{ClientId: NewId(), DeviceName: "idle 2"}
	device.change(testingNetworkPeers(0, &stopped2, &renamed1, provider3, idle, idle2))
	connect.AssertEqual(t, len(listener.told), 4)
	connect.AssertEqual(t, vc.GetConnectedCount(), 5)
	device.change(nil)
	device.change(nil)
	connect.AssertEqual(t, len(listener.told), 5)
	connect.AssertEqual(t, vc.GetPeerCount(), 0)
	connect.AssertEqual(t, vc.GetConnectedCount(), 0)
	connect.AssertEqual(t, device.readCount, 1)
}

// A change that lands during the opening read outranks it: the peers the
// device handed over stay, not the older ones the read answered.
func TestPeerViewControllerKeepsAChangeDuringTheOpeningRead(t *testing.T) {
	provider1 := &NetworkPeer{ClientId: NewId(), ProvideEnabled: true, DeviceName: "provider 1"}
	provider2 := &NetworkPeer{ClientId: NewId(), ProvideEnabled: true, DeviceName: "provider 2"}

	device := newTestingPeersDevice(testingNetworkPeers(0, provider1))
	device.duringRead = func() {
		device.duringRead = nil
		device.change(testingNetworkPeers(0, provider1, provider2))
	}
	vc := newPeerViewController(context.Background(), device)
	listener := &testingPeersChangedListener{}
	vc.AddPeersListener(listener)
	vc.Start()
	connect.AssertEqual(t, vc.GetPeerCount(), 2)
	connect.AssertEqual(t, vc.GetConnectedCount(), 2)
	connect.AssertEqual(t, len(listener.told), 1)
}
