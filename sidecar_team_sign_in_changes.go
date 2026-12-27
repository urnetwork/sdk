//go:build !ios_extension

package sdk

// sidecar_team_sign_in_changes.go -- what is changed on the page of a Team's own
// sign-in (TM8) once a provider is connected: a new client secret, its removal,
// whether everyone must sign in through it, and letting back in the people a
// removed provider left outside. One change is open at a time, each is confirmed,
// and a client secret is cleared once it was sent.
//
// A removal never lets anybody back in by itself: whom it leaves outside stays in
// the page's list (SidecarTeamSignInSnapshot.Late) until an Owner or Admin lets
// them in, with names and dates in front of them.

import (
	"context"
	"slices"
)

// What is changed (SidecarTeamSignInChange.ActId).
const (
	SidecarTeamSignInRenew      = "renew"
	SidecarTeamSignInRemove     = "remove"
	SidecarTeamSignInRequire    = "require"
	SidecarTeamSignInNotRequire = "not_require"
	SidecarTeamSignInReadmit    = "readmit"
)

// Somebody whose access ended with a provider that the Team removed since.
type SidecarTeamLatePerson struct {
	MemberId string `json:"member_id"`
	Email    string `json:"email"`
	// a SidecarTeamRole* value
	RoleId string `json:"role_id"`
	// when their access ended
	EndMillis int64 `json:"end_millis"`
	Chosen    bool  `json:"chosen"`
	// why the person can't let them in, "" where they can
	ReasonId string `json:"reason_id"`
}

type SidecarTeamLatePersonList struct {
	exportedList[*SidecarTeamLatePerson]
}

// What the removal of a provider makes of somebody's access (SidecarTeamProviderPerson.AccessId).
const (
	// no deadline ends it any more
	SidecarTeamProviderAccessOpen = "open"
	// it ends at their deadline, unless they sign in through the Team's next provider
	SidecarTeamProviderAccessBounded = "bounded"
	// their deadline is over, and they stay out
	SidecarTeamProviderAccessOver = "over"
)

// Somebody whose access the removal of a provider bears on.
type SidecarTeamProviderPerson struct {
	MemberId string `json:"member_id"`
	// "" where the server gave none
	Email string `json:"email"`
	// a SidecarTeamRole* value
	RoleId string `json:"role_id"`
	// a SidecarTeamProviderAccess* value
	AccessId string `json:"access_id"`
	// their deadline before the removal, 0 for none
	EndMillis int64 `json:"end_millis"`
}

type SidecarTeamProviderPersonList struct {
	exportedList[*SidecarTeamProviderPerson]
}

// What the removal of a provider does: worked out for the person to read before
// their yes, and once it is done what it did.
type SidecarTeamProviderRemoval struct {
	// everybody of each access
	OpenCount    int64 `json:"open_count"`
	BoundedCount int64 `json:"bounded_count"`
	OverCount    int64 `json:"over_count"`
	// the first of them by name, the open first, and whether there are more
	People   *SidecarTeamProviderPersonList `json:"people"`
	HasMore  bool                           `json:"has_more"`
	EndsSync bool                           `json:"ends_sync"`
}

