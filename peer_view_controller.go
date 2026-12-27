//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

// PeersListener receives the current set of connected network peers that have provide
// enabled, whenever it changes.
type PeersListener interface {
	PeersChanged(peers *NetworkPeerList)
}

// PeerViewController surfaces ONLY the connected network peers that have provide enabled --
// i.e. peers worth connecting to. It exists so every platform shares one definition of that
// filter instead of each app re-filtering device.GetNetworkPeers() itself. It is backed by
// the device's network-peers change stream plus one initial snapshot (no polling); a device
// without a provider has no network peers and the list stays empty.
//
// A change is the list the device hands over, never another read of the device: on a remote
// device a read is an rpc whose answer can tell the listeners again, so a read for each
// change can run in a circle. The peers are a set, kept in client id order, and the
// listeners hear only of a change of what the getters answer.
type PeerViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	device Device

	stateLock sync.Mutex
	peers     *NetworkPeerList
	// count of ALL connected peers, before the provide filter
	connectedCount int
	// the platform lists no peers of a network of this size (peer_list_off.go)
	listOff         bool
	listOffSettings *peerListOffSettings
	// connectedCount changed
	connectedMonitor *connect.Monitor
	// the device handed over its peers, so the opening read is no longer current
	networkPeersHeard bool
	// the listeners heard of the peers at least once
	peersTold bool

	peersListeners  *connect.CallbackList[PeersListener]
	networkPeersSub Sub
}

func newPeerViewController(ctx context.Context, device Device) *PeerViewController {
	return newPeerViewControllerWithSettings(ctx, device, defaultPeerListOffSettings())
}

func newPeerViewControllerWithSettings(ctx context.Context, device Device, listOffSettings *peerListOffSettings) *PeerViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &PeerViewController{
		ctx:              cancelCtx,
		cancel:           cancel,
		device:           device,
		peers:            NewNetworkPeerList(),
		listOffSettings:  listOffSettings,
		connectedMonitor: connect.NewMonitor(),
		peersListeners:   connect.NewCallbackList[PeersListener](),
	}
	return vc
}

func (self *PeerViewController) Start() {
	// subscribed, then read: a change in between reaches the listener, which
	// then outranks the read
	self.networkPeersSub = self.device.AddNetworkPeersChangeListener(&peerViewControllerNetworkPeersListener{self})
	self.update(self.device.GetNetworkPeers(), false)
	self.startListOff()
}

func (self *PeerViewController) Stop() {}

func (self *PeerViewController) Close() {
	deviceLog(self.device).Info("[pvc]close")

	self.cancel()
	if self.networkPeersSub != nil {
		self.networkPeersSub.Close()
	}
}

// Takes the device's network peers, nil for a device without a provider:
// recomputes the connected count and the filtered peer set (connected AND
// provide enabled), and tells the listeners when either changed, and once for
// the first. The opening read (not heard) never replaces what the device
// handed over.
func (self *PeerViewController) update(networkPeers *NetworkPeers, heard bool) {
	connectablePeers := []*NetworkPeer{}
	connectedCount := 0
	if networkPeers != nil && networkPeers.Connected != nil {
		connectedCount = networkPeers.Connected.Len()
		for _, peer := range networkPeers.Connected.getAll() {
			// the connectable list surfaces only peers that are connected AND
			// providing to the network
			if peer != nil && peer.ProvideEnabled {
				connectablePeers = append(connectablePeers, peer)
			}
		}
	}
	slices.SortStableFunc(connectablePeers, func(a *NetworkPeer, b *NetworkPeer) int {
		return strings.Compare(transferIdStr(a.ClientId), transferIdStr(b.ClientId))
	})

	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if heard {
			self.networkPeersHeard = true
		} else if self.networkPeersHeard {
			return
		}
		if self.peersTold && self.connectedCount == connectedCount &&
			slices.EqualFunc(self.peers.getAll(), connectablePeers, func(a *NetworkPeer, b *NetworkPeer) bool {
				return reflect.DeepEqual(a, b)
			}) {
			return
		}
		self.peers = NewNetworkPeerList()
		self.peers.addAll(connectablePeers...)
		if self.connectedCount != connectedCount {
			self.connectedCount = connectedCount
			self.connectedMonitor.NotifyAll()
		}
		if 0 < connectedCount {
			self.listOff = false
		}
		self.peersTold = true
		changed = true
	}()

	if changed {
		self.peersChanged()
	}
}

// GetPeers returns the current connected, provide-enabled peers.
func (self *PeerViewController) GetPeers() *NetworkPeerList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.peers
}

// GetPeerCount is the number of connected, provide-enabled (connectable) peers.
func (self *PeerViewController) GetPeerCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.peers.Len()
}

// GetConnectedCount is the number of ALL connected peers, whether or not they
// provide — the "You have {n} other devices online" count. A device is online
// regardless of its provide mode; only CONNECTING to it requires provide.
func (self *PeerViewController) GetConnectedCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connectedCount
}

// GetListOff is whether the network has too many devices for the platform to
// list its peers live. GetPeers and the counts are empty then, and say nothing
// of who is online: the app shows a row that opens the devices page in the
// list's place (ManageDevicesViewController). The peers' listeners hear of a
// change of this too.
func (self *PeerViewController) GetListOff() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.listOff
}

func (self *PeerViewController) AddPeersListener(listener PeersListener) Sub {
	callbackId := self.peersListeners.Add(listener)
	return newSub(func() {
		self.peersListeners.Remove(callbackId)
	})
}

// Hands each listener the peers as they are when it is called, so a change
// that lands during an earlier one's fan out is never followed by the earlier
// peers.
func (self *PeerViewController) peersChanged() {
	for _, listener := range self.peersListeners.Get() {
		connect.HandleError(func() {
			listener.PeersChanged(self.GetPeers())
		})
	}
}

// peerViewControllerNetworkPeersListener adapts the device's network-peers change stream.
type peerViewControllerNetworkPeersListener struct {
	vc *PeerViewController
}

func (self *peerViewControllerNetworkPeersListener) NetworkPeersChanged(networkPeers *NetworkPeers) {
	self.vc.update(networkPeers, true)
}
