//go:build !ios_extension && !js

package sdk

// sidecar_sign_out.go -- signing this device out of its network (owner decision
// 1187). An app's page asks SignOutStorage first, and says what it answers, then
// calls SidecarAppHost.SignOut with what the person agreed to, and signs out of
// the app itself only after Ok:
//
//	none     nothing of the network's storage is here: SignOut(false, false)
//	own      only this device uses the storage, and signing out deletes it for
//	         good: the page says what goes, and SignOut(true, false) is the
//	         person's own yes to that
//	shared   others use it: no sign-out. The page names them and leads to moving
//	         the storage, or to removing a device that is gone. A page that has the
//	         sentences for a removed device asks Removed first: with it the storage
//	         may go by SignOut(true, false), once the page said what those lose
//	unknown  it can't be read. SignOut(false, true) leaves it here for whoever
//	         still needs it; KeptStorage lists it until the person deletes it
//
// A refusal changes nothing. A sign-out needs URnetwork's servers, which end this
// device's place in the network: SidecarSignOutOffline until they answer.
//
// The host alone calls the sign-out here (sidecar_app_host_sign_out.go): the core is
// afterwards as before a first enrollment, and a host that didn't know would set
// this phone up again while the app still has the sign-in. It also goes on with what
// an app's end cut short.
//
// ReviewSignOut says besides which repos have their only copy here and which shared
// inboxes' keys may go with this device (QD-1767). SignOutDevice takes that review,
// and refuses where the device would lose something else by then.
//
// A computer signs out by its services' own call (sidecar_daemon_sign_out.go), and one
// whose person runs ur by ur logout, so the calls here answer SidecarSignOutNotHere for
// an app that is paired with a daemon.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// What a sign-out would do to the storage on this device
// (SidecarSignOutStorage.StateId). Keep these untyped so gomobile exports them.
const (
	SidecarSignOutStorageNone    = "none"
	SidecarSignOutStorageOwn     = "own"
	SidecarSignOutStorageShared  = "shared"
	SidecarSignOutStorageUnknown = "unknown"
)

// Why a sign-out or a deletion was refused (SidecarResult.Code).
const (
	// the storage needs a yes of its own, or has others who use it
	SidecarSignOutAsksOwn     = "sign_out_storage_own"
	SidecarSignOutAsksShared  = "sign_out_storage_shared"
	SidecarSignOutAsksUnknown = "sign_out_storage_unknown"
	// nothing of a network is here
	SidecarSignOutNotEnrolled = "sign_out_not_enrolled"
	// ur daemon has the sidecar
	SidecarSignOutNotHere = "sign_out_not_here"
	// the servers can't be reached, or haven't said yet what the network is
	SidecarSignOutOffline = "sign_out_offline"
	// the key store is locked
	SidecarSignOutLocked = "sign_out_locked"
	// this device started new and isn't let in again yet: it has nothing to leave with until then
	SidecarSignOutStartOver = "sign_out_start_over"
	SidecarSignOutFailed    = "sign_out_failed"
	// what the device would lose has changed since the person saw it: review again
	SidecarSignOutChanged = "sign_out_changed"
	// the ur services on this computer don't answer, so nobody can say what is here
	SidecarSignOutNoAnswer = "sign_out_no_answer"
	// no such storage is kept here
	SidecarKeptStorageAbsent = "kept_storage_absent"
	// others use the old device's storage, so it stays
	SidecarKeptStorageShared = "kept_storage_shared"
	// the old device's storage can't be read now, so it stays
	SidecarKeptStorageUnread = "kept_storage_unread"
)

// SidecarResult.Value of a sign-out that is done while something of the network
// is still on this device: the next start goes on with it.
const SidecarSignOutErasePending = "erase_pending"

// Another device or person that uses the storage on this device.
type SidecarSignOutOther struct {
	// nil for a person with no device in the storage
	SidecarId *Id `json:"sidecar_id"`
	// nil for a device that is no person's, as a job's
	MemberId *Id `json:"member_id"`
	// the device's name, "" where this device doesn't know it
	Name string `json:"name"`
	// one of this person's own devices
	Mine bool `json:"mine"`
}

type SidecarSignOutOtherList struct {
	exportedList[*SidecarSignOutOther]
}

func newSidecarSignOutOtherList() *SidecarSignOutOtherList {
	return &SidecarSignOutOtherList{exportedList: *newExportedList[*SidecarSignOutOther]()}
}

