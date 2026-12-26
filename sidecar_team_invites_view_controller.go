//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_invites_view_controller.go -- the Team's open invites (DESIGN-UI.md's
// TM2; owner decision 1452): to whom, as what, by whom and until when, and taking
// one back.
//
//   - The list is the server's, for whoever may invite people. It holds the
//     invites to the roles the person may invite somebody as, so each can be taken
//     back.
//   - A link is never shown here: it is shown once, when it is made.
//   - An invite is taken back once, after a question. Where its person joined
//     first, the page says so, and they are removed as any member is.
//   - It needs no device of the network, so ur.io has it too. The device that made
//     the invite also forgets what it kept of it.

import (
	"context"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamInvitesViewListener interface {
	TeamInvitesChanged()
}

// One open invite.
type SidecarTeamInviteRow struct {
	// its invite_id, which OpenTakeBack names
	Key string `json:"key"`
	// as the inviting person typed it; shown as it is
	Email string `json:"email"`
	// a SidecarTeamRole* value, "" for one this build does not know
	RoleId string `json:"role_id"`
	// who made it: the person themselves, or the address of a colleague, "" for one
	// that is not known
	Mine         bool   `json:"mine"`
	InviterEmail string `json:"inviter_email"`
	ExpireMillis int64  `json:"expire_millis"`
}

// The rows of a snapshot.
type SidecarTeamInviteRowList struct {
	exportedList[*SidecarTeamInviteRow]
}

// Taking an invite back while it is open.
type SidecarTeamInviteTakeBack struct {
	// this opening's own, which ConfirmTakeBack and CancelTakeBack name
	Id    int64  `json:"id"`
	Key   string `json:"key"`
	Email string `json:"email"`
	// SidecarTeamStepConfirm, SidecarTeamStepSending, SidecarTeamStepDone or
	// SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// SidecarTeamErrorInviteAccepted, SidecarTeamErrorInviteNotOpen or a
	// SidecarTeamError* value, and the server's words with it
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The page as it is now.
type SidecarTeamInvitesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the newest first
	Rows *SidecarTeamInviteRowList `json:"rows"`
	// there are more than are listed
	HasMore bool `json:"has_more"`
	// why none can be taken back now, "" where one can
	ChangeReasonId string                     `json:"change_reason_id"`
	TakeBack       *SidecarTeamInviteTakeBack `json:"take_back"`
}

// The controller's source.
type sidecarTeamInvitesSource interface {
	sidecarTeamSource
	openInvites(ctx context.Context) (*sidecarTeamOpenInvites, error)
	// Takes the invite back, once.
	takeInviteBack(ctx context.Context, inviteId string) error
	inviterEmail(memberId string) string
}

type sidecarTeamTakeBack struct {
	id     int64
	invite sidecarTeamOpenInvite
	step   string
	target sidecarTeamTarget
	err    *sidecarTeamError
}

type sidecarTeamInvitesState struct {
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	read     sidecarRead
	open     *sidecarTeamOpenInvites
	takeBack *sidecarTeamTakeBack
}

// The controller. Safe for concurrent use.
type SidecarTeamInvitesViewController struct {
	*sidecarView[sidecarTeamInvitesState]
	source sidecarTeamInvitesSource

	// the goroutine's own
	reading *sidecarTeamReading[sidecarTeamInvitesState]
	invites *sidecarReader[sidecarTeamInvitesState, *sidecarTeamOpenInvites]
	sends   sidecarViewSends
	nextId  int64
}

// The open invites of the Team of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenTeamInvitesViewController(api *Api) *SidecarTeamInvitesViewController {
	return newSidecarTeamInvitesViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamInvitesViewController(ctx context.Context, source sidecarTeamInvitesSource, member sidecarViewMember) *SidecarTeamInvitesViewController {
	self := &SidecarTeamInvitesViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamInvitesState{}, sidecarViewHooks[sidecarTeamInvitesState]{
		member: member,
		left: func(state *sidecarTeamInvitesState) {
			state.teamRead.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() { self.reading.start() },
		stop:  func() { self.invites.drop() },
	})
	self.reading = &sidecarTeamReading[sidecarTeamInvitesState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamInvitesState) *sidecarRead { return &state.teamRead },
		factsOf: func(state *sidecarTeamInvitesState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	self.invites = &sidecarReader[sidecarTeamInvitesState, *sidecarTeamOpenInvites]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamInvitesState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamOpenInvites, error) {
			open, err := self.source.openInvites(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, false)
			}
			return open, nil
		},
		set: func(state *sidecarTeamInvitesState, open *sidecarTeamOpenInvites) bool {
			state.open = open
			return len(open.invites) == 0
		},
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamInvitesViewController) AddListener(listener SidecarTeamInvitesViewListener) Sub {
	return self.listen(listener.TeamInvitesChanged)
}

// Reads the Team and its invites again, as the person asked.
func (self *SidecarTeamInvitesViewController) Refresh() {
	self.do(func() {
		self.reading.refresh()
		if self.current().notShown() == "" {
			self.invites.ask(true)
		}
	})
}

