//go:build !sidecar_page

package sdk

import (
	"reflect"

	"github.com/urnetwork/connect"
)

// Whether a value the device answered differs from the one a DeviceRemote
// last knew, for the values whose contents alone do not say it. The remote
// tells a value's listeners when it changed, and listeners read the value
// again as they are told (device_remote_getter_read.go), so a difference that
// is not a change makes them read again and again.
//
//   - A set has no order: the provider identities, the network peers, the
//     contracts. The device keeps them in maps, and one that lists them as the
//     map does lists them in another order at every read. They are compared by
//     the id each element has, and the remote keeps the list it had when only
//     the order differs, so the rows an app draws from it do not move.
//   - A list whose order means something is compared in order, as every other
//     value is: the connected providers oldest first, the split rules, the dns
//     servers, the recent lookups and blocked traffic. The device builds each
//     of them in one order.
//   - A measurement beside a state (the rates of the transport delay, the
//     blocked count of the dns resolver) moves without the state changing. The
//     device does not report it, so a read that finds only it changed tells
//     nobody, and the getter answers it.
//   - A measurement the device does report (the data shared, a hotspot
//     device's usage, an extender's counts) is a change each time: the reads'
//     pace bounds it (GetterReadChangedInterval).

// Whether a and b hold equal elements, in any order. `id` names an element,
// or returns false for one without an id, which equals none.
func equalAsSets[V any](a []V, b []V, id func(element V) (connect.Id, bool)) bool {
	if len(a) != len(b) {
		return false
	}
	idElements := make(map[connect.Id]V, len(a))
	for _, element := range a {
		elementId, ok := id(element)
		if !ok {
			return false
		}
		idElements[elementId] = element
	}
	for _, element := range b {
		elementId, ok := id(element)
		if !ok {
			return false
		}
		previous, ok := idElements[elementId]
		if !ok || !reflect.DeepEqual(previous, element) {
			return false
		}
		// each element of a equals one of b
		delete(idElements, elementId)
	}
	return true
}

func providerIdentityId(providerIdentity *ProviderIdentity) (connect.Id, bool) {
	if providerIdentity == nil || providerIdentity.ClientId == nil {
		return connect.Id{}, false
	}
	return providerIdentity.ClientId.toConnectId(), true
}

func networkPeerId(networkPeer *NetworkPeer) (connect.Id, bool) {
	if networkPeer == nil || networkPeer.ClientId == nil {
		return connect.Id{}, false
	}
	return networkPeer.ClientId.toConnectId(), true
}

// The connected peers of a readout, none for nil.
func connectedNetworkPeers(networkPeers *NetworkPeers) []*NetworkPeer {
	if networkPeers == nil || networkPeers.Connected == nil {
		return nil
	}
	return networkPeers.Connected.getAll()
}

// Whether two lists of provider identities hold the same providers, each with
// the same key and post-quantum verification, in any order.
func providerIdentitiesEqual(a []*ProviderIdentity, b []*ProviderIdentity) bool {
	return equalAsSets(a, b, providerIdentityId)
}

// Whether two readouts of the network's peers hold the same connected peers,
// in any order, and count as many disconnected ones. nil, a device without a
// provider, equals only nil.
func networkPeersEqual(a *NetworkPeers, b *NetworkPeers) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.DisconnectedCount == b.DisconnectedCount &&
		equalAsSets(connectedNetworkPeers(a), connectedNetworkPeers(b), networkPeerId)
}

// Whether two lists hold the same contracts, in any order. nil, a device
// without the list, equals only nil.
func contractDetailsListsEqual(a *ContractDetailsList, b *ContractDetailsList) bool {
	if a == nil || b == nil {
		return a == b
	}
	return equalAsSets(a.getAll(), b.getAll(), func(contractDetails *ContractDetails) (connect.Id, bool) {
		if contractDetails == nil || contractDetails.ContractId == nil {
			return connect.Id{}, false
		}
		return contractDetails.ContractId.toConnectId(), true
	})
}

// Whether two statuses of the dns resolver say the same to a listener, which
// hears the state, the verification and the selection, not the blocked count
// (Device.AddDnsResolverStatusChangeListener).
func dnsResolverStatusesToldEqual(a *DnsResolverStatus, b *DnsResolverStatus) bool {
	aTold, bTold := *a, *b
	aTold.BlockedCount = 0
	bTold.BlockedCount = 0
	return aTold == bTold
}

// Whether two answers of a getter (deviceRemoteGetterAnswerWithLock) are the
// same value.
func deviceRemoteAnswersEqual(a any, b any) bool {
	if aList, ok := a.(*ContractDetailsList); ok {
		if bList, ok := b.(*ContractDetailsList); ok {
			return contractDetailsListsEqual(aList, bList)
		}
	}
	return reflect.DeepEqual(a, b)
}

// Keeps the provider identities the device answered or reported, unless they
// are the ones the remote has, and returns whether its listeners are to be
// told. They are told a change until a tell reached them: one that ended with
// its connection is made up for by the next answer or report, though that
// changes nothing. Must be called with stateLock.
func (self *DeviceRemote) learnProviderIdentitiesWithLock(providerIdentities []*ProviderIdentity) bool {
	if !providerIdentitiesEqual(self.lastProviderIdentities, providerIdentities) {
		self.lastProviderIdentities = providerIdentities
		// a listener that registers later reads them as it does
		self.providerIdentitiesUntold = 0 < len(self.providerIdentityChangeListeners)
	}
	return self.providerIdentitiesUntold
}

// learnProviderIdentitiesWithLock for the network peers, which become the
// remote's own. Must be called with stateLock.
func (self *DeviceRemote) learnNetworkPeersWithLock(networkPeers *NetworkPeers) bool {
	if !networkPeersEqual(self.lastNetworkPeers, networkPeers) {
		self.lastNetworkPeers = networkPeers
		self.networkPeersUntold = 0 < len(self.networkPeersChangeListeners)
	}
	return self.networkPeersUntold
}