// What a sign-out would do to the storage on this device.
type SidecarSignOutStorage struct {
	// SidecarSignOutStorageNone and its siblings
	StateId string `json:"state"`
	// what goes for good, for own
	FolderCount  int   `json:"folder_count"`
	MailboxCount int   `json:"mailbox_count"`
	VaultCount   int   `json:"vault_count"`
	ByteCount    int64 `json:"byte_count"`
	// for shared, and who else its log names on a removed device
	Others *SidecarSignOutOtherList `json:"-"`
	// this device was removed from its network and still has the storage it kept, which
	// nobody else can use any more. The state is own, or shared where others are named:
	// what they saved only here goes too, so the page says so in a sentence of its own
	// (sign_out_storage_removed), names them, and has Export beside its buttons
	Removed bool `json:"removed"`
	// only URnetwork's servers say that it was removed, and its own records don't:
	// sign_out_storage_removed_servers in place of the first
	RemovedByServers bool `json:"removed_by_servers"`
	// unknown because the storage is being moved, which the person can finish first
	Moving bool `json:"moving"`
}

type SidecarSignOutStorageCallback interface {
	// storage is nil with an error, and then the page offers to try again and no
	// sign-out
	Result(storage *SidecarSignOutStorage, err error)
}

// Why a storage is kept beside the one in use, or without one
// (SidecarKeptStorage.ReasonId, SidecarLeftStorage.ReasonId).
const (
	// a sign-out left it because it couldn't be read, and its keys are gone
	SidecarKeptStorageSignOut = "sign_out"
	// it is this device's from before it started over, and the new one has its own
	SidecarKeptStorageStartOver = "start_over"
	// its person signed out of the app alone, and finds it again after signing in
	SidecarKeptStorageLeftSignedIn = "left_signed_in"
)

// Which storage a device goes on in after a start over (Sidecar.StorageStartId).
const (
	// nobody could let it into the old one, so it started its own beside it
	SidecarStorageStartOwn = "own"
	// another device holds the network's storage, and this one has joined it
	SidecarStorageStartJoined = "joined"
)

// Storage on this device that the device in place doesn't use.
type SidecarKeptStorage struct {
	// names it for KeptStorageContents and DeleteKeptStorageByKey, and never
	// changes; not to show
	Key       string `json:"key"`
	NetworkId *Id    `json:"network_id"`
	// SidecarKeptStorageSignOut or SidecarKeptStorageStartOver
	ReasonId string `json:"reason"`
	// the old device whose storage it is, nil for a sign-out's
	OldSidecarId *Id `json:"old_sidecar_id"`
	// a device kept here can open it again
	CanUse bool `json:"can_use"`
	// DeleteKeptStorageByKey takes it, once the person confirmed. One that a start
	// over left takes its old device with it, and the page says what is in it first
	CanDelete bool `json:"can_delete"`
	// when this device signed out, or started over, in ms since the epoch
	KeptAtMillis int64 `json:"kept_at_millis"`
	// what its files take, 0 where that can't be told
	ByteCount int64 `json:"byte_count"`
}

type SidecarKeptStorageList struct {
	exportedList[*SidecarKeptStorage]
}

func newSidecarSignOutId(id sidecar.Id) *Id {
	if id == (sidecar.Id{}) {
		return nil
	}
	return newId([16]byte(id))
}

func newSidecarSignOutStorage(held *sidecar.SidecarLogoutStorage) *SidecarSignOutStorage {
	storage := &SidecarSignOutStorage{
		StateId: SidecarSignOutStorageUnknown, Others: newSidecarSignOutOtherList(),
		FolderCount: held.FolderCount, MailboxCount: held.MailboxCount, VaultCount: held.VaultCount,
		ByteCount: held.StoreByteCount, Moving: held.Moving,
	}
	switch held.State {
	case sidecar.SidecarLogoutStorageNone:
		storage.StateId = SidecarSignOutStorageNone
	case sidecar.SidecarLogoutStorageOwn:
		storage.StateId = SidecarSignOutStorageOwn
		storage.Removed, storage.RemovedByServers = held.Removed, held.Removed && held.RemovedByServers
		if held.Removed && 0 < len(held.Others) {
			// "only this device uses it" would be untrue
			storage.StateId = SidecarSignOutStorageShared
		}
	case sidecar.SidecarLogoutStorageShared:
		storage.StateId = SidecarSignOutStorageShared
	}
	for _, other := range held.Others {
		storage.Others.addAll(&SidecarSignOutOther{
			SidecarId: newSidecarSignOutId(other.SidecarId), MemberId: newSidecarSignOutId(other.MemberId), Name: other.Name, Mine: other.Mine,
		})
	}
	return storage
}

