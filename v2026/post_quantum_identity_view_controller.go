//go:build !ios_extension

// view controller for the identity key screens.
// Surfaces the device's own public identity key (and its canonical display
// hash) and the providers with an established, identity-verified e2e session,
// re-emitting the device's provider identity changes to the ui. The rows
// (GetOwnIdentity, GetProviderIdentityRows) carry the hash in the forms the
// screens show, so every app draws the same grouping rather than its own.
// The key is the long-lived Ed25519 identity key, a classical key: the hash is
// its fingerprint, and the screens title it "Identity key", never post-quantum
// (owner, 2026-12-09).
// All methods are safe for concurrent use.
package sdk

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect/v2026"
)

// How the screens group an identity key hash: 4 characters a group, and a row
// shows the first 4 groups, an ellipsis and the last 2 once there are more
// than 6. Display format, the same on every platform.
const (
	identityKeyHashGroupLength       = 4
	identityKeyHashDisplayHeadGroups = 4
	identityKeyHashDisplayTailGroups = 2
	identityKeyHashDisplayEllipsis   = "\u2026"
)

// One identity row of the identity key screens: the device's own
// (GetOwnIdentity) or a provider's with an established, identity-verified e2e
// session (GetProviderIdentityRows), the same shape and layout for both.
type PostQuantumIdentityRow struct {
	ClientId *Id
	// the long-lived Ed25519 public identity key, which the identicon renders
	// from
	PublicKey []byte
	// the canonical display hash of the key (PublicIdentityKeyHash), 52
	// characters. A copy puts this on the clipboard, never a grouped form.
	PublicKeyHash string
	// the hash as a row shows it: groups of 4 characters, the first 4 groups,
	// an ellipsis, then the last 2
	DisplayHash string
	// every group of the hash, for a view made to read it out, compare it and
	// take a screenshot of it
	GroupedHash string
	// The post-quantum (ML-DSA-87) identity key the session checked against
	// the hash the platform lists for this identity (connect/PQ-IDENTITY.md).
	// PublicKeyHash above is the hash of the Ed25519 key. These are empty, and
	// PostQuantumVerified false, while the session checked Ed25519 alone, and
	// on the device's own row.
	PostQuantumVerified bool
	// the listed hash in the canonical encoding (unpadded uppercase base32),
	// and the same groupings as above
	PostQuantumKeyHash     string
	PostQuantumDisplayHash string
	PostQuantumGroupedHash string
}

type PostQuantumIdentityRowList struct {
	exportedList[*PostQuantumIdentityRow]
}

func NewPostQuantumIdentityRowList() *PostQuantumIdentityRowList {
	return &PostQuantumIdentityRowList{
		exportedList: *newExportedList[*PostQuantumIdentityRow](),
	}
}

// The row for one identity key, with its hash in every form the screens show.
func newPostQuantumIdentityRow(clientId *Id, publicKey []byte) *PostQuantumIdentityRow {
	publicKeyHash := PublicIdentityKeyHash(publicKey)
	displayHash, groupedHash := identityKeyHashForms(publicKeyHash)
	return &PostQuantumIdentityRow{
		ClientId:      clientId,
		PublicKey:     publicKey,
		PublicKeyHash: publicKeyHash,
		DisplayHash:   displayHash,
		GroupedHash:   groupedHash,
	}
}

// A provider's row: its Ed25519 key's hash, and the listed hash of the
// post-quantum key its session checked, when it did.
func newProviderPostQuantumIdentityRow(providerIdentity *ProviderIdentity) *PostQuantumIdentityRow {
	row := newPostQuantumIdentityRow(providerIdentity.ClientId, providerIdentity.PublicKey)
	if providerIdentity.PostQuantumVerified && len(providerIdentity.PostQuantumKeyHash) == 32 {
		// the listed hash already commits to the key: encoded, not hashed again
		row.PostQuantumVerified = true
		row.PostQuantumKeyHash = publicIdentityKeyHashEncoding.EncodeToString(providerIdentity.PostQuantumKeyHash)
		row.PostQuantumDisplayHash, row.PostQuantumGroupedHash = identityKeyHashForms(row.PostQuantumKeyHash)
	}
	return row
}

