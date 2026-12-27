//go:build !ios_extension

package sdk

// sidecar_team_leave_view_controller.go -- "Leave the Team" (owner decision
// 1431; DESIGN.md §7.5's Leaving): the sheet's own controller, one for each
// opening. The snapshot holds every fact the person decides on, and an app
// draws the sheet from it alone.
//
//   - A leaving is bound to what its snapshot showed: the Team, its name, the
//     membership, the role and what waits for the person. Whatever of it moves
//     gives the confirmation another id, and an earlier one does nothing.
//   - It is sent once and never kept for later: offline nothing is sent, and the
//     person is still in the Team.
//   - Where the answer was lost, whether the person is still in the Team is
//     looked up before anything is said, and nothing is sent again by itself.
//   - An app hears that the person left even when the sheet is closed
//     (SidecarTeamLeftListener), since the sign-in ends with it. It hears so
//     before it hears of a sign-out, whatever else it asked the server meanwhile.
//
// The server decides: the Team's last Owner and an admin whose signature the
// others need are refused there. The Team's keys change once an admin's device
// has signed the end of the membership, which the server owes and the Team page
// of the admins asks for.

import (
	"context"
	"time"
)

// The answer to a leaving was lost, and nobody could say yet whether it was
// done (SidecarTeamLeaveSnapshot.StateId), beside the SidecarTeamStep* values.
const SidecarTeamStepUnknown = "unknown"