var (
	errSidecarSignOutNotHere = errors.New("ur daemon has this device's sidecar: ur logout signs it out")
	// SidecarSignOutNoAnswer: nothing is known, and nothing was changed that anybody could tell
	errSidecarSignOutNoAnswer = errors.New("the ur services on this computer don't answer")
)

// The core of this Sidecar with its instance held open for one call, until done.
func (self *Sidecar) signOutCore() (core *sidecar.Sidecar, done func(), err error) {
	core, _ = self.viewBackends()
	if core == nil {
		return nil, nil, errSidecarSignOutNotHere
	}
	if !self.beginLocalWork() {
		return nil, nil, sidecar.ErrSidecarClosed
	}
	return core, self.localWork.Done, nil
}

// A sign-out's or a deletion's answer: its refusals by their code, the core's
// words for a person who reads a log.
func newSidecarSignOutResult(err error) *SidecarResult {
	if err == nil {
		return &SidecarResult{Ok: true}
	}
	if errors.Is(err, sidecar.ErrSidecarErasePending) {
		return &SidecarResult{Ok: true, Value: SidecarSignOutErasePending}
	}
	code := SidecarSignOutFailed
	switch {
	case errors.Is(err, sidecar.ErrSidecarLogoutStorageOwn):
		code = SidecarSignOutAsksOwn
	case errors.Is(err, sidecar.ErrSidecarLogoutStorageShared):
		code = SidecarSignOutAsksShared
	case errors.Is(err, sidecar.ErrSidecarLogoutStorageUnknown):
		code = SidecarSignOutAsksUnknown
	case errors.Is(err, sidecar.ErrSidecarLogoutReviewStale):
		code = SidecarSignOutChanged
	case errors.Is(err, sidecar.ErrSidecarNoIdentity), errors.Is(err, sidecar.ErrSidecarDevicesPrecondition):
		code = SidecarSignOutNotEnrolled
	case errors.Is(err, errSidecarSignOutNotHere):
		code = SidecarSignOutNotHere
	case errors.Is(err, errSidecarSignOutNoAnswer):
		code = SidecarSignOutNoAnswer
	case errors.Is(err, sidecar.ErrSidecarNoKeptStorage):
		code = SidecarKeptStorageAbsent
	case errors.Is(err, sidecar.ErrSidecarKeptStorageShared):
		code = SidecarKeptStorageShared
	case errors.Is(err, sidecar.ErrSidecarKeptStorageUnread):
		code = SidecarKeptStorageUnread
	case errors.Is(err, sidecar.ErrSidecarStoreLocked):
		code = SidecarSignOutLocked
	case errors.Is(err, sidecar.ErrSidecarStartOverPending):
		code = SidecarSignOutStartOver
	case errors.Is(err, sidecar.ErrSidecarLogoutPending), errors.Is(err, sidecar.ErrSidecarLogoutUnverified),
		errors.Is(err, sidecar.ErrSidecarActNoAuthority):
		// the sign-out that is signed goes again with the next one; what an unverified device would lose isn't known
		code = SidecarSignOutOffline
	}
	return &SidecarResult{Code: code, Message: err.Error()}
}

// Reads what a sign-out would do to the storage here, and changes nothing.
func (self *Sidecar) SignOutStorage(callback SidecarSignOutStorageCallback) {
	self.readStorage(callback, func(ctx context.Context, core *sidecar.Sidecar) (*sidecar.SidecarLogoutStorage, error) {
		held, err := core.LogoutStorage(ctx)
		if errors.Is(err, sidecar.ErrSidecarNoIdentity) {
			// not in the network yet, or its enrollment was cut off: a sign-out loses no storage
			return &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageNone}, nil
		}
		return held, err
	})
}

