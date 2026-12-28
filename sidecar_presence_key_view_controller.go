//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_presence_key_view_controller.go -- Settings > Privacy, this device's
// approval key (DESIGN.md §16.6's register and remove rows): whether the device
// holds one, its making, its removal, and the person's keys on their other
// devices.
//
// A key is made and registered in one act, which the person confirms in the
// app and then to the device itself. A key that the network counts on and the
// device lost can sign nothing, its own removal included, so the page sends the
// person to another of their devices, where the same list removes it.

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarPresenceKeyViewListener interface {
	PresenceKeyViewChanged()
}

// Where this device's key stands beyond the SidecarPresenceKey* values
// (SidecarPresenceKeySnapshot.StateId).
const (
	// registered here, and waiting for the network to take it
	SidecarPresenceKeyAdding = "adding"
	// removed here, and waiting for the network to take that
	SidecarPresenceKeyRemoving = "removing"
)

// What came of the last change (SidecarPresenceKeySnapshot.OutcomeId).
const (
	SidecarPresenceKeyOutcomeNone    = ""
	SidecarPresenceKeyOutcomeAdded   = "added"
	SidecarPresenceKeyOutcomeRemoved = "removed"
	// signed, and it counts once the network has it
	SidecarPresenceKeyOutcomeSending = "sending"
	// nothing changed: OutcomePresenceId says why
	SidecarPresenceKeyOutcomeNotConfirmed = "not_confirmed"
	// nothing changed: the network or this device refused it
	SidecarPresenceKeyOutcomeRefused = "refused"
)

// One of the person's approval keys on another of their devices. Immutable.
type SidecarPresenceKeyRow struct {
	// what Remove names
	Key      string `json:"key"`
	DeviceId string `json:"device_id"`
	// "" where it can't be read
	DeviceName      string `json:"device_name"`
	ExpiresAtMillis int64  `json:"expires_at_millis"`
}

type SidecarPresenceKeyRowList struct {
	exportedList[*SidecarPresenceKeyRow]
}

func NewSidecarPresenceKeyRowList() *SidecarPresenceKeyRowList {
	return &SidecarPresenceKeyRowList{
		exportedList: *newExportedList[*SidecarPresenceKeyRow](),
	}
}

// The page now. Immutable. Version rises with every change.
type SidecarPresenceKeySnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// SidecarPresenceKeyOk, SidecarPresenceKeyAdding or SidecarPresenceKeyRemoving; SidecarPresenceKeyNone where a key can
	// be made; another SidecarPresenceKey* value for why none can, or can be used; "" until it is known. A later daemon may
	// say one that this app does not know: it reads as SidecarPresenceKeyFailed
	StateId string `json:"state_id"`
	// this device's key signs until then, 0 for none
	ExpiresAtMillis int64 `json:"expires_at_millis"`
	CanAdd          bool  `json:"can_add"`
	// a key can be made, and the person is asked for a recovery code first: this is their only device and they have none.
	// The page leads to the code, and AddWithoutRecoveryCode goes on without one
	AsksRecoveryCode bool `json:"asks_recovery_code"`
	// this device's key can be removed, and so can any of Others
	CanRemove bool                       `json:"can_remove"`
	Others    *SidecarPresenceKeyRowList `json:"others"`
	// the change that is out: SidecarPresenceActAddKey or SidecarPresenceActRemoveKey, "" for none, and the key of
	// Others it removes, "" for this device's
	ChangingId  string `json:"changing_id"`
	ChangingKey string `json:"changing_key"`
	// a SidecarPresenceKeyOutcome* value, until DismissOutcome or the next change
	OutcomeId string `json:"outcome_id"`
	// a SidecarPresenceKey* value
	OutcomePresenceId string `json:"outcome_presence_id"`
}

// Where the keys stand.
type sidecarPresenceKeyStanding struct {
	stateId string
	// this device's key, "" for none
	key             string
	expiresAtMillis int64
	others          []*SidecarPresenceKeyRow
	// it is the person's only device, and they have no recovery code
	asksRecoveryCode bool
}

// Where the page reads and changes. Safe for concurrent use.
type sidecarPresenceKeyViewSource interface {
	// tells of each change until ctx ends
	follow(ctx context.Context, changed func())
	standing(ctx context.Context) (sidecarPresenceKeyStanding, error)
	// makes and registers this device's key, waiting for the person
	add(ctx context.Context) error
	// removes a key, waiting for the person
	remove(ctx context.Context, key string) error
}