// Why a leaving was refused (SidecarTeamLeaveSnapshot.ErrorId), or a removal
// waits (SidecarTeamRemoval.ErrorId), beside
// SidecarTeamErrorLastOwner, SidecarTeamErrorTooFewAdmins and the refusals every
// Team call has.
const (
	// an admin who left or was removed still counts, until the others confirm it
	SidecarTeamErrorAdminsUnsigned = "admins_unsigned"
	// the Team's log could not be read; asked again it may go
	SidecarTeamErrorLogUnread = "log_unread"
	// nothing was sent
	SidecarTeamErrorOffline = "offline"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamLeaveViewListener interface {
	TeamLeaveChanged()
}

// Hears that the person left the Team, once, on a Go thread, whether or not the
// sheet is still open.
type SidecarTeamLeftListener interface {
	TeamLeft(networkId string)
}

// The sheet as it is now.
type SidecarTeamLeaveSnapshot struct {
	Version int64 `json:"version"`
	// this confirmation's own, which Confirm names
	Id int64 `json:"id"`
	// a SidecarTeamStep* value
	StateId   string `json:"state_id"`
	NetworkId string `json:"network_id"`
	// written by a person
	NetworkName string `json:"network_name"`
	// a SidecarTeamRole* value, "" while it is not verified
	RoleId string `json:"role_id"`
	// the person signs changes of the Team's admins, which ends with the leaving
	SignsForAdmins bool `json:"signs_for_admins"`
	// how many changes wait for the person's signature, 0 for none and where this
	// device can't tell
	WaitingCount int64 `json:"waiting_count"`
	// nothing is in the way
	CanConfirm bool `json:"can_confirm"`
	// a SidecarTeamError* value or a route's own: why it can't be confirmed, or
	// why it was not done
	ErrorId string `json:"error_id"`
	// the server's words with it, "" for none
	ErrorMessage string `json:"error_message"`
}

// The controller's source.
type sidecarTeamLeaveSource interface {
	sidecarTeamSource
	// How many changes of the admins wait for the person's signature on this device.
	waitingChanges(ctx context.Context) (int64, error)
	// Whether the Team has a single Owner.
	oneOwner(ctx context.Context) (bool, error)
	// Ends the person's own membership target, once. The server checks all of it
	// again.
	leaveTeam(ctx context.Context, target sidecarTeamTarget) error
	// Whether the person is still in the Team of target.
	stillIn(ctx context.Context, target sidecarTeamTarget) (bool, error)
	// Until release, the end of the sign-in with the membership is told to nobody.
	holdSignIn() (release func())
	// The person left target: whoever keeps the sign-in ends it.
	teamLeft(target sidecarTeamTarget)
}

// What the confirmation is about. Another value is another confirmation.
type sidecarTeamLeaveFacts struct {
	target       sidecarTeamTarget
	role         string
	waitingCount int64
	lastOwner    bool
}

type sidecarTeamLeaveState struct {
	read  sidecarRead
	facts *sidecarTeamFacts
	// what is known of a person who signs for the admins, and of whom
	asked        sidecarTeamTarget
	waitingCount int64
	lastOwner    bool

	id    int64
	shown sidecarTeamLeaveFacts

	// "" until the person confirmed, then sending, done, failed or unknown
	step string
	// the Team that was confirmed
	target sidecarTeamTarget
	err    *sidecarTeamError
}

// The controller. Safe for concurrent use.
type SidecarTeamLeaveViewController struct {
	*sidecarView[sidecarTeamLeaveState]
	source sidecarTeamLeaveSource

	// the goroutine's own
	reading  *sidecarTeamReading[sidecarTeamLeaveState]
	asks     sidecarViewAsks
	sends    sidecarViewSends
	listener SidecarTeamLeftListener
}

// The sheet that leaves the Team of the person signed in to api. Close it with
// the sheet; another opening has another one.
func (self *Sidecar) OpenTeamLeaveViewController(api *Api) *SidecarTeamLeaveViewController {
	return newSidecarTeamLeaveViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamLeaveViewController(ctx context.Context, source sidecarTeamLeaveSource, member sidecarViewMember) *SidecarTeamLeaveViewController {
	self := &SidecarTeamLeaveViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamLeaveState{}, sidecarViewHooks[sidecarTeamLeaveState]{
		member: member,
		left: func(state *sidecarTeamLeaveState) {
			state.facts = &sidecarTeamFacts{refused: &sidecarTeamError{code: SidecarTeamErrorSignedOut}}
			state.read.fail(sidecarTeamReadError(state.facts.refused, false), time.Time{})
		},
		start:  func() { self.reading.start() },
		stop:   func() { self.asks.drop() },
		forget: func(state *sidecarTeamLeaveState) {},
	})
	self.reading = &sidecarTeamReading[sidecarTeamLeaveState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamLeaveState) *sidecarRead { return &state.read },
		factsOf: func(state *sidecarTeamLeaveState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamLeaveViewController) AddListener(listener SidecarTeamLeaveViewListener) Sub {
	return self.listen(listener.TeamLeaveChanged)
}

// Whether role's signature counts toward a change of the Team's admins.
func sidecarTeamRoleSignsForAdmins(role string) bool {
	return role == SidecarTeamRoleOwner || role == SidecarTeamRoleAdmin
}

// Reads what a person who signs for the admins is told beside the Team, then
// shows the confirmation.
func (self *SidecarTeamLeaveViewController) factsMoved(facts *sidecarTeamFacts) {
	target := facts.target()
	if facts.refused != nil || !sidecarTeamRoleSignsForAdmins(facts.standing.role) {
		self.asks.drop()
		self.change(func(state *sidecarTeamLeaveState) {
			state.asked, state.waitingCount, state.lastOwner = target, 0, false
			state.show()
		})
		return
	}
	type beside struct {
		waitingCount int64
		lastOwner    bool
	}
	owner := facts.standing.role == SidecarTeamRoleOwner
	sidecarViewAsk(self.sidecarView, &self.asks, func(ctx context.Context) (answer beside, err error) {
		// a device that can't tell says nothing of either, and the server does
		if count, err := self.source.waitingChanges(ctx); err == nil {
			answer.waitingCount = count
		}
		if owner {
			if one, err := self.source.oneOwner(ctx); err == nil {
				answer.lastOwner = one
			}
		}
		return answer, nil
	}, func(answer beside, err error) {
		self.change(func(state *sidecarTeamLeaveState) {
			state.asked, state.waitingCount, state.lastOwner = target, answer.waitingCount, answer.lastOwner
			state.show()
		})
	})
}

// The Team was read, and what is told beside it.
func (self *sidecarTeamLeaveState) whole() bool {
	return self.facts != nil && self.facts.refused == nil && self.asked == self.facts.target() && !self.read.refreshing
}

// Gives the confirmation another id when it says something else than before.
func (self *sidecarTeamLeaveState) show() {
	if !self.whole() {
		return
	}
	shown := sidecarTeamLeaveFacts{
		target:       self.facts.target(),
		role:         self.facts.standing.shownRole(),
		waitingCount: self.waitingCount,
		lastOwner:    self.lastOwner,
	}
	if self.id == 0 || shown != self.shown {
		self.id += 1
		self.shown = shown
	}
}

// Why the leaving can't be confirmed now, "" where it can.
func (self *sidecarTeamLeaveState) not() string {
	switch {
	case !self.whole() || !self.facts.standing.member || self.shown.target != self.facts.target() ||
		self.shown.target.networkId == "" || self.shown.target.networkName == "" || self.shown.target.memberId == "":
		return SidecarTeamErrorChanged
	case self.facts.standing.offline:
		return SidecarTeamErrorOffline
	case self.lastOwner:
		return SidecarTeamErrorLastOwner
	}
	return ""
}

// Leaves the Team that the snapshot with id showed. It is sent once. listener
// hears that the person left, whatever became of this sheet.
func (self *SidecarTeamLeaveViewController) Confirm(id int64, listener SidecarTeamLeftListener) {
	self.do(func() {
		state := self.current()
		if state.step != "" || state.id != id || state.not() != "" {
			return
		}
		target := state.shown.target
		self.listener = listener
		self.settle(target, func(ctx context.Context) error {
			err := self.source.leaveTeam(ctx, target)
			if err == nil || sidecarTeamErrorOf(err).code != SidecarTeamErrorUnknown {
				return err
			}
			return self.look(ctx, target)
		})
	})
}

// nil once the person is not in the Team any more, SidecarTeamErrorUnknown where
// nobody can say.
func (self *SidecarTeamLeaveViewController) look(ctx context.Context, target sidecarTeamTarget) error {
	in, err := self.source.stillIn(ctx, target)
	if err != nil {
		return &sidecarTeamError{code: SidecarTeamErrorUnknown}
	}
	if in {
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return nil
}

// Runs act for target, and tells the listener that the person left once it is so.
func (self *SidecarTeamLeaveViewController) settle(target sidecarTeamTarget, act func(ctx context.Context) error) {
	self.change(func(state *sidecarTeamLeaveState) {
		state.step, state.target, state.err = SidecarTeamStepSending, target, nil
	})
	listener := self.listener
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
		defer self.source.holdSignIn()()
		err := act(ctx)
		if err == nil {
			self.source.teamLeft(target)
			if listener != nil {
				listener.TeamLeft(target.networkId)
			}
		}
		return struct{}{}, err
	}, func(_ struct{}, err error) {
		self.change(func(state *sidecarTeamLeaveState) {
			state.err = sidecarTeamErrorOf(err)
			switch {
			case err == nil:
				state.step = SidecarTeamStepDone
			case state.err.code == SidecarTeamErrorUnknown:
				state.step = SidecarTeamStepUnknown
			default:
				state.step = SidecarTeamStepFailed
			}
		})
	})
}

// After a refusal it reads the Team again, for another confirmation. After a
// lost answer it looks whether the person is still in the Team. It sends no
// leaving.
func (self *SidecarTeamLeaveViewController) Retry() {
	self.do(func() {
		state := self.current()
		switch {
		case state.step == SidecarTeamStepUnknown:
			target := state.target
			self.settle(target, func(ctx context.Context) error { return self.look(ctx, target) })
		case state.step == SidecarTeamStepFailed || state.step == "" && !state.whole():
			self.change(func(state *sidecarTeamLeaveState) {
				state.step, state.err = "", nil
				// what is confirmed next is a confirmation of its own
				state.id += 1
			})
			self.reading.refresh()
		}
	})
}

// The snapshot now, whole.
func (self *SidecarTeamLeaveViewController) GetSnapshot() *SidecarTeamLeaveSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now. It has no long list, so it is the same whatever version the
// app holds.
func (self *SidecarTeamLeaveViewController) GetSnapshotSince(version int64) *SidecarTeamLeaveSnapshot {
	state, nowVersion, _ := self.since(version)
	return state.snapshot(nowVersion)
}

func (self *sidecarTeamLeaveState) snapshot(version int64) *SidecarTeamLeaveSnapshot {
	snapshot := &SidecarTeamLeaveSnapshot{Version: version, Id: self.id, StateId: self.step}
	target := self.target
	if self.step == "" {
		target = self.shown.target
	}
	snapshot.NetworkId, snapshot.NetworkName = target.networkId, target.networkName
	snapshot.RoleId = self.shown.role
	snapshot.SignsForAdmins = sidecarTeamRoleSignsForAdmins(self.shown.role)
	snapshot.WaitingCount = self.shown.waitingCount
	snapshot.ErrorId, snapshot.ErrorMessage = self.err.snapshot()
	if self.step != "" {
		return snapshot
	}
	switch {
	case self.whole():
		snapshot.StateId = SidecarTeamStepConfirm
		snapshot.ErrorId = self.not()
		snapshot.CanConfirm = snapshot.ErrorId == ""
	case self.facts != nil && self.facts.refused != nil && !self.read.refreshing:
		snapshot.StateId = SidecarTeamStepFailed
		snapshot.ErrorId, snapshot.ErrorMessage = self.facts.refused.snapshot()
	case self.facts == nil && self.read.failed:
		snapshot.StateId = SidecarTeamStepFailed
		snapshot.ErrorId = SidecarTeamErrorFailed
		if self.read.offline {
			snapshot.ErrorId = SidecarTeamErrorOffline
		}
	default:
		snapshot.StateId = SidecarTeamStepChecking
	}
	return snapshot
}
