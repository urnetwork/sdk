//go:build !sidecar_page

package sdk

// Window identity persistence for the apps (PACKETRESEARCH1 §12).
//
// PROXYDRAIN1.md §3.5 introduced `connect.MultiClientIdentityStore` so a
// restarted cloud-proxy container reuses its window client identities and the
// egress providers' NAT flows resume. This file brings the same mechanism to
// the locally-owned devices: the identities are persisted in the device's
// local storage, and an app relaunch that reconnects to the SAME destination
// specs has the exits it had among those its window can dial, each with a new
// client. The file leaves out the clients' provide secret keys, and connect
// makes a new client for an identity without them, so pages load right away
// through a chosen exit too.
//
// Scoping guards (all enforced on load):
// - owner: identities belong to one device client id; a different login
//   discards them.
// - destination specs: the window expansion offers restored identities among
//   the others, so identities recorded while connected to location A must
//   never steer a connect to location B. The store snapshot is stamped with a
//   fingerprint of the connect specs, and a mismatch discards it.
// - ttl: a stale snapshot's providers have likely churned; discard rather
//   than spend window dials on them.
//
// With a store configured, the generator deliberately skips the shutdown
// remove-client calls (see ApiMultiClientGenerator.RemoveClientArgs) so the
// identities remain reusable; identities that are never reused are cleaned up
// by the server's idle client reap.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// windowIdentitiesStaleAfter discards a persisted window identity snapshot older than this.
// Within it, a relaunch can go back to the exits it had; beyond it the last session's providers
// have likely churned.
const windowIdentitiesStaleAfter = 4 * time.Hour

// persistedWindowIdentity is the on-disk form of one connect.WindowClientIdentity.
type persistedWindowIdentity struct {
	ClientId   string `json:"client_id"`
	ByJwt      string `json:"by_jwt"`
	InstanceId string `json:"instance_id"`
	// Destination is the multi-hop id as an ordered id string list.
	Destination []string `json:"destination"`
	// Location is the destination provider's location as discovery answered
	// it, so the provider resumed after a restart shows where it is (connect
	// WindowClientIdentity.Location). Absent from a snapshot saved before
	// locations were kept, which loads with none.
	Location *connect.ProviderLocation `json:"location,omitempty"`
	// LocationMatch is the level discovery found the provider at, so one
	// outside the chosen location is not resumed once the user turned nearby
	// locations off (connect WindowClientIdentity.LocationMatch). Absent for a
	// provider in the chosen location, and from a snapshot saved before levels
	// were kept.
	LocationMatch connect.LocationMatch `json:"location_match,omitempty"`
}

// persistedWindowIdentities is the on-disk snapshot: the owning device client id and the
// connect-spec fingerprint scope the identities; SavedAt ages them out.
type persistedWindowIdentities struct {
	OwnerClientId    string                     `json:"owner_client_id"`
	SpecsFingerprint string                     `json:"specs_fingerprint"`
	SavedAt          time.Time                  `json:"saved_at"`
	Identities       []*persistedWindowIdentity `json:"identities"`
}

