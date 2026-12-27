//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_join_view_controller.go -- joining a Team with an invitation
// (DESIGN-UI.md's TM2 and A4): the sign-in it joins with, whether what the person
// gave is an invitation, the one call that joins, and the Team's sign-in to go
// there with.
//
//   - It opens from the Api, since an invited person's own network may have no
//     Sidecar, and a page has none.
//   - The server takes an invitation from the person whose verified address it was
//     made for. The page therefore shows that sign-in before the person joins.
//   - The page shows what the invitation is for before the person joins: the Team,
//     the role, who invites and until when (sidecar_team_join_invitation.go). Join
//     is offered only then.
//   - An invitation is a secret, and stays the app's: SetInvite says whether it is
//     one, reads what it is for and keeps nothing of it, and Join is given it
//     again. No snapshot has it.
//   - The answer of a join can be lost. The person can press Join again, since an
//     invitation makes one membership.
//   - The Team's sign-in is given once, in the snapshot, and is cleared as the page
//     closes.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"strings"
	"time"
)

// Why the person cannot join with this sign-in
// (SidecarTeamJoinSnapshot.SignInReasonId).
const (
	// it has no address, as one made with a wallet or a recovery phrase, and an
	// invitation is for an address
	SidecarTeamJoinNoAddress = "no_address"
)

// The invitation is into the Team that this device is signed in to
// (SidecarTeamJoinSnapshot.ErrorId): there is nowhere to go.
const SidecarTeamErrorInviteHere = "invite_here"

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamJoinViewListener interface {
	TeamJoinChanged()
}

