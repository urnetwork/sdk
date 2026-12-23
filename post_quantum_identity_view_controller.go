//go:build !ios_extension && !sidecar_page

// view controller for the identity key screens.
// Surfaces the device's own public identity key (and its canonical display
// hash) and the providers with an established, identity-verified e2e session,
// re-emitting the device's provider identity changes to the ui. The rows
// (GetOwnIdentity, GetProviderIdentityRows) carry the hash in the forms the
// screens show, so every app draws the same grouping rather than its own.
// The key is the long-lived Ed25519 identity key, a classical key: the hash is
// its fingerprint, and the screens title it "Identity key", never post-quantum
// (owner, 2026-12-09).
// The identicons (GetIdenticonPng) render on the controller's own goroutine,
// never on the caller's: the apps read the controller on their ui thread, and
// a render there held the Android main thread past its input deadline (factury
// crash/android A22). Each (key, size) renders once, and the listeners are
// told once a batch of renders is done, so a screen re-reads once per batch.
// All methods are safe for concurrent use.
package sdk

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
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

// One identicon raster: an identity key at a pixel size.
type identiconKey struct {
	publicKey string
	size      int
}

// An identicon raster the controller holds: queued or rendering until done.
type identiconRender struct {
	done bool
	// nil while not done, and when the render failed
	png []byte
}

type PostQuantumIdentityViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	renderIdenticonPng func(input []byte, size int) ([]byte, error)

	stateLock sync.Mutex

	providerIdentitiesChangedSub Sub

	// the rasters asked for, kept while their key is one the device lists
	identiconKeyRenders map[identiconKey]*identiconRender
	// asked for and not yet rendering, oldest first
	pendingIdenticonKeys []identiconKey
	// the device's identities changed: drop the rasters of keys it no longer
	// lists
	identiconPrunePending bool
	// wakes run, which renders the pending rasters and prunes
	identiconWork chan struct{}

	postQuantumIdentityListeners *connect.CallbackList[PostQuantumIdentityListener]
}

func newPostQuantumIdentityViewController(ctx context.Context, device Device) *PostQuantumIdentityViewController {
	return newPostQuantumIdentityViewControllerWithRenderer(ctx, device, RenderIdenticonPng)
}

// A controller that renders its identicons with `renderIdenticonPng`, which
// tests replace.
func newPostQuantumIdentityViewControllerWithRenderer(
	ctx context.Context,
	device Device,
	renderIdenticonPng func(input []byte, size int) ([]byte, error),
) *PostQuantumIdentityViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &PostQuantumIdentityViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		renderIdenticonPng: renderIdenticonPng,

		identiconKeyRenders: map[identiconKey]*identiconRender{},
		identiconWork:       make(chan struct{}, 1),

		postQuantumIdentityListeners: connect.NewCallbackList[PostQuantumIdentityListener](),
	}
	go vc.run()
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

// GetIdenticonPng returns the canonical identicon png of `publicKey` at `size`
// pixels (RenderIdenticonPng) once the controller has rendered it, and nil
// until then. It never renders on the caller's thread, so a ui thread may call
// it at every update: the first ask queues the render on the controller's own
// goroutine, the listeners are told (ProviderIdentitiesChanged) once the queue
// is drained, and a re-read then finds the png. Each (key, size) renders once;
// a failed render stays nil. A raster is kept while its key is the device's
// own or a listed provider's, and dropped at the first change after the key
// leaves them. The png is shared and must not be modified.
func (self *PostQuantumIdentityViewController) GetIdenticonPng(publicKey []byte, size int) []byte {
	if len(publicKey) == 0 {
		return nil
	}
	key := identiconKey{
		publicKey: string(publicKey),
		size:      size,
	}
	queued := false
	png := func() []byte {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if render, ok := self.identiconKeyRenders[key]; ok {
			return render.png
		}
		self.identiconKeyRenders[key] = &identiconRender{}
		self.pendingIdenticonKeys = append(self.pendingIdenticonKeys, key)
		queued = true
		return nil
	}()
	if queued {
		self.wakeIdenticonWork()
	}
	return png
}

func (self *PostQuantumIdentityViewController) wakeIdenticonWork() {
	select {
	case self.identiconWork <- struct{}{}:
	default:
		// already woken; run takes everything pending when it wakes
	}
}

// Renders the pending identicons, oldest first, and tells the listeners once
// none is left, so a screen that asks for many rasters re-reads once per
// batch. Prunes the rasters of keys the device no longer lists after its
// identities change, here rather than in the device's callback, which must
// not read the device back. A prune asked for before a raster is taken runs
// before that raster renders.
func (self *PostQuantumIdentityViewController) run() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.identiconWork:
		}

		rendered := false
		for {
			// the prune and the queue are taken together, so a raster asked
			// for after a change renders after the change's prune
			prune, pendingKeys := func() (bool, []identiconKey) {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				prune := self.identiconPrunePending
				self.identiconPrunePending = false
				pendingKeys := self.pendingIdenticonKeys
				self.pendingIdenticonKeys = nil
				return prune, pendingKeys
			}()
			if prune {
				self.pruneIdenticons()
			}
			pendingKeys = func() []identiconKey {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				// a key pruned while it waited is not rendered, and a key
				// asked for again after a prune is rendered once
				renderKeys := []identiconKey{}
				seenKeys := map[identiconKey]bool{}
				for _, key := range pendingKeys {
					if render, ok := self.identiconKeyRenders[key]; ok && !render.done && !seenKeys[key] {
						seenKeys[key] = true
						renderKeys = append(renderKeys, key)
					}
				}
				return renderKeys
			}()
			if !prune && len(pendingKeys) == 0 {
				break
			}
			for _, key := range pendingKeys {
				if self.ctx.Err() != nil {
					return
				}
				var png []byte
				connect.HandleError(func() {
					var err error
					png, err = self.renderIdenticonPng([]byte(key.publicKey), key.size)
					if err != nil {
						deviceLog(self.device).Infof("[pqivc]identicon render failed: %s", err)
						png = nil
					}
				})
				func() {
					self.stateLock.Lock()
					defer self.stateLock.Unlock()
					// a raster pruned while it rendered is dropped
					if render, ok := self.identiconKeyRenders[key]; ok && !render.done {
						render.done = true
						render.png = png
					}
				}()
				rendered = true
			}
		}
		if rendered {
			self.providerIdentitiesChanged()
		}
	}
}

// Drops the rasters whose key is neither the device's own nor a listed
// provider's.
func (self *PostQuantumIdentityViewController) pruneIdenticons() {
	publicKeys := map[string]bool{}
	if publicKey := self.device.GetPublicIdentityKey(); 0 < len(publicKey) {
		publicKeys[string(publicKey)] = true
	}
	if providerIdentities := self.device.GetProviderIdentities(); providerIdentities != nil {
		for _, providerIdentity := range providerIdentities.getAll() {
			if providerIdentity != nil && 0 < len(providerIdentity.PublicKey) {
				publicKeys[string(providerIdentity.PublicKey)] = true
			}
		}
	}

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for key := range self.identiconKeyRenders {
		if !publicKeys[key.publicKey] {
			delete(self.identiconKeyRenders, key)
		}
	}
}

// ProviderIdentityChangeListener. re-emitted to the ui listeners
func (self *PostQuantumIdentityViewController) ProviderIdentitiesChanged() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.identiconPrunePending = true
	}()
	self.wakeIdenticonWork()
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