func (self *Sidecar) readStorage(callback SidecarSignOutStorageCallback, read func(ctx context.Context, core *sidecar.Sidecar) (*sidecar.SidecarLogoutStorage, error)) {
	go func() {
		storage, err := traceWithReturnError(func() (*SidecarSignOutStorage, error) {
			core, done, err := self.signOutCore()
			if err != nil {
				return nil, err
			}
			defer done()
			held, err := read(self.ctx, core)
			if err != nil {
				return nil, err
			}
			return newSidecarSignOutStorage(held), nil
		})
		if callback == nil {
			return
		}
		if err != nil {
			callback.Result(nil, err)
			return
		}
		callback.Result(storage, nil)
	}()
}

// Signs this device out of its network and erases the network from it: its keys,
// what its agents worked on here, and its storage where deleteStorage is the
// person's yes to that. keepUnreadableStorage is their yes to leaving storage here
// that can't be read. Neither stands for the other. networkId is the network of the
// app's sign-in: where this device never got into it, what its cut-off enrollment
// left goes. review is what the person was shown of what else it loses
// (sidecar_sign_out_losses.go). SidecarAppHost.SignOut's alone.
func (self *Sidecar) signOut(networkId string, review string, deleteStorage bool, keepUnreadableStorage bool, callback SidecarResultCallback) {
	self.signOutAct(callback, func(ctx context.Context, core *sidecar.Sidecar) error {
		// the zero Id for one that doesn't parse, which names none
		signedInId, _ := sidecar.ParseId(networkId)
		args := &sidecar.SidecarLogoutArgs{
			NetworkId: signedInId, ReviewSha256: review,
			DeleteStorage: deleteStorage, KeepUnreadableStorage: keepUnreadableStorage, Origin: sidecar.SidecarActConfirmed,
		}
		err := core.LogoutReviewed(ctx, args)
		if review == "" && (errors.Is(err, sidecar.ErrSidecarDevicesPrecondition) || errors.Is(err, sidecar.ErrSidecarActNoAuthority)) {
			// it still can't tell what it would lose, as the person was told
			return core.LogoutWith(ctx, args)
		}
		return err
	})
}

// ReviewSignOut's answer, json in the result's Value.
type sidecarSignOutReview struct {
	SidecarId string `json:"sidecar_id"`
	// Repos no other store holds a copy of. An app shows each by its directory name.
	OnlyCopies []sidecarSignOutRepo `json:"only_copies"`
	// Changes written here that the network's store does not have yet.
	Queued int `json:"queued"`
	// The app offers to move the only copies before it asks for the confirmation.
	OfferMove bool `json:"offer_move"`
	// The shared inboxes whose keys may go with the device, none in most sign-outs: the app shows each one's notice.
	Inboxes []*sidecarTeamRevokeInbox `json:"inboxes,omitempty"`
	// What SignOutDevice takes.
	Review string `json:"review"`
}

type sidecarSignOutRepo struct {
	RepoId string `json:"repo_id"`
	Kind   string `json:"kind"`
}

// What signing this device out would lose, as json in the result's Value: sidecar_id, only_copies (each a repo_id and
// kind), queued, offer_move, inboxes and review. It changes nothing but the inbox keys that it hands on.
func (self *Sidecar) ReviewSignOut(callback SidecarResultCallback) {
	self.signOutActValue(callback, func(ctx context.Context, core *sidecar.Sidecar) (string, error) {
		review, err := core.ReviewLogout()
		if err != nil {
			return "", err
		}
		return sidecarSignOutReviewOf(review)
	})
}

// Signs this device out of its network, once the person has confirmed the review that ReviewSignOut answered.
// deleteStorage is their yes to losing the storage that only this device uses, which the review doesn't stand for. The
// state listeners then read unenrolled. An app with a SidecarAppHost calls the host's SignOut: this one leaves the app
// signed in, and a host would set the device up again.
func (self *Sidecar) SignOutDevice(review string, deleteStorage bool, callback SidecarResultCallback) {
	self.signOutAct(callback, func(ctx context.Context, core *sidecar.Sidecar) error {
		// one at a time with EnrollWithDevice, which enrolls this device again
		self.enrollmentLock.Lock()
		defer self.enrollmentLock.Unlock()
		return core.LogoutReviewed(ctx, &sidecar.SidecarLogoutArgs{ReviewSha256: review, DeleteStorage: deleteStorage, Origin: sidecar.SidecarActConfirmed})
	})
}