type sidecarPresenceKeyViewState struct {
	read     sidecarRead
	standing sidecarPresenceKeyStanding

	changingId  string
	changingKey string

	outcomeId         string
	outcomePresenceId string
}

func (self *sidecarPresenceKeyViewState) canAdd() bool {
	return self.standing.stateId == SidecarPresenceKeyNone && self.changingId == ""
}

func (self *sidecarPresenceKeyViewState) asksRecoveryCode() bool {
	return self.canAdd() && self.standing.asksRecoveryCode
}

func (self *sidecarPresenceKeyViewState) canRemove() bool {
	return self.standing.stateId == SidecarPresenceKeyOk && self.changingId == ""
}

type SidecarPresenceKeyViewController struct {
	*sidecarView[sidecarPresenceKeyViewState]
	source sidecarPresenceKeyViewSource

	// the goroutine's own
	reads   sidecarReader[sidecarPresenceKeyViewState, sidecarPresenceKeyStanding]
	changes sidecarViewSends
}

func newSidecarPresenceKeyViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarPresenceKeyViewSource,
	settings *sidecarViewSettings,
) *SidecarPresenceKeyViewController {
	self := &SidecarPresenceKeyViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarPresenceKeyViewState{}, sidecarViewHooks[sidecarPresenceKeyViewState]{
		member: member,
		left: func(state *sidecarPresenceKeyViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			ctx, cancel := context.WithCancel(self.ctx)
			self.keep(newSub(cancel))
			source.follow(ctx, func() {
				self.do(func() { self.reads.ask(false) })
			})
			self.reads.ask(false)
		},
		forget: func(state *sidecarPresenceKeyViewState) {
			if state.read.hidden != "" {
				state.standing = sidecarPresenceKeyStanding{}
			}
		},
	})
	self.reads = sidecarReader[sidecarPresenceKeyViewState, sidecarPresenceKeyStanding]{
		view:   self.sidecarView,
		readOf: func(state *sidecarPresenceKeyViewState) *sidecarRead { return &state.read },
		read:   source.standing,
		set: func(state *sidecarPresenceKeyViewState, answer sidecarPresenceKeyStanding) bool {
			state.standing = answer
			return false
		},
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarPresenceKeyViewController) AddListener(listener SidecarPresenceKeyViewListener) Sub {
	return self.listen(listener.PresenceKeyViewChanged)
}

// Reads the page again: the person's Retry, and a return from the device's own
// settings.
func (self *SidecarPresenceKeyViewController) Refresh() {
	self.do(func() { self.reads.ask(true) })
}

// Makes this device's key and registers it, once the person confirmed that in
// the app. The device then asks them itself. Nothing while AsksRecoveryCode.
func (self *SidecarPresenceKeyViewController) Add() {
	self.add(false)
}

// Add for a person who was asked for a recovery code and goes on without one.
func (self *SidecarPresenceKeyViewController) AddWithoutRecoveryCode() {
	self.add(true)
}

func (self *SidecarPresenceKeyViewController) add(withoutCode bool) {
	self.do(func() {
		if state := self.current(); state.canAdd() && (withoutCode || !state.asksRecoveryCode()) {
			self.run(SidecarPresenceActAddKey, "", SidecarPresenceKeyOutcomeAdded, self.source.add)
		}
	})
}

// Removes the key of Others that key names, or this device's for "", once the
// person confirmed that in the app. The device then asks them itself.
func (self *SidecarPresenceKeyViewController) Remove(key string) {
	self.do(func() {
		state := self.current()
		if !state.canRemove() {
			return
		}
		named := key
		if named == "" {
			named = state.standing.key
		} else if !state.standing.hasOther(key) {
			return
		}
		self.run(SidecarPresenceActRemoveKey, key, SidecarPresenceKeyOutcomeRemoved, func(ctx context.Context) error {
			return self.source.remove(ctx, named)
		})
	})
}

func (self *sidecarPresenceKeyStanding) hasOther(key string) bool {
	for _, row := range self.others {
		if row.Key == key {
			return true
		}
	}
	return false
}

