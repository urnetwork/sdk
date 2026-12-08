package sdk

// device_local_removed_providers.go -- a provider the user removed
// (RemoveConnectedProvider, the provider list's remove and the speed check's)
// stays out of selection for the rest of the connection.
//
// Within one connection the multi client excludes it: RemoveProvider puts it
// in the generator's runtime exclusions, which every discovery request names,
// which filter every answer, restored identity and named redial, and which
// last the generator's lifetime (connect ApiMultiClientGenerator.ExcludeClientId).
// The automatic network retry rebuilds the connection with a new generator,
// which knew none of them, so the device keeps the removed providers of its
// destination and puts them in a rebuilt connection's generator. The
// destination is the user's own (its specs' fingerprint, whatever Unique IP
// pins), so Unique IP turned on and off again, which rebuilds the connection
// each time, keeps them too. A new connection forgets them: another
// destination, a disconnect, or the user's own reconnect. A fixed destination
// (a chosen peer, Unique IP's exit) is never excluded: there is nothing to
// replace it with.

import (
	"github.com/urnetwork/connect"
)

// Keeps a removed provider for the current destination.
func (self *DeviceLocal) rememberRemovedProvider(providerClientId connect.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.destinationInitialized {
		return
	}
	if self.connectionRemovedFingerprint != self.destinationUserFingerprint {
		self.connectionRemovedProviders = map[connect.Id]bool{}
		self.connectionRemovedFingerprint = self.destinationUserFingerprint
	}
	if self.connectionRemovedProviders == nil {
		self.connectionRemovedProviders = map[connect.Id]bool{}
	}
	self.connectionRemovedProviders[providerClientId] = true
}

// Puts the removed providers of the destination in a new connection's
// generator when it is the same connection rebuilt: the same destination of
// the user's (userSpecsFingerprint), and not the user's own reconnect.
// Otherwise forgets them. Must be called with stateLock and
// preferenceMutationLock, as the connection is built.
func (self *DeviceLocal) excludeRemovedProvidersWithLock(
	apiGenerator *connect.ApiMultiClientGenerator,
	userSpecsFingerprint string,
	rebuild bool,
) {
	sameConnection := self.connectionRemovedFingerprint == userSpecsFingerprint &&
		(!rebuild || self.networkRetryRebuilding)
	if !sameConnection {
		self.connectionRemovedProviders = nil
		self.connectionRemovedFingerprint = ""
		return
	}
	if _, fixed := apiGenerator.FixedDestinationSize(); fixed {
		return
	}
	for providerClientId := range self.connectionRemovedProviders {
		apiGenerator.ExcludeClientId(providerClientId)
	}
}