func sidecarSignOutReviewOf(review *sidecar.SidecarLogoutReview) (string, error) {
	bound := &sidecarSignOutReview{
		SidecarId: review.SidecarId.String(), OnlyCopies: []sidecarSignOutRepo{}, Queued: review.Queued,
		OfferMove: 0 < len(review.OnlyCopies), Review: review.ReviewSha256,
	}
	for _, repo := range review.OnlyCopies {
		bound.OnlyCopies = append(bound.OnlyCopies, sidecarSignOutRepo{RepoId: repo.RepoId.String(), Kind: repo.Kind.String()})
	}
	for _, inbox := range review.Inboxes {
		bound.Inboxes = append(bound.Inboxes, sidecarTeamRevokeInboxOf(inbox))
	}
	encoded, err := json.Marshal(bound)
	return string(encoded), err
}

// Which storage this device goes on in after it started over: SidecarStorageStartOwn or
// SidecarStorageStartJoined, and "" where it never did, goes on in the old one, or it
// isn't certain, when the page says nothing. A daemon's is as of its last status.
func (self *Sidecar) StorageStartId() string {
	core, remote := self.viewBackends()
	if core == nil {
		row, _ := sidecarNetworkRowOf(remote)
		return row.StorageStart
	}
	return string(core.StorageStart())
}

// The storage that sign-outs and start overs left in this person's state on this
// device. What other people left is SidecarAppHost.LeftStorage's.
func (self *Sidecar) KeptStorage() *SidecarKeptStorageList {
	list := &SidecarKeptStorageList{exportedList: *newExportedList[*SidecarKeptStorage]()}
	core, _ := self.viewBackends()
	if core == nil {
		return list
	}
	for _, kept := range core.KeptStorage() {
		list.addAll(&SidecarKeptStorage{
			Key: kept.Key, NetworkId: newSidecarSignOutId(kept.NetworkId), ReasonId: string(kept.Reason), OldSidecarId: newSidecarSignOutId(kept.OldSidecarId),
			CanUse: kept.CanUse, CanDelete: true, KeptAtMillis: kept.KeptAtMs, ByteCount: kept.ByteCount,
		})
	}
	return list
}

// Deletes the storage that a sign-out from networkId left, for good, once the person
// confirmed it in the app. Storage that a device here uses is never taken.
func (self *Sidecar) DeleteKeptStorage(networkId *Id, callback SidecarResultCallback) {
	self.signOutAct(callback, func(ctx context.Context, core *sidecar.Sidecar) error {
		if networkId == nil {
			return sidecar.ErrSidecarNoKeptStorage
		}
		return core.DeleteKeptStorage(ctx, sidecar.Id(networkId.id), sidecar.SidecarActConfirmed, false)
	})
}

// What is in the storage that KeptStorage lists as key, and who else uses it, for the
// page to say before the person decides. SidecarSignOutStorageUnknown for one that a
// sign-out left, whose keys are gone.
func (self *Sidecar) KeptStorageContents(key string, callback SidecarSignOutStorageCallback) {
	self.readStorage(callback, func(ctx context.Context, core *sidecar.Sidecar) (*sidecar.SidecarLogoutStorage, error) {
		return core.KeptStorageContents(ctx, key)
	})
}

// Deletes the storage that KeptStorage lists as key, for good, once the person
// confirmed it in the app. An old device's goes with that device, and only while
// nobody else uses it: SidecarKeptStorageShared and SidecarKeptStorageUnread say why
// it stays.
func (self *Sidecar) DeleteKeptStorageByKey(key string, callback SidecarResultCallback) {
	self.signOutAct(callback, func(ctx context.Context, core *sidecar.Sidecar) error {
		return core.DeleteKeptStorageByKey(ctx, key, sidecar.SidecarActConfirmed, false)
	})
}

func (self *Sidecar) signOutAct(callback SidecarResultCallback, act func(ctx context.Context, core *sidecar.Sidecar) error) {
	self.signOutActValue(callback, func(ctx context.Context, core *sidecar.Sidecar) (string, error) { return "", act(ctx, core) })
}

// signOutAct, whose answer has a value where nothing is refused.
func (self *Sidecar) signOutActValue(callback SidecarResultCallback, act func(ctx context.Context, core *sidecar.Sidecar) (string, error)) {
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			core, done, err := self.signOutCore()
			if err != nil {
				return newSidecarSignOutResult(err), nil
			}
			defer done()
			value, err := act(self.ctx, core)
			result := newSidecarSignOutResult(err)
			if err == nil {
				result.Value = value
			}
			return result, nil
		})
		if callback != nil {
			callback.Result(result, err)
		}
	}()
}