func (self *SidecarPresenceKeyViewController) run(changingId string, changingKey string, doneId string, change func(ctx context.Context) error) {
	self.change(func(state *sidecarPresenceKeyViewState) {
		state.changingId, state.changingKey = changingId, changingKey
		state.outcomeId, state.outcomePresenceId = SidecarPresenceKeyOutcomeNone, ""
	})
	sidecarViewSend(self.sidecarView, &self.changes, func(ctx context.Context) (bool, error) {
		return true, change(ctx)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarPresenceKeyViewState) {
			state.changingId, state.changingKey = "", ""
			state.outcomeId, state.outcomePresenceId = sidecarPresenceKeyOutcomeOf(doneId, err)
			if state.outcomeId == doneId || state.outcomeId == SidecarPresenceKeyOutcomeSending {
				// what is shown is what it was before: nothing is offered from it until the read
				state.standing.stateId = ""
			}
		})
		self.reads.ask(false)
	})
}

func sidecarPresenceKeyOutcomeOf(doneId string, err error) (outcomeId string, presenceId string) {
	switch {
	case err == nil:
		return doneId, ""
	case errors.Is(err, sidecar.ErrSidecarActPending):
		return SidecarPresenceKeyOutcomeSending, ""
	case errors.Is(err, errSidecarPresenceRefused):
		return SidecarPresenceKeyOutcomeNotConfirmed, sidecarPresenceIdOf(err)
	}
	return SidecarPresenceKeyOutcomeRefused, ""
}

// The outcome was seen.
func (self *SidecarPresenceKeyViewController) DismissOutcome() {
	self.do(func() {
		self.change(func(state *sidecarPresenceKeyViewState) {
			state.outcomeId, state.outcomePresenceId = SidecarPresenceKeyOutcomeNone, ""
		})
	})
}

func (self *SidecarPresenceKeyViewController) GetSnapshot() *SidecarPresenceKeySnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarPresenceKeySnapshot{
		Version:           version,
		Read:              state.read.snapshot(),
		StateId:           state.standing.stateId,
		ExpiresAtMillis:   state.standing.expiresAtMillis,
		CanAdd:            state.canAdd(),
		AsksRecoveryCode:  state.asksRecoveryCode(),
		CanRemove:         state.canRemove(),
		Others:            NewSidecarPresenceKeyRowList(),
		ChangingId:        state.changingId,
		ChangingKey:       state.changingKey,
		OutcomeId:         state.outcomeId,
		OutcomePresenceId: state.outcomePresenceId,
	}
	for _, row := range state.standing.others {
		shown := *row
		snapshot.Others.Add(&shown)
	}
	return snapshot
}

// Opens the approval keys of the member signed in to api: the app's own key, or
// where ur daemon has the Sidecar, inside the app or beside it, that computer's
// (sidecar_presence_key_remote.go). It is unavailable on a device that keeps no
// key of its own, and shows nothing once they are not signed in.
func (self *Sidecar) OpenPresenceKeyViewController(api *Api) *SidecarPresenceKeyViewController {
	member := newSidecarViewMember(self, api)
	if local, remote := self.backends(); local == nil && remote != nil {
		return newSidecarPresenceKeyViewController(self.Support().ctx(), member, &sidecarPresenceKeyRemoteSource{owner: self, member: member},
			defaultSidecarViewSettings())
	}
	source := &sidecarPresenceKeyCoreSource{owner: self, member: member}
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		source.person = signedIn.person
	}
	return newSidecarPresenceKeyViewController(self.Support().ctx(), member, source, defaultSidecarViewSettings())
}

// The keys over one Sidecar's core and its device's chip.
type sidecarPresenceKeyCoreSource struct {
	owner  *Sidecar
	member sidecarViewMember
	person sidecarViewPerson
}

// See sidecarPresenceKeyViewSource.
func (self *sidecarPresenceKeyCoreSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddEventListener(sidecarOtherDevicesHears(changed)).Close)
}

// The core and the signer, for the login the page was opened with: the core answers a device's keys to that member and
// that enrollment alone.
func (self *sidecarPresenceKeyCoreSource) keys() (*sidecar.Sidecar, *sidecarPresenceKeySigner, error) {
	local, _ := self.owner.backends()
	signer, ok := self.owner.presenceSigner.(*sidecarPresenceKeySigner)
	if local == nil || !ok {
		return nil, nil, errSidecarViewUnavailable
	}
	identity := local.Identity()
	if identity == nil || !self.member.current() {
		return nil, nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}
	}
	if _, err := local.LocalPresenceKeys(self.person.networkId, self.person.memberId, identity.Generation); err != nil {
		// no admission yet, or another member's device
		return nil, nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarViewNotReady}
	}
	return local, signer, nil
}

