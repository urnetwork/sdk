//go:build !sidecar_page

package sdk

// device_local_removed_providers.go -- a provider the user removed
// (RemoveConnectedProvider, the provider list's remove and the speed check's)
// stays out of selection for the rest of the connection, and for the day.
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
// each time, keeps them too.
//
// The device also keeps them with its window identities, the same storage
// owner (localStateWindowIdentityStore), for removedProvidersSettings.MaxAge
// (owner, 2026-12-08: "Remember for the day"): a restart of the host process,
// the iOS network extension or the Android VPN service, or a reboot, that
// connects again to the same destination keeps them out. A new connection
// forgets them, kept or not: another destination, a disconnect, or the user's
// own reconnect. So does a day. A fixed destination (a chosen peer, Unique
// IP's exit) is never excluded: there is nothing to replace it with. A hosted
// device has no local state, and keeps them for its connection only.

import (
	"maps"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

type removedProvidersSettings struct {
	// How long a removal holds: the day the owner chose.
	MaxAge time.Duration
	// The most removals kept, the newest; a removal past it no longer holds.
	MaxCount int
}

func defaultRemovedProvidersSettings() *removedProvidersSettings {
	return &removedProvidersSettings{
		MaxAge:   24 * time.Hour,
		MaxCount: 256,
	}
}

// The removed providers of a destination, as kept: each with the time it was
// removed.
type removedProvidersSnapshot struct {
	// orders the writes: a later snapshot is never overwritten by an earlier one
	generation  uint64
	fingerprint string
	providers   map[connect.Id]time.Time
}

// Takes the kept removals into the device, once, before it first uses them.
// Must be called with stateLock.
func (self *DeviceLocal) loadRemovedProvidersWithLock() {
	if self.removedProvidersLoaded {
		return
	}
	self.removedProvidersLoaded = true
	if self.windowIdentityStore == nil || 0 < len(self.connectionRemovedProviders) {
		return
	}
	fingerprint, providers := self.windowIdentityStore.LoadRemovedProviders(
		self.removedProvidersNow(),
		self.removedProvidersSettings.MaxAge,
	)
	if 0 < len(providers) {
		self.connectionRemovedProviders = providers
		self.connectionRemovedFingerprint = fingerprint
	}
}

// The removals as they stand, for the store. Must be called with stateLock.
func (self *DeviceLocal) removedProvidersSnapshotWithLock() *removedProvidersSnapshot {
	self.connectionRemovedGeneration += 1
	return &removedProvidersSnapshot{
		generation:  self.connectionRemovedGeneration,
		fingerprint: self.connectionRemovedFingerprint,
		providers:   maps.Clone(self.connectionRemovedProviders),
	}
}

// Keeps the snapshot with the window identities. Called with no lock held, or
// with stateLock where a connection is built.
func (self *DeviceLocal) storeRemovedProviders(snapshot *removedProvidersSnapshot) {
	if self.windowIdentityStore == nil || snapshot == nil {
		return
	}
	self.windowIdentityStore.StoreRemovedProviders(snapshot)
}

// Forgets the removals, kept ones too. Returns the snapshot to store, nil when
// there was nothing to forget. Must be called with stateLock.
func (self *DeviceLocal) forgetRemovedProvidersWithLock() *removedProvidersSnapshot {
	self.loadRemovedProvidersWithLock()
	if len(self.connectionRemovedProviders) == 0 && self.connectionRemovedFingerprint == "" {
		return nil
	}
	self.connectionRemovedProviders = nil
	self.connectionRemovedFingerprint = ""
	return self.removedProvidersSnapshotWithLock()
}

// Keeps a removed provider for the current destination.
func (self *DeviceLocal) rememberRemovedProvider(providerClientId connect.Id) {
	snapshot := func() *removedProvidersSnapshot {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.destinationInitialized {
			return nil
		}
		self.loadRemovedProvidersWithLock()
		if self.connectionRemovedFingerprint != self.destinationUserFingerprint {
			self.connectionRemovedProviders = map[connect.Id]time.Time{}
			self.connectionRemovedFingerprint = self.destinationUserFingerprint
		}
		if self.connectionRemovedProviders == nil {
			self.connectionRemovedProviders = map[connect.Id]time.Time{}
		}
		self.connectionRemovedProviders[providerClientId] = self.removedProvidersNow()
		self.trimRemovedProvidersWithLock()
		return self.removedProvidersSnapshotWithLock()
	}()
	self.storeRemovedProviders(snapshot)
}

// Drops the removals past their age, and the oldest past the most kept. Must
// be called with stateLock.
func (self *DeviceLocal) trimRemovedProvidersWithLock() {
	now := self.removedProvidersNow()
	for providerClientId, removedTime := range self.connectionRemovedProviders {
		if !removedProviderHolds(removedTime, now, self.removedProvidersSettings.MaxAge) {
			delete(self.connectionRemovedProviders, providerClientId)
		}
	}
	maxCount := self.removedProvidersSettings.MaxCount
	if maxCount <= 0 || len(self.connectionRemovedProviders) <= maxCount {
		return
	}
	providerClientIds := slices.Collect(maps.Keys(self.connectionRemovedProviders))
	slices.SortFunc(providerClientIds, func(a connect.Id, b connect.Id) int {
		// the newest first
		return self.connectionRemovedProviders[b].Compare(self.connectionRemovedProviders[a])
	})
	for _, providerClientId := range providerClientIds[maxCount:] {
		delete(self.connectionRemovedProviders, providerClientId)
	}
}

// Whether a removal made at removedTime still holds at now.
func removedProviderHolds(removedTime time.Time, now time.Time, maxAge time.Duration) bool {
	return 0 < maxAge && now.Sub(removedTime) < maxAge
}

// Puts the removed providers of the destination in a new connection's
// generator when it is the same connection rebuilt, or connected again after
// a restart: the same destination of the user's (userSpecsFingerprint), and
// not the user's own reconnect. Otherwise forgets them, kept ones too. Must be
// called with stateLock and preferenceMutationLock, as the connection is
// built.
func (self *DeviceLocal) excludeRemovedProvidersWithLock(
	apiGenerator *connect.ApiMultiClientGenerator,
	userSpecsFingerprint string,
	rebuild bool,
) {
	self.loadRemovedProvidersWithLock()
	sameConnection := self.connectionRemovedFingerprint == userSpecsFingerprint &&
		(!rebuild || self.networkRetryRebuilding)
	if !sameConnection {
		self.storeRemovedProviders(self.forgetRemovedProvidersWithLock())
		return
	}
	if _, fixed := apiGenerator.FixedDestinationSize(); fixed {
		return
	}
	now := self.removedProvidersNow()
	for providerClientId, removedTime := range self.connectionRemovedProviders {
		if removedProviderHolds(removedTime, now, self.removedProvidersSettings.MaxAge) {
			apiGenerator.ExcludeClientId(providerClientId)
		}
	}
}