// Each read of the Team reads the invites again. What one Team listed is never
// shown for another, nor to a person who may invite nobody any more.
func (self *SidecarTeamInvitesViewController) factsMoved(facts *sidecarTeamFacts) {
	state := self.current()
	shown := state.notShown()
	self.change(func(state *sidecarTeamInvitesState) {
		if takeBack := state.takeBack; takeBack != nil && takeBack.step == SidecarTeamStepConfirm && (shown != "" || takeBack.target != facts.target()) {
			state.takeBack = nil
		}
		if shown != "" && shown != SidecarTeamNotOffline {
			state.open, state.read = nil, sidecarRead{}
		}
	})
	switch shown {
	case "":
		self.invites.ask(false)
	case SidecarTeamNotOffline:
	default:
		self.invites.drop()
	}
}

// Why the invites are not the person's to read or take back now, "" where they
// are. It takes no device of the network, so a browser may too.
func (self *sidecarTeamInvitesState) notShown() string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	standing := self.facts.standing
	standing.signsNothing = false
	return standing.not(sidecarTeamActInvite)
}

func (self *sidecarTeamInvitesState) inviteOf(key string) *sidecarTeamOpenInvite {
	if self.open != nil {
		for i := range self.open.invites {
			if self.open.invites[i].inviteId == key {
				return &self.open.invites[i]
			}
		}
	}
	return nil
}

// Asks whether to take the invite with key back.
func (self *SidecarTeamInvitesViewController) OpenTakeBack(key string) {
	self.do(func() {
		state := self.current()
		invite := state.inviteOf(key)
		if invite == nil || state.notShown() != "" || state.takeBack != nil && state.takeBack.step == SidecarTeamStepSending {
			return
		}
		self.nextId += 1
		self.setTakeBack(&sidecarTeamTakeBack{id: self.nextId, invite: *invite, step: SidecarTeamStepConfirm, target: state.facts.target()})
	})
}

func (self *SidecarTeamInvitesViewController) setTakeBack(takeBack *sidecarTeamTakeBack) {
	self.change(func(state *sidecarTeamInvitesState) {
		state.takeBack = takeBack
	})
}

// Closes the question, or what came of it.
func (self *SidecarTeamInvitesViewController) CancelTakeBack(id int64) {
	self.do(func() {
		if takeBack := self.current().takeBack; takeBack != nil && takeBack.id == id && takeBack.step != SidecarTeamStepSending {
			self.setTakeBack(nil)
		}
	})
}

// Takes the invite back, once. After a lost answer the list says whether it is
// still open.
func (self *SidecarTeamInvitesViewController) ConfirmTakeBack(id int64) {
	self.do(func() {
		state := self.current()
		takeBack := state.takeBack
		if takeBack == nil || takeBack.id != id || takeBack.step != SidecarTeamStepConfirm || state.notShown() != "" || takeBack.target != state.facts.target() {
			return
		}
		sending := *takeBack
		sending.step = SidecarTeamStepSending
		self.setTakeBack(&sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.takeInviteBack(ctx, sending.invite.inviteId)
		}, func(_ struct{}, err error) {
			next := sending
			next.step, next.err = SidecarTeamStepDone, sidecarTeamErrorOf(err)
			if err != nil {
				next.step = SidecarTeamStepFailed
			}
			self.change(func(state *sidecarTeamInvitesState) {
				state.takeBack = &next
				if state.open == nil || err != nil && next.err.code != SidecarTeamErrorInviteAccepted && next.err.code != SidecarTeamErrorInviteNotOpen {
					return
				}
				// it is open no more, whatever the next read takes
				open := &sidecarTeamOpenInvites{more: state.open.more}
				for _, invite := range state.open.invites {
					if invite.inviteId != sending.invite.inviteId {
						open.invites = append(open.invites, invite)
					}
				}
				state.open = open
				state.read.empty = len(open.invites) == 0
			})
			if self.current().notShown() == "" {
				self.invites.ask(true)
			}
		})
	})
}

// The snapshot now, whole.
func (self *SidecarTeamInvitesViewController) GetSnapshot() *SidecarTeamInvitesSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, whole for any version: a Team has few open invites.
func (self *SidecarTeamInvitesViewController) GetSnapshotSince(version int64) *SidecarTeamInvitesSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarTeamInvitesSnapshot{Version: nowVersion, Rows: &SidecarTeamInviteRowList{}, ChangeReasonId: state.notShown()}
	switch snapshot.ChangeReasonId {
	case "", SidecarTeamNotOffline:
		snapshot.Read = sidecarTeamReadState(&state.read)
	default:
		snapshot.Read = state.facts.partRead(&state.teamRead, sidecarTeamActInvite, sidecarTeamViewMembers, false, false)
	}
	if state.open != nil {
		snapshot.HasMore = state.open.more
		// an invite_id rises with the time it was made
		for i := len(state.open.invites) - 1; 0 <= i; i -= 1 {
			invite := &state.open.invites[i]
			row := &SidecarTeamInviteRow{
				Key: invite.inviteId, Email: invite.email, RoleId: invite.role, ExpireMillis: invite.expireMillis,
				Mine: invite.inviterMemberId != "" && state.facts != nil && invite.inviterMemberId == state.facts.memberId,
			}
			if !row.Mine {
				row.InviterEmail = self.source.inviterEmail(invite.inviterMemberId)
			}
			snapshot.Rows.Add(row)
		}
	}
	if takeBack := state.takeBack; takeBack != nil {
		snapshot.TakeBack = &SidecarTeamInviteTakeBack{Id: takeBack.id, Key: takeBack.invite.inviteId, Email: takeBack.invite.email, StateId: takeBack.step}
		snapshot.TakeBack.ErrorId, snapshot.TakeBack.ErrorMessage = takeBack.err.snapshot()
	}
	return snapshot
}
