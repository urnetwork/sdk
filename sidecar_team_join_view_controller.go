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
//   - An invitation is a secret, and stays the app's: SetInvite says whether it is
//     one and keeps nothing of it, and Join is given it again. No snapshot has it.
//   - The answer of a join can be lost. The person can press Join again, since an
//     invitation makes one membership.
//   - The Team's sign-in is given once, in the snapshot, and is cleared as the page
//     closes.

import (
	"context"
	"encoding/base32"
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
	CanJoin       bool   `json:"can_join"`

	// SidecarTeamStepEdit, SidecarTeamStepSending, SidecarTeamStepDone or
	// SidecarTeamStepFailed
	StateId      string `json:"state_id"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	// how long to wait, for SidecarTeamErrorLimited
	RetryAfterSeconds int64 `json:"retry_after_seconds"`

	// once done: the role the invitation has, which the device that approves this
	// one gives
	RoleId string `json:"role_id"`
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
}

// Where the calls go. Safe for concurrent use.
type sidecarTeamJoinSource interface {
	signIn(ctx context.Context) (*sidecarTeamJoinSignIn, error)
	// Joins the Team of the invitation, once.
	join(ctx context.Context, inviteBearer string) (*sidecarTeamJoined, error)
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
			if state.read.hidden != "" {
				state.signIn = nil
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
	hasInvite := sidecarTeamInviteOf(text) != ""
	empty := strings.TrimSpace(text) == ""
	self.do(func() {
		if !self.current().editable() {
			return
		}
		self.change(func(state *sidecarTeamJoinState) {
			state.hasInvite, state.inviteFailed = hasInvite, !hasInvite && !empty
			state.step, state.err = SidecarTeamStepEdit, nil
		})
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
	return self.editable() && self.hasInvite && self.signIn != nil && self.signInReason() == ""
}

// Joins with the invitation in text, which SetInvite was given.
func (self *SidecarTeamJoinViewController) Join(text string) {
	bearer := newSidecarTeamSecret([]byte(sidecarTeamInviteOf(text)))
	self.do(func() {
		if bearer == nil || !self.current().canJoin() {
			bearer.clear()
			return
		}
		self.change(func(state *sidecarTeamJoinState) {
			state.step, state.err = SidecarTeamStepSending, nil
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarTeamJoined, error) {
			return self.source.join(ctx, bearer.text())
		}, func(joined *sidecarTeamJoined, err error) {
			bearer.clear()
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
	}
	if opening := state.opening; opening != nil {
		snapshot.Opening = &SidecarTeamJoinOpening{StateId: opening.step, ByJwt: opening.byJwt.text()}
		snapshot.Opening.ErrorId, snapshot.Opening.ErrorMessage = opening.err.snapshot()
	}
	return snapshot
}

// An invitation's form, which sidecar's config_invite.go describes. The bearer is
// before a "#" and all that the server is given: what follows is for the
// invited device alone.
const (
	sidecarTeamInvitePrefix          = "ur-invite-"
	sidecarTeamInviteIdByteCount     = 16
	sidecarTeamInviteSecretByteCount = 32
	// more than any message that has an invitation
	sidecarTeamInviteTextByteCount = 16 * 1024
)

var sidecarTeamInviteEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// The bearer of the invitation in text, "" for text that has none.
func sidecarTeamInviteOf(text string) string {
	i := strings.Index(text, sidecarTeamInvitePrefix)
	if i < 0 || sidecarTeamInviteTextByteCount < len(text) {
		return ""
	}
	rest := text[i+len(sidecarTeamInvitePrefix):]
	if end := strings.IndexFunc(rest, func(r rune) bool { return !('a' <= r && r <= 'z' || '2' <= r && r <= '7' || r == '-') }); 0 <= end {
		rest = rest[:end]
	}
	idText, secretText, _ := strings.Cut(rest, "-")
	if !sidecarTeamInvitePart(idText, sidecarTeamInviteIdByteCount) || !sidecarTeamInvitePart(secretText, sidecarTeamInviteSecretByteCount) {
		return ""
	}
	return sidecarTeamInvitePrefix + idText + "-" + secretText
}

// Whether text is byteCount bytes as an invitation writes them.
func sidecarTeamInvitePart(text string, byteCount int) bool {
	value, err := sidecarTeamInviteEncoding.DecodeString(text)
	defer clear(value)
	return err == nil && len(value) == byteCount && sidecarTeamInviteEncoding.EncodeToString(value) == text
}