// See sidecarPresenceKeyViewSource.
func (self *sidecarPresenceKeyCoreSource) standing(ctx context.Context) (sidecarPresenceKeyStanding, error) {
	standing := sidecarPresenceKeyStanding{}
	local, signer, err := self.keys()
	if err != nil {
		return standing, err
	}
	registered, err := local.PresenceKeys(nil)
	if err != nil {
		return standing, err
	}
	adding, removing, err := local.PendingPresenceKeyIds()
	if err != nil {
		return standing, err
	}
	stateId, keyId := signer.standing()
	standing.stateId = stateId
	names := map[sidecar.Id]string{}
	if approvals := self.owner.GetApprovals(); approvals != nil {
		names = approvals.deviceNames(ctx)
	}
	hexIds := func(keyIds [][]byte) map[string]bool {
		keys := map[string]bool{}
		for _, keyId := range keyIds {
			keys[hex.EncodeToString(keyId)] = true
		}
		return keys
	}
	addingKeys, removingKeys := hexIds(adding), hexIds(removing)
	ownId := local.Identity().SidecarId
	for _, key := range registered {
		row := &SidecarPresenceKeyRow{
			Key: hex.EncodeToString(key.KeyId), DeviceId: key.RegisteringSidecarId.String(),
			DeviceName: names[key.RegisteringSidecarId], ExpiresAtMillis: key.NotAfter.UnixMilli(),
		}
		switch {
		case key.RegisteringSidecarId != ownId:
			if !removingKeys[row.Key] {
				standing.others = append(standing.others, row)
			}
		case stateId == SidecarPresenceKeyOk && row.Key == hex.EncodeToString(keyId):
			standing.key, standing.expiresAtMillis = row.Key, row.ExpiresAtMillis
		case stateId == SidecarPresenceKeyLost && removingKeys[row.Key]:
			standing.stateId = SidecarPresenceKeyRemoving
		}
	}
	if standing.stateId == SidecarPresenceKeyNone {
		if 0 < len(addingKeys) {
			standing.stateId = SidecarPresenceKeyAdding
		} else if readyId := signer.keys.ready(); readyId != SidecarPresenceKeyOk {
			standing.stateId = readyId
		}
	}
	standing.asksRecoveryCode = standing.stateId == SidecarPresenceKeyNone && local.AsksRecoveryCodeFirst()
	return standing, nil
}

// The chip as the core's authenticator for actId, while the same person is signed in.
func (self *sidecarPresenceKeyCoreSource) provider(signer *sidecarPresenceKeySigner, actId string) *sidecarPresenceKeyProvider {
	provider := signer.provider(sidecarPresenceAct{id: actId})
	provider.current = func() bool {
		_, _, err := self.keys()
		return err == nil
	}
	return provider
}

// See sidecarPresenceKeyViewSource. The core asks the key that countersigns by the signer's own way, which reads this
// device's keys again at that moment.
func (self *sidecarPresenceKeyCoreSource) add(ctx context.Context) error {
	local, signer, err := self.keys()
	if err != nil {
		return err
	}
	_, err = local.RegisterPresenceKey(ctx, self.provider(signer, SidecarPresenceActAddKey), sidecar.SidecarActConfirmed,
		sidecarActCheckOf(signer, SidecarPresenceActAddKey, ""))
	return err
}

// See sidecarPresenceKeyViewSource.
func (self *sidecarPresenceKeyCoreSource) remove(ctx context.Context, key string) error {
	local, signer, err := self.keys()
	if err != nil {
		return err
	}
	keyId, err := hex.DecodeString(key)
	if err != nil || len(keyId) == 0 {
		return sidecar.ErrSidecarApprovalUnknown
	}
	return local.RemovePresenceKey(ctx, keyId, self.provider(signer, SidecarPresenceActRemoveKey), sidecar.SidecarActConfirmed,
		sidecarActCheckOf(signer, SidecarPresenceActRemoveKey, ""))
}