// The change that is open.
type SidecarTeamSignInChange struct {
	Id int64 `json:"id"`
	// a SidecarTeamSignIn* value
	ActId string `json:"act_id"`
	// SidecarTeamStepConfirm, and on; a removal is SidecarTeamStepChecking first, until its
	// Removal is read, and SidecarTeamStepFailed where it could not be
	StateId string `json:"state_id"`
	// renew and remove: which provider
	ProviderId string `json:"provider_id"`
	Issuer     string `json:"issuer"`
	// renew alone, and whether one was typed. Once this is false the app clears
	// its field
	NeedsSecret bool `json:"needs_secret"`
	HasSecret   bool `json:"has_secret"`
	// remove: it is the Team's only provider, so nobody has to sign in through it
	// from then on
	EndsRequired bool `json:"ends_required"`
	// remove, once it is worked out
	Removal *SidecarTeamProviderRemoval `json:"removal"`
	// readmit: whom, and once it is done how many of them were let in
	People     *SidecarTeamLatePersonList `json:"people"`
	LetInCount int64                      `json:"let_in_count"`

	CanSend      bool   `json:"can_send"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The change in a state. Immutable but for its secret, which is cleared.
type sidecarTeamSignInChange struct {
	id   int64
	act  string
	step string

	providerId   string
	issuer       string
	endsRequired bool
	removal      *SidecarTeamProviderRemoval
	secret       *sidecarTeamSecret
	// of the secret, 0 for none
	secretByteCount int
	people          []SidecarTeamLatePerson
	letInCount      int

	target sidecarTeamTarget
	err    *sidecarTeamError
}

// The change with its secret cleared.
func (self *sidecarTeamSignInChange) withoutSecret() *sidecarTeamSignInChange {
	if self.secret == nil {
		return self
	}
	self.secret.clear()
	next := *self
	next.secret, next.secretByteCount = nil, 0
	return &next
}

// The change with secret in place of the one typed before. What was refused is
// asked again with it; what may have been done is not.
func (self *sidecarTeamSignInChange) withSecret(clientSecret string) *sidecarTeamSignInChange {
	if self.act != SidecarTeamSignInRenew || !self.open() {
		return self
	}
	next := *self.withoutSecret()
	next.step, next.err = SidecarTeamStepConfirm, nil
	if clientSecret != "" {
		next.secret, next.secretByteCount = newSidecarTeamSecret([]byte(clientSecret)), len(clientSecret)
	}
	return &next
}

// Whether the person can still confirm it.
func (self *sidecarTeamSignInChange) open() bool {
	return self.step == SidecarTeamStepConfirm || self.step == SidecarTeamStepFailed && self.act == SidecarTeamSignInRenew &&
		self.err != nil && self.err.code != SidecarTeamErrorUnknown
}

// Whether it is whole, so that a press sends it.
func (self *sidecarTeamSignInChange) whole(settings *sidecarTeamSignInSettings) bool {
	return self.open() && (self.act != SidecarTeamSignInRenew || 0 < self.secretByteCount && self.secretByteCount <= settings.SecretByteCount)
}

// The change as it is sent.
func (self *sidecarTeamSignInChange) sending() *sidecarTeamSignInChange {
	next := *self
	next.step, next.err = SidecarTeamStepSending, nil
	return &next
}

// The change once its answer is there.
func (self *sidecarTeamSignInChange) sent(did sidecarTeamSignInDid, err error) *sidecarTeamSignInChange {
	next := *self.withoutSecret()
	next.step, next.letInCount, next.err = SidecarTeamStepDone, did.letInCount, sidecarTeamErrorOf(err)
	if err != nil {
		next.step = SidecarTeamStepFailed
	} else if did.removal != nil {
		next.removal = did.removal
	}
	return &next
}

// A removal once what it does was read, or could not be.
func (self *sidecarTeamSignInChange) planned(removal *SidecarTeamProviderRemoval, err error) *sidecarTeamSignInChange {
	next := *self
	next.step, next.removal, next.err = SidecarTeamStepConfirm, removal, sidecarTeamErrorOf(err)
	if err != nil {
		next.step, next.removal = SidecarTeamStepFailed, nil
	}
	return &next
}

// notNow is why nothing of the kind can be sent now, "" for nothing.
func (self *sidecarTeamSignInChange) snapshot(settings *sidecarTeamSignInSettings, notNow string) *SidecarTeamSignInChange {
	change := &SidecarTeamSignInChange{
		Id: self.id, ActId: self.act, StateId: self.step, ProviderId: self.providerId, Issuer: self.issuer,
		NeedsSecret: self.act == SidecarTeamSignInRenew, HasSecret: 0 < self.secretByteCount, EndsRequired: self.endsRequired,
		Removal: self.removal,
		People:  sidecarTeamLatePersonListOf(self.people), LetInCount: int64(self.letInCount), CanSend: notNow == "" && self.whole(settings),
	}
	change.ErrorId, change.ErrorMessage = self.err.snapshot()
	return change
}

func sidecarTeamLatePersonListOf(people []SidecarTeamLatePerson) *SidecarTeamLatePersonList {
	list := &SidecarTeamLatePersonList{}
	for i := range people {
		person := people[i]
		list.Add(&person)
	}
	return list
}

// Makes a change of a Team's sign-in with its source.
type sidecarTeamSignInChanger interface {
	renewSecret(ctx context.Context, providerId string, secret *sidecarTeamSecret) error
	// what removeProvider would do; it changes nothing
	planProviderRemoval(ctx context.Context, providerId string) (*SidecarTeamProviderRemoval, error)
	removeProvider(ctx context.Context, providerId string) (*SidecarTeamProviderRemoval, error)
	setRequired(ctx context.Context, required bool) error
	// how many people it let in
	readmit(ctx context.Context, memberIds []string) (int, error)
}

// What a change did.
type sidecarTeamSignInDid struct {
	letInCount int
	removal    *SidecarTeamProviderRemoval
}

func (self *sidecarTeamSignInChange) send(ctx context.Context, changer sidecarTeamSignInChanger) (did sidecarTeamSignInDid, err error) {
	switch self.act {
	case SidecarTeamSignInRenew:
		// sent or not, it is not kept
		defer self.secret.clear()
		return did, changer.renewSecret(ctx, self.providerId, self.secret)
	case SidecarTeamSignInRemove:
		did.removal, err = changer.removeProvider(ctx, self.providerId)
		return did, err
	case SidecarTeamSignInRequire, SidecarTeamSignInNotRequire:
		return did, changer.setRequired(ctx, self.act == SidecarTeamSignInRequire)
	case SidecarTeamSignInReadmit:
		memberIds := []string{}
		for i := range self.people {
			memberIds = append(memberIds, self.people[i].MemberId)
		}
		did.letInCount, err = changer.readmit(ctx, memberIds)
		return did, err
	}
	return did, &sidecarTeamError{code: SidecarTeamErrorFailed}
}

// Whether role lets somebody of lateRole in again: whom it could invite, as the
// server decides (server NetworkMemberAccess.InvitesAs).
func sidecarTeamRoleLetsIn(role string, lateRole string) bool {
	switch role {
	case SidecarTeamRoleOwner:
		return true
	case SidecarTeamRoleAdmin:
		return lateRole != SidecarTeamRoleOwner && lateRole != SidecarTeamRoleBillingAdmin
	}
	return false
}

// The people outside as the page has them: who is chosen, and whom the person
// can't let in.
func (self *sidecarTeamSignInState) latePeople() []SidecarTeamLatePerson {
	if self.facts == nil || self.facts.refused != nil || !self.facts.standing.sees(sidecarTeamActReadmit) {
		return nil
	}
	people := slices.Clone(self.facts.signInFacts.late)
	for i := range people {
		person := &people[i]
		if !sidecarTeamRoleLetsIn(self.facts.standing.role, person.RoleId) {
			person.ReasonId = SidecarTeamNotRole
		}
		person.Chosen = person.ReasonId == "" && self.chosen[person.MemberId]
	}
	return people
}

// Why nobody can be let in now, "" where the person can.
func (self *sidecarTeamSignInState) notReadmittable() string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	return self.facts.standing.not(sidecarTeamActReadmit)
}

// What the change takes of the person's role.
func (self *sidecarTeamSignInChange) needs() sidecarTeamAct {
	if self.act == SidecarTeamSignInReadmit {
		return sidecarTeamActReadmit
	}
	return sidecarTeamActManageSignIn
}

// Why the change's kind can't be made now, "" where it can.
func (self *sidecarTeamSignInState) notChangeableBy(act string) string {
	if act == SidecarTeamSignInReadmit {
		return self.notReadmittable()
	}
	return self.notChangeable()
}

// Opens change in place of one that is not being sent.
func (self *SidecarTeamSignInViewController) openChange(act string, fill func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool) {
	self.do(func() {
		state := self.current()
		if reason := state.notChangeableBy(act); reason != "" && reason != SidecarTeamNotOffline || state.change != nil && state.change.step == SidecarTeamStepSending {
			return
		}
		change := &sidecarTeamSignInChange{act: act, step: SidecarTeamStepConfirm, target: state.facts.target()}
		if !fill(state, change) {
			return
		}
		self.nextId += 1
		change.id = self.nextId
		if act == SidecarTeamSignInRemove {
			change.step = SidecarTeamStepChecking
		}
		self.setChange(change)
		if act == SidecarTeamSignInRemove {
			self.planRemoval(change)
		}
	})
}

// Reads what the removal does, and only then asks for the person's yes.
func (self *SidecarTeamSignInViewController) planRemoval(checking *sidecarTeamSignInChange) {
	sidecarViewAsk(self.sidecarView, &self.planAsks, func(ctx context.Context) (*SidecarTeamProviderRemoval, error) {
		return self.source.planProviderRemoval(ctx, checking.providerId)
	}, func(removal *SidecarTeamProviderRemoval, err error) {
		if change := self.current().change; change != nil && change.id == checking.id && change.step == SidecarTeamStepChecking {
			self.setChange(checking.planned(removal, err))
		}
	})
}

// Puts change in the place of the one shown, whose secret is cleared unless it is
// change's.
func (self *SidecarTeamSignInViewController) setChange(change *sidecarTeamSignInChange) {
	self.change(func(state *sidecarTeamSignInState) {
		if state.change != nil && (change == nil || change.secret != state.change.secret) {
			state.change.withoutSecret()
		}
		state.change = change
	})
}

// Names the connected provider of the id.
func (self *sidecarTeamSignInChange) names(state *sidecarTeamSignInState, providerId string) *SidecarTeamProviderRow {
	providers := state.facts.signInFacts.providers
	for i := range providers {
		if providers[i].Id == providerId {
			self.providerId, self.issuer = providerId, providers[i].Issuer
			return &providers[i]
		}
	}
	return nil
}

// Asks for a new client secret of a provider that has one.
func (self *SidecarTeamSignInViewController) OpenRenew(providerId string) {
	self.openChange(SidecarTeamSignInRenew, func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool {
		provider := change.names(state, providerId)
		return provider != nil && provider.CanRenew
	})
}

// Works out what the removal of a provider does, then asks whether to remove it.
func (self *SidecarTeamSignInViewController) OpenRemove(providerId string) {
	self.openChange(SidecarTeamSignInRemove, func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool {
		facts := &state.facts.signInFacts
		change.endsRequired = len(facts.providers) == 1 && !facts.more && facts.required
		return change.names(state, providerId) != nil
	})
}

// Asks whether everyone must sign in through the provider from now on, or no
// longer.
func (self *SidecarTeamSignInViewController) OpenRequire(required bool) {
	act := SidecarTeamSignInNotRequire
	if required {
		act = SidecarTeamSignInRequire
	}
	self.openChange(act, func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool {
		facts := &state.facts.signInFacts
		return facts.requiredKnown && facts.required != required && (!required || 0 < len(facts.providers))
	})
}

// Chooses somebody outside to be let in, or no longer.
func (self *SidecarTeamSignInViewController) ChooseLate(memberId string, chosen bool) {
	self.do(func() {
		self.change(func(state *sidecarTeamSignInState) {
			next := map[string]bool{}
			for id := range state.chosen {
				next[id] = true
			}
			delete(next, memberId)
			if chosen {
				next[memberId] = true
			}
			state.chosen = next
		})
	})
}

func (self *SidecarTeamSignInViewController) openReadmit(all bool) {
	self.openChange(SidecarTeamSignInReadmit, func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool {
		for _, person := range state.latePeople() {
			if person.ReasonId == "" && (all || person.Chosen) {
				change.people = append(change.people, person)
			}
		}
		return 0 < len(change.people)
	})
}

// Asks whether to let in the people chosen.
func (self *SidecarTeamSignInViewController) OpenReadmitChosen() {
	self.openReadmit(false)
}

// Asks whether to let in everybody listed whom the person can let in. Where the
// page has more than it lists (HasMoreLate) those stay outside, and are listed
// after.
func (self *SidecarTeamSignInViewController) OpenReadmitAll() {
	self.openReadmit(true)
}

// The new client secret as it is typed. It is cleared once it was sent, and when
// the change or the screen closes.
func (self *SidecarTeamSignInViewController) SetNewSecret(id int64, clientSecret string) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id {
			self.setChange(change.withSecret(clientSecret))
		}
	})
}

// Closes the change, unless it is being sent.
func (self *SidecarTeamSignInViewController) CloseChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step != SidecarTeamStepSending {
			self.setChange(nil)
		}
	})
}

// Makes the change, once.
func (self *SidecarTeamSignInViewController) ConfirmChange(id int64) {
	self.do(func() {
		state := self.current()
		change := state.change
		if change == nil || change.id != id || !change.whole(self.settings) || state.notChangeableBy(change.act) != "" || change.target != state.facts.target() {
			return
		}
		sending := change.sending()
		self.setChange(sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (sidecarTeamSignInDid, error) {
			return sending.send(ctx, self.source)
		}, func(did sidecarTeamSignInDid, err error) {
			sent := sending.sent(did, err)
			self.change(func(state *sidecarTeamSignInState) {
				if sent.act == SidecarTeamSignInReadmit && err == nil {
					state.chosen = nil
				}
				state.change = sent
			})
			self.source.refresh()
		})
	})
}