// The display and grouped forms of a canonical hash: groups of 4 characters,
// and the first 4 groups, an ellipsis and the last 2 once there are more than 6.
func identityKeyHashForms(hash string) (displayHash string, groupedHash string) {
	groups := []string{}
	for i := 0; i < len(hash); i += identityKeyHashGroupLength {
		groups = append(groups, hash[i:min(i+identityKeyHashGroupLength, len(hash))])
	}
	displayGroups := groups
	if identityKeyHashDisplayHeadGroups+identityKeyHashDisplayTailGroups < len(groups) {
		displayGroups = slices.Concat(
			groups[:identityKeyHashDisplayHeadGroups],
			[]string{identityKeyHashDisplayEllipsis},
			groups[len(groups)-identityKeyHashDisplayTailGroups:],
		)
	}
	return strings.Join(displayGroups, " "), strings.Join(groups, " ")
}

type PostQuantumIdentityListener interface {
	ProviderIdentitiesChanged()
}

type PostQuantumIdentityViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	stateLock sync.Mutex

	providerIdentitiesChangedSub Sub

	postQuantumIdentityListeners *connect.CallbackList[PostQuantumIdentityListener]
}

func newPostQuantumIdentityViewController(ctx context.Context, device Device) *PostQuantumIdentityViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &PostQuantumIdentityViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		postQuantumIdentityListeners: connect.NewCallbackList[PostQuantumIdentityListener](),
	}
	return vc
}

// GetPublicIdentityKey returns the device provider client's long-lived public
// identity key, or nil when unavailable
func (self *PostQuantumIdentityViewController) GetPublicIdentityKey() []byte {
	return self.device.GetPublicIdentityKey()
}

// GetPublicIdentityKeyHash returns the canonical display hash of the device's
// public identity key (see `PublicIdentityKeyHash`), or "" when unavailable
func (self *PostQuantumIdentityViewController) GetPublicIdentityKeyHash() string {
	return self.device.GetPublicIdentityKeyHash()
}

// GetProviderIdentities returns the providers with an established,
// identity-verified e2e session. Empty (never nil) when disconnected
func (self *PostQuantumIdentityViewController) GetProviderIdentities() *ProviderIdentityList {
	return self.device.GetProviderIdentities()
}

// GetOwnIdentity returns the device's own identity as a row, the same shape as
// a provider's, with this device's client id; nil while the device has no
// identity key
func (self *PostQuantumIdentityViewController) GetOwnIdentity() *PostQuantumIdentityRow {
	publicKey := self.device.GetPublicIdentityKey()
	if len(publicKey) == 0 {
		return nil
	}
	return newPostQuantumIdentityRow(self.device.GetClientId(), publicKey)
}

// GetProviderIdentityRows returns GetProviderIdentities as rows, in its order.
// A provider with no client id or no key is left out. Empty (never nil) when
// disconnected
func (self *PostQuantumIdentityViewController) GetProviderIdentityRows() *PostQuantumIdentityRowList {
	rows := NewPostQuantumIdentityRowList()
	providerIdentities := self.device.GetProviderIdentities()
	if providerIdentities == nil {
		return rows
	}
	for _, providerIdentity := range providerIdentities.getAll() {
		if providerIdentity == nil || providerIdentity.ClientId == nil || len(providerIdentity.PublicKey) == 0 {
			continue
		}
		rows.Add(newProviderPostQuantumIdentityRow(providerIdentity))
	}
	return rows
}

// ProviderIdentityChangeListener. re-emitted to the ui listeners
func (self *PostQuantumIdentityViewController) ProviderIdentitiesChanged() {
	self.providerIdentitiesChanged()
}

func (self *PostQuantumIdentityViewController) providerIdentitiesChanged() {
	for _, listener := range self.postQuantumIdentityListeners.Get() {
		connect.HandleError(func() {
			listener.ProviderIdentitiesChanged()
		})
	}
}

func (self *PostQuantumIdentityViewController) AddPostQuantumIdentityListener(listener PostQuantumIdentityListener) Sub {
	callbackId := self.postQuantumIdentityListeners.Add(listener)
	return newSub(func() {
		self.postQuantumIdentityListeners.Remove(callbackId)
	})
}

func (self *PostQuantumIdentityViewController) Start() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.providerIdentitiesChangedSub == nil {
			self.providerIdentitiesChangedSub = self.device.AddProviderIdentityChangeListener(self)
		}
	}()
	// seed the ui with the current state
	self.providerIdentitiesChanged()
}

func (self *PostQuantumIdentityViewController) Stop() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.providerIdentitiesChangedSub != nil {
		self.providerIdentitiesChangedSub.Close()
		self.providerIdentitiesChangedSub = nil
	}
}

func (self *PostQuantumIdentityViewController) Close() {
	deviceLog(self.device).Info("[pqivc]close")
	self.cancel()
	self.Stop()
}