// providerSpecsFingerprint canonically fingerprints a connect destination (the provider
// specs): each spec json-serialized, sorted, joined. Stable across reorderings of the same
// specs; different for any changed spec.
func providerSpecsFingerprint(specs []*connect.ProviderSpec) string {
	parts := make([]string, 0, len(specs))
	for _, spec := range specs {
		if spec == nil {
			continue
		}
		if specBytes, err := json.Marshal(spec); err == nil {
			parts = append(parts, string(specBytes))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, "|")
}

// localStateWindowIdentityStore owns one device's on-disk snapshot. A scoped
// view captures the destination fingerprint for ONE generator generation;
// the parent deliberately has no mutable "current fingerprint". Destination
// retirement is asynchronous, so a late old-generation Store must never be
// relabelled with the replacement destination's fingerprint.
type localStateWindowIdentityStore struct {
	localState    *LocalState
	ownerClientId connect.Id

	mutex sync.Mutex
	// the generation of the removed providers last stored
	// (StoreRemovedProviders)
	removedProvidersGeneration uint64
}

type scopedLocalStateWindowIdentityStore struct {
	store            *localStateWindowIdentityStore
	specsFingerprint string
}

func newLocalStateWindowIdentityStore(localState *LocalState, ownerClientId connect.Id) *localStateWindowIdentityStore {
	return &localStateWindowIdentityStore{
		localState:    localState,
		ownerClientId: ownerClientId,
	}
}

// ForSpecsFingerprint returns an immutable store view for one destination
// generation. Old and new views may overlap safely during make-before-break
// replacement because every operation carries its own scope.
func (self *localStateWindowIdentityStore) ForSpecsFingerprint(specsFingerprint string) connect.MultiClientIdentityStore {
	return &scopedLocalStateWindowIdentityStore{
		store:            self,
		specsFingerprint: specsFingerprint,
	}
}

func (self *localStateWindowIdentityStore) path() string {
	return filepath.Join(self.localState.localStorageDir, ".window_identities")
}

// StoreWindowClientIdentities implements connect.MultiClientIdentityStore on
// the immutable scoped view.
func (self *scopedLocalStateWindowIdentityStore) StoreWindowClientIdentities(identities []*connect.WindowClientIdentity) {
	self.store.mutex.Lock()
	defer self.store.mutex.Unlock()

	persisted := &persistedWindowIdentities{
		OwnerClientId:    self.store.ownerClientId.String(),
		SpecsFingerprint: self.specsFingerprint,
		SavedAt:          time.Now(),
	}
	for _, identity := range identities {
		if identity == nil {
			continue
		}
		destination := []string{}
		for _, id := range identity.Destination.Ids() {
			destination = append(destination, id.String())
		}
		persisted.Identities = append(persisted.Identities, &persistedWindowIdentity{
			ClientId:      identity.ClientId.String(),
			ByJwt:         identity.ByJwt,
			InstanceId:    identity.InstanceId.String(),
			Destination:   destination,
			Location:      identity.Location,
			LocationMatch: identity.LocationMatch,
		})
	}

	if identitiesBytes, err := json.Marshal(persisted); err == nil {
		os.WriteFile(self.store.path(), identitiesBytes, LocalStorageFilePermissions)
	}
}

// LoadWindowClientIdentities implements connect.MultiClientIdentityStore on
// the immutable scoped view: the persisted identities, or nil when the
// snapshot is missing, unreadable, stale, or belongs to another scope.
func (self *scopedLocalStateWindowIdentityStore) LoadWindowClientIdentities() []*connect.WindowClientIdentity {
	self.store.mutex.Lock()
	defer self.store.mutex.Unlock()

	identitiesBytes, err := os.ReadFile(self.store.path())
	if err != nil {
		return nil
	}
	var persisted persistedWindowIdentities
	if err := json.Unmarshal(identitiesBytes, &persisted); err != nil {
		return nil
	}
	if persisted.OwnerClientId != self.store.ownerClientId.String() {
		return nil
	}
	if persisted.SpecsFingerprint != self.specsFingerprint {
		return nil
	}
	if persisted.SavedAt.IsZero() || windowIdentitiesStaleAfter < time.Since(persisted.SavedAt) {
		return nil
	}

	identities := []*connect.WindowClientIdentity{}
	for _, p := range persisted.Identities {
		clientId, err := connect.ParseId(p.ClientId)
		if err != nil {
			continue
		}
		instanceId, err := connect.ParseId(p.InstanceId)
		if err != nil {
			continue
		}
		destinationIds := []connect.Id{}
		ok := true
		for _, idStr := range p.Destination {
			id, err := connect.ParseId(idStr)
			if err != nil {
				ok = false
				break
			}
			destinationIds = append(destinationIds, id)
		}
		if !ok || p.ByJwt == "" {
			continue
		}
		destination, err := connect.NewMultiHopId(destinationIds...)
		if err != nil {
			continue
		}
		identities = append(identities, &connect.WindowClientIdentity{
			ClientId:      clientId,
			ByJwt:         p.ByJwt,
			InstanceId:    instanceId,
			Destination:   destination,
			Location:      p.Location,
			LocationMatch: p.LocationMatch,
		})
	}
	return identities
}

// windowIdentityStoreGenerations makes persistence a process-restart
// optimization, never an in-process handoff mechanism. Only the first
// destination generator may restore the snapshot left by a prior process.
// Later generators start with fresh derived clients, so an asynchronously
// retiring predecessor cannot deactivate a client the replacement just
// restored. Store calls are serialized and rejected once their generation is
// stale. A replacement clears the old snapshot unless its first live set
// already replaced it.
type windowIdentityStoreGenerations struct {
	mutex          sync.Mutex
	storeMutex     sync.Mutex
	generation     uint64
	restoreClaimed bool
	pendingClear   connect.MultiClientIdentityStore
}

type generationWindowIdentityStore struct {
	owner        *windowIdentityStoreGenerations
	store        connect.MultiClientIdentityStore
	generation   uint64
	allowRestore bool
}

func newWindowIdentityStoreGenerations() *windowIdentityStoreGenerations {
	return &windowIdentityStoreGenerations{}
}

func (self *windowIdentityStoreGenerations) Next(store connect.MultiClientIdentityStore) connect.MultiClientIdentityStore {
	if store == nil {
		return nil
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.generation += 1
	allowRestore := !self.restoreClaimed
	self.restoreClaimed = true
	if !allowRestore {
		self.pendingClear = store
	}
	return &generationWindowIdentityStore{
		owner:        self,
		store:        store,
		generation:   self.generation,
		allowRestore: allowRestore,
	}
}

func (self *windowIdentityStoreGenerations) isCurrent(generation uint64) bool {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.generation == generation
}

// The device joins the generator's writer, but the optional load can
// outlive it. Wait for an admitted clear, then leave late callbacks with no
// authority over the next device's storage. A clear no load came to is
// dropped: a window closed before it loaded leaves the saved snapshot.
func (self *windowIdentityStoreGenerations) close() {
	if self == nil {
		return
	}
	self.storeMutex.Lock()
	defer self.storeMutex.Unlock()
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.generation += 1
	self.pendingClear = nil
}

// Either the first live snapshot or the initial clear replaces the prior
// generation. A delayed clear cannot erase a snapshot already stored.
func (self *generationWindowIdentityStore) storeSnapshot(identities []*connect.WindowClientIdentity, initialClear bool) {
	self.owner.storeMutex.Lock()
	defer self.owner.storeMutex.Unlock()
	self.owner.mutex.Lock()
	current := self.owner.generation == self.generation && (!initialClear || self.owner.pendingClear != nil)
	if current {
		self.owner.pendingClear = nil
	}
	self.owner.mutex.Unlock()
	if current {
		self.store.StoreWindowClientIdentities(identities)
	}
}

// A live snapshot replaces the complete set, including an empty one.
func (self *generationWindowIdentityStore) StoreWindowClientIdentities(identities []*connect.WindowClientIdentity) {
	self.storeSnapshot(identities, false)
}

func (self *generationWindowIdentityStore) LoadWindowClientIdentities() []*connect.WindowClientIdentity {
	return self.LoadWindowClientIdentitiesContext(context.Background())
}

func (self *generationWindowIdentityStore) LoadWindowClientIdentitiesContext(ctx context.Context) []*connect.WindowClientIdentity {
	if !self.owner.isCurrent(self.generation) {
		return nil
	}
	if ctx.Err() != nil {
		// the window was closed before it loaded
		return nil
	}
	if !self.allowRestore {
		self.storeSnapshot(nil, true)
		return nil
	}

	var identities []*connect.WindowClientIdentity
	if store, ok := self.store.(connect.MultiClientIdentityStoreContext); ok {
		identities = store.LoadWindowClientIdentitiesContext(ctx)
	} else {
		identities = self.store.LoadWindowClientIdentities()
	}
	if !self.owner.isCurrent(self.generation) {
		return nil
	}
	return identities
}

// The providers the user removed from a destination, kept beside the window
// identities by the same owner (device_local_removed_providers.go).
type persistedRemovedProviders struct {
	OwnerClientId          string                      `json:"owner_client_id"`
	DestinationFingerprint string                      `json:"destination_fingerprint"`
	Providers              []*persistedRemovedProvider `json:"providers"`
}

type persistedRemovedProvider struct {
	ClientId  string    `json:"client_id"`
	RemovedAt time.Time `json:"removed_at"`
}

func (self *localStateWindowIdentityStore) removedProvidersPath() string {
	return filepath.Join(self.localState.localStorageDir, ".window_removed_providers")
}

// Keeps the removed providers of a destination, replacing those kept; none
// keeps nothing. A snapshot older than the one last stored is dropped.
func (self *localStateWindowIdentityStore) StoreRemovedProviders(snapshot *removedProvidersSnapshot) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if snapshot.generation <= self.removedProvidersGeneration {
		return
	}
	self.removedProvidersGeneration = snapshot.generation
	if len(snapshot.providers) == 0 {
		os.Remove(self.removedProvidersPath())
		return
	}
	persisted := &persistedRemovedProviders{
		OwnerClientId:          self.ownerClientId.String(),
		DestinationFingerprint: snapshot.fingerprint,
	}
	for providerClientId, removedTime := range snapshot.providers {
		persisted.Providers = append(persisted.Providers, &persistedRemovedProvider{
			ClientId:  providerClientId.String(),
			RemovedAt: removedTime,
		})
	}
	if persistedBytes, err := json.Marshal(persisted); err == nil {
		os.WriteFile(self.removedProvidersPath(), persistedBytes, LocalStorageFilePermissions)
	}
}

// The removed providers kept for this owner and their destination's
// fingerprint, those that still hold at now; none when nothing is kept.
func (self *localStateWindowIdentityStore) LoadRemovedProviders(now time.Time, maxAge time.Duration) (string, map[connect.Id]time.Time) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	persistedBytes, err := os.ReadFile(self.removedProvidersPath())
	if err != nil {
		return "", nil
	}
	var persisted persistedRemovedProviders
	if err := json.Unmarshal(persistedBytes, &persisted); err != nil || persisted.OwnerClientId != self.ownerClientId.String() {
		return "", nil
	}
	providers := map[connect.Id]time.Time{}
	for _, provider := range persisted.Providers {
		if provider == nil || !removedProviderHolds(provider.RemovedAt, now, maxAge) {
			continue
		}
		providerClientId, err := connect.ParseId(provider.ClientId)
		if err != nil {
			continue
		}
		providers[providerClientId] = provider.RemovedAt
	}
	if len(providers) == 0 {
		return "", nil
	}
	return persisted.DestinationFingerprint, providers
}