// Going to the Team that the person joined.
type SidecarTeamJoinOpening struct {
	// a SidecarTeamStep* value
	StateId string `json:"state_id"`
	// once done: the Team's sign-in, given here alone
	ByJwt        string `json:"by_jwt"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The page as it is now.
type SidecarTeamJoinSnapshot struct {
	Version int64 `json:"version"`
	// of the sign-in
	Read *SidecarReadState `json:"read"`
	// the addresses the person signs in with, and their network
	Addresses   *StringList `json:"addresses"`
	NetworkName string      `json:"network_name"`
	// a SidecarTeamJoin* value, "" for a sign-in that can join
	SignInReasonId string `json:"sign_in_reason_id"`

	// what the person gave is an invitation
	HasInvite bool `json:"has_invite"`
	// SidecarTeamFieldInvalid for text that is none, else ""
	InviteErrorId string `json:"invite_error_id"`
	// what it is for, nil until there is one
	Invitation *SidecarTeamInvitation `json:"invitation"`
	CanJoin    bool                   `json:"can_join"`

	// SidecarTeamStepEdit, SidecarTeamStepSending, SidecarTeamStepDone or
	// SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// a SidecarTeamErrorInvite* value, or any SidecarTeamError* one
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	// how long to wait, for SidecarTeamErrorLimited
	RetryAfterSeconds int64 `json:"retry_after_seconds"`

	// once done: the role the invitation has, which the device that approves this
	// one gives. "" for a person who was in the Team before, who can open it as well
	RoleId    string `json:"role_id"`
	WasMember bool   `json:"was_member"`
	// once done: this device could not keep the invitation, and needs it to be let in.
	// The person joins again with the same one, or gives it once more in the Team
	NotKept bool `json:"not_kept"`
	// once done: every seat of the Team is taken, and the person has access only when
	// one is free or added
	WaitingForSeat bool `json:"waiting_for_seat"`
	// going to the Team, nil until it is asked for
	Opening *SidecarTeamJoinOpening `json:"opening"`
}

// The person's own sign-in.
type sidecarTeamJoinSignIn struct {
	addresses   []string
	networkName string
}

// The membership an invitation made.
type sidecarTeamJoined struct {
	networkId      string
	role           string
	waitingForSeat bool
	// the person was in it before
	wasMember bool
	// this device could not keep the invitation
	notKept bool
}

// What keeps an invitation on this device, for a source that can.
type sidecarTeamJoinKeeper interface {
	// Keeps the invitation, whole, that the person joined the Team of networkId with.
	// Whether it did.
	keep(ctx context.Context, networkId string, invite string) bool
}

// Where the calls go. Safe for concurrent use.
type sidecarTeamJoinSource interface {
	signIn(ctx context.Context) (*sidecarTeamJoinSignIn, error)
	// What an invitation is for, by the invitation alone.
	invitation(ctx context.Context, inviteBearer string) (*sidecarTeamInvitation, error)
	// Joins the Team of the invitation, once. A refusal of somebody who is in it
	// comes with the Team.
	join(ctx context.Context, inviteBearer string) (*sidecarTeamJoined, error)
	// The network of the person's sign-in, "" where it names none.
	networkId() string
	// The person's sign-in for a Team of theirs.
	open(ctx context.Context, networkId string) (byJwt *sidecarTeamSecret, err error)
}

type sidecarTeamJoinOpening struct {
	step  string
	byJwt *sidecarTeamSecret
	err   *sidecarTeamError
}

type sidecarTeamJoinState struct {
	read   sidecarRead
	signIn *sidecarTeamJoinSignIn

	hasInvite    bool
	inviteFailed bool
	invitation   *sidecarTeamInvitation
	step         string
	err          *sidecarTeamError
	joined       *sidecarTeamJoined
	opening      *sidecarTeamJoinOpening
}

// The controller. Safe for concurrent use.
type SidecarTeamJoinViewController struct {
	*sidecarView[sidecarTeamJoinState]
	source sidecarTeamJoinSource

	// the goroutine's own
	reader *sidecarReader[sidecarTeamJoinState, *sidecarTeamJoinSignIn]
	sends  sidecarViewSends
	// of the invitation: the digest of the one that was read last
	invitations      sidecarViewAsks
	invitationSha256 [sha256.Size]byte
}

// Joining a Team as the person signed in to this Api. Close it with the page.
func (self *Api) OpenSidecarTeamJoinViewController() *SidecarTeamJoinViewController {
	return newSidecarTeamJoinViewController(self.ctx, &sidecarTeamJoinApiSource{api: self}, newSidecarAccountRowsMember(self))
}

func newSidecarTeamJoinViewController(ctx context.Context, source sidecarTeamJoinSource, member sidecarViewMember) *SidecarTeamJoinViewController {
	self := &SidecarTeamJoinViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamJoinState{step: SidecarTeamStepEdit}, sidecarViewHooks[sidecarTeamJoinState]{
		member: member,
		left: func(state *sidecarTeamJoinState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			self.reader.ask(false)
		},
		forget: func(state *sidecarTeamJoinState) {
			if state.opening != nil && state.opening.byJwt != nil {
				state.opening.byJwt.clear()
				state.opening = nil
			}
			if state.invitation != nil && state.invitation.stateId == SidecarTeamInvitationReading {
				// the read ended with the page, and nothing here has the invitation
				state.invitation = &sidecarTeamInvitation{stateId: SidecarTeamInvitationFailed, err: &sidecarTeamError{code: SidecarTeamErrorFailed}}
			}
			if state.read.hidden != "" {
				state.signIn, state.invitation = nil, nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarTeamJoinState, *sidecarTeamJoinSignIn]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamJoinState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamJoinSignIn, error) {
			signIn, err := source.signIn(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, false)
			}
			return signIn, nil
		},
		set: func(state *sidecarTeamJoinState, signIn *sidecarTeamJoinSignIn) bool {
			state.signIn = signIn
			return false
		},
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamJoinViewController) AddListener(listener SidecarTeamJoinViewListener) Sub {
	return self.listen(listener.TeamJoinChanged)
}

// Reads the sign-in again, as the person asked.
func (self *SidecarTeamJoinViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
	})
}

func (self *sidecarTeamJoinState) editable() bool {
	return self.step == SidecarTeamStepEdit || self.step == SidecarTeamStepFailed
}

// What the person typed, pasted or opened: an invitation, its link, or a message
// that has either.
func (self *SidecarTeamJoinViewController) SetInvite(text string) {
	invite := sidecarTeamInviteOf(text)
	hasInvite := invite != ""
	empty := strings.TrimSpace(text) == ""
	self.do(func() {
		if !self.current().editable() {
			return
		}
		self.change(func(state *sidecarTeamJoinState) {
			state.hasInvite, state.inviteFailed = hasInvite, !hasInvite && !empty
			state.step, state.err = SidecarTeamStepEdit, nil
		})
		self.readInvitation(invite)
	})
}

// Why the sign-in cannot join, "" where it can or is not known.
func (self *sidecarTeamJoinState) signInReason() string {
	if self.signIn != nil && len(self.signIn.addresses) == 0 {
		return SidecarTeamJoinNoAddress
	}
	return ""
}

func (self *sidecarTeamJoinState) canJoin() bool {
	return self.editable() && self.hasInvite && self.invitation.ready() && self.signIn != nil && self.signInReason() == ""
}

// Joins with the invitation in text, which SetInvite was given. Another one joins
// nothing: the Team that the page shows is the one joined.
func (self *SidecarTeamJoinViewController) Join(text string) {
	invited := sidecarTeamInviteOf(text)
	digest := sha256.Sum256([]byte(invited))
	bearer := newSidecarTeamSecret([]byte(invited))
	// with the part that only this device may have, for one that keeps it
	invite := newSidecarTeamSecret([]byte(cmp.Or(sidecarTeamWholeInviteOf(text), invited)))
	self.do(func() {
		if bearer == nil || digest != self.invitationSha256 || !self.current().canJoin() {
			bearer.clear()
			invite.clear()
			return
		}
		self.change(func(state *sidecarTeamJoinState) {
			state.step, state.err = SidecarTeamStepSending, nil
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarTeamJoined, error) {
			return self.joinWith(ctx, bearer, invite)
		}, func(joined *sidecarTeamJoined, err error) {
			bearer.clear()
			invite.clear()
			self.change(func(state *sidecarTeamJoinState) {
				state.step, state.joined = SidecarTeamStepDone, joined
				if err != nil || joined == nil {
					state.step, state.joined, state.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
					if state.err == nil {
						state.err = &sidecarTeamError{code: SidecarTeamErrorUnknown}
					}
				}
			})
		})
	})
}

// Joins with bearer, and keeps invite for this device's own way in. Somebody who is
// in the Team can open it all the same, unless this device is signed in to it.
func (self *SidecarTeamJoinViewController) joinWith(ctx context.Context, bearer *sidecarTeamSecret, invite *sidecarTeamSecret) (*sidecarTeamJoined, error) {
	joined, err := self.source.join(ctx, bearer.text())
	if joined == nil {
		return nil, err
	}
	if joined.networkId == self.source.networkId() {
		return nil, &sidecarTeamError{code: SidecarTeamErrorInviteHere}
	}
	if keeper, ok := self.source.(sidecarTeamJoinKeeper); ok {
		joined.notKept = !keeper.keep(ctx, joined.networkId, invite.text())
	}
	return joined, nil
}

// Asks for the sign-in of the Team that the person joined, to go there.
func (self *SidecarTeamJoinViewController) OpenTeam() {
	self.do(func() {
		state := self.current()
		if state.joined == nil || state.opening != nil && state.opening.step != SidecarTeamStepFailed {
			return
		}
		networkId := state.joined.networkId
		asked := &sidecarTeamJoinOpening{step: SidecarTeamStepSending}
		self.setOpening(asked)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarTeamSecret, error) {
			return self.source.open(ctx, networkId)
		}, func(byJwt *sidecarTeamSecret, err error) {
			if self.current().opening != asked {
				// it is another person's page now
				byJwt.clear()
				return
			}
			next := &sidecarTeamJoinOpening{step: SidecarTeamStepDone, byJwt: byJwt}
			if err != nil || byJwt == nil {
				next = &sidecarTeamJoinOpening{step: SidecarTeamStepFailed, err: sidecarTeamErrorOf(err)}
				if next.err == nil {
					next.err = &sidecarTeamError{code: SidecarTeamErrorFailed}
				}
			}
			self.setOpening(next)
		})
	})
}

// The person stays in the network they are signed in to, as when they cancel what
// signing out of it asks. The Team's sign-in is forgotten, and they can open it again.
func (self *SidecarTeamJoinViewController) StayHere() {
	self.do(func() {
		if opening := self.current().opening; opening != nil {
			if opening.byJwt != nil {
				opening.byJwt.clear()
			}
			self.setOpening(nil)
		}
	})
}

func (self *SidecarTeamJoinViewController) setOpening(opening *sidecarTeamJoinOpening) {
	self.change(func(state *sidecarTeamJoinState) {
		state.opening = opening
	})
}

// The snapshot now. The page has no list, so it is always whole.
func (self *SidecarTeamJoinViewController) GetSnapshot() *SidecarTeamJoinSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTeamJoinSnapshot{
		Version:        version,
		Read:           state.read.snapshot(),
		Addresses:      NewStringList(),
		SignInReasonId: state.signInReason(),
		HasInvite:      state.hasInvite,
		CanJoin:        state.canJoin(),
		StateId:        state.step,
	}
	snapshot.Invitation = state.invitation.snapshot()
	if state.inviteFailed {
		snapshot.InviteErrorId = SidecarTeamFieldInvalid
	}
	if state.signIn != nil {
		snapshot.Addresses.addAll(state.signIn.addresses...)
		snapshot.NetworkName = state.signIn.networkName
	}
	snapshot.ErrorId, snapshot.ErrorMessage = state.err.snapshot()
	if state.err != nil {
		snapshot.RetryAfterSeconds = (state.err.retryAfterMillis + 999) / 1000
	}
	if state.joined != nil {
		snapshot.RoleId, snapshot.WaitingForSeat = state.joined.role, state.joined.waitingForSeat
		snapshot.WasMember, snapshot.NotKept = state.joined.wasMember, state.joined.notKept
	}
	if opening := state.opening; opening != nil {
		snapshot.Opening = &SidecarTeamJoinOpening{StateId: opening.step, ByJwt: opening.byJwt.text()}
		snapshot.Opening.ErrorId, snapshot.Opening.ErrorMessage = opening.err.snapshot()
	}
	return snapshot
}
