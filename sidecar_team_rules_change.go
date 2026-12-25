//go:build !ios_extension

package sdk

// sidecar_team_rules_change.go -- a change of the Team's access rules on their page
// (DESIGN-UI.md's TM7; DESIGN §8.8): what exactly it changes, shown to be confirmed,
// then its save by that plan alone.
//
//   - The core works the change out on the policy in force and says every rule that
//     the save adds and takes out, as the policy writes them. The save names that
//     plan, so a policy that changed meanwhile is not written over: StateId is then
//     SidecarTeamRulesStepChanged, and the person asks for the change again.
//   - The first change is the switch for people's own Bot sessions (owner decision
//     1144). On: "People can open their own Bot sessions on their other devices and
//     cloud computers." Below it: "When this is off, a person can't watch or steer a
//     session that runs on another of their devices or cloud computers. Their devices
//     still sync their own sessions, so they can read them and continue them there."

import (
	"context"
	"errors"
	"time"
)

// Where the switch for people's own Bot sessions stands
// (SidecarTeamOwnSessions.StateId).
const (
	SidecarTeamOwnSessionsOn = "on"
	// rules let some people alone. Turning it on lets everyone, and turning it off
	// takes those rules out
	SidecarTeamOwnSessionsSome = "some"
	SidecarTeamOwnSessionsOff  = "off"
	// the network has not turned on what these sessions stand on
	SidecarTeamOwnSessionsEnclavesOff = "enclaves_off"
)

// Why the person can't turn it here (SidecarTeamOwnSessions.EditReasonId), beside
// a role's or an offline Team's reason and SidecarTeamOwnSessionsEnclavesOff: the
// Team has the rules that every Team has, and no policy of its own to change.
const SidecarTeamRulesNoPolicy = "no_policy"

// What a change does (SidecarTeamRulesChange.ChangeId).
const (
	SidecarTeamRulesOwnSessionsOn  = "own_sessions_on"
	SidecarTeamRulesOwnSessionsOff = "own_sessions_off"
)

// Where a change is (SidecarTeamRulesChange.StateId).
const (
	// it is being worked out
	SidecarTeamRulesStepReading = "reading"
	SidecarTeamRulesStepConfirm = "confirm"
	SidecarTeamRulesStepSaving  = "saving"
	SidecarTeamRulesStepDone    = "done"
	// the policy changed, or it stands so already: nothing was saved
	SidecarTeamRulesStepChanged = "changed"
	SidecarTeamRulesStepFailed  = "failed"
)

// Why a change can't be saved here (SidecarTeamRulesChange.ErrorId), beside
// SidecarTeamErrorRole and SidecarTeamErrorFailed: this device writes nothing of
// the network's config.
const SidecarTeamRulesErrorDevice = "not_config_writer"

// The switch for people's own Bot sessions.
type SidecarTeamOwnSessions struct {
	// a SidecarTeamOwnSessions* value, "" where an older daemon does not say
	StateId string `json:"state_id"`
	// why the person can't turn it here, "" where they can
	EditReasonId string `json:"edit_reason_id"`
}

// Settings that a save leaves out, since the one who signed them may not.
type SidecarTeamLeftOut struct {
	// service_settings or versioning_rules
	RecordId string                    `json:"record_id"`
	Signer   *SidecarTeamAccessSubject `json:"signer"`
}

type SidecarTeamLeftOutList struct {
	exportedList[*SidecarTeamLeftOut]
}

// A change of the rules that is shown.
type SidecarTeamRulesChange struct {
	Id int64 `json:"id"`
	// SidecarTeamRulesOwnSessionsOn or SidecarTeamRulesOwnSessionsOff
	ChangeId string `json:"change_id"`
	// a SidecarTeamRulesStep* value
	StateId string `json:"state_id"`
	// the rules that the save adds and takes out, as the policy writes them
	Added   *StringList             `json:"added"`
	Removed *StringList             `json:"removed"`
	LeftOut *SidecarTeamLeftOutList `json:"left_out"`
	ErrorId string                  `json:"error_id"`
}

type sidecarTeamLeftOut struct {
	record   string
	memberId string
	deviceId string
}

// What the core worked a change out to be. Immutable.
type sidecarTeamRulesPlan struct {
	added   []string
	removed []string
	leftOut []sidecarTeamLeftOut
	// names the plan at its save, "" where there is nothing to save
	digest string
	// this device can show the change and not save it
	previewOnly bool
}

// The writes of the rules' page. Safe for concurrent use.
type sidecarTeamRulesWriter interface {
	planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error)
	// saves the plan that digest names, and nothing else
	saveOwnSessions(ctx context.Context, on bool, digest string) error
	sidecarTeamSigner
}

// A change in the page's state. Immutable.
type sidecarTeamRulesChangeState struct {
	id      int64
	on      bool
	step    string
	plan    *sidecarTeamRulesPlan
	errorId string
}

func (self *sidecarTeamRulesState) ownSessions() *SidecarTeamOwnSessions {
	shown := &SidecarTeamOwnSessions{EditReasonId: SidecarTeamNotUnread}
	if self.facts != nil {
		shown.EditReasonId = self.facts.standing.not(sidecarTeamActEditRules)
	}
	if book := self.book; book != nil {
		shown.StateId = book.ownSessions
		switch {
		case shown.StateId == "":
			shown.EditReasonId = SidecarViewNotBuilt
		case shown.EditReasonId != "":
		case shown.StateId == SidecarTeamOwnSessionsEnclavesOff:
			shown.EditReasonId = SidecarTeamOwnSessionsEnclavesOff
		case !book.hasDocument:
			shown.EditReasonId = SidecarTeamRulesNoPolicy
		}
	}
	return shown
}

func (self *sidecarTeamRulesState) shownChange() *SidecarTeamRulesChange {
	change := self.change
	if change == nil {
		return nil
	}
	shown := &SidecarTeamRulesChange{
		Id: change.id, ChangeId: SidecarTeamRulesOwnSessionsOff, StateId: change.step, ErrorId: change.errorId,
		Added: NewStringList(), Removed: NewStringList(), LeftOut: &SidecarTeamLeftOutList{},
	}
	if change.on {
		shown.ChangeId = SidecarTeamRulesOwnSessionsOn
	}
	if plan := change.plan; plan != nil {
		shown.Added, shown.Removed = sidecarTeamAccessTexts(plan.added), sidecarTeamAccessTexts(plan.removed)
		for _, record := range plan.leftOut {
			signer := &SidecarTeamAccessSubject{}
			if self.book != nil {
				signer = self.book.subject(record.memberId, record.deviceId)
			}
			shown.LeftOut.Add(&SidecarTeamLeftOut{RecordId: record.record, Signer: signer})
		}
	}
	return shown
}

func (self *SidecarTeamRulesViewController) setChange(change *sidecarTeamRulesChangeState) {
	sidecarViewSet(self.sidecarView, func(state *sidecarTeamRulesState) {
		state.change = change
	})
}

// Works out what turning the switch for people's own Bot sessions changes, and
// shows it to be confirmed.
func (self *SidecarTeamRulesViewController) OpenOwnSessions(on bool) {
	self.do(func() {
		state := self.current()
		if state.change != nil && state.change.step == SidecarTeamRulesStepSaving || state.ownSessions().EditReasonId != "" {
			return
		}
		self.nextChangeId += 1
		change := &sidecarTeamRulesChangeState{id: self.nextChangeId, on: on, step: SidecarTeamRulesStepReading}
		self.setChange(change)
		sidecarViewAsk(self.sidecarView, &self.changeAsks, func(ctx context.Context) (*sidecarTeamRulesPlan, error) {
			return self.writer.planOwnSessions(ctx, on)
		}, func(plan *sidecarTeamRulesPlan, err error) {
			next := *change
			switch {
			case err != nil:
				next.step, next.errorId = sidecarTeamRulesStep(err)
			case plan.digest == "":
				next.step = SidecarTeamRulesStepChanged
			case plan.previewOnly:
				next.step, next.plan, next.errorId = SidecarTeamRulesStepFailed, plan, SidecarTeamRulesErrorDevice
			default:
				next.step, next.plan = SidecarTeamRulesStepConfirm, plan
			}
			self.setChange(&next)
			if next.step == SidecarTeamRulesStepChanged {
				self.reading.refresh(self.current().facts)
			}
		})
	})
}

// Saves the change that is shown, once.
func (self *SidecarTeamRulesViewController) ConfirmChange(id int64) {
	self.do(func() {
		state := self.current()
		change := state.change
		if change == nil || change.id != id || change.step != SidecarTeamRulesStepConfirm {
			return
		}
		saving := *change
		saving.step = SidecarTeamRulesStepSaving
		self.setChange(&saving)
		sidecarViewSend(self.sidecarView, &self.changeSends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.writer.saveOwnSessions(ctx, saving.on, saving.plan.digest)
		}, func(_ struct{}, err error) {
			if held := self.current().change; held == nil || held.id != id {
				// the person signed out meanwhile
				return
			}
			ended := saving
			ended.step = SidecarTeamRulesStepDone
			if err != nil {
				ended.step, ended.errorId = sidecarTeamRulesStep(err)
			}
			self.setChange(&ended)
			// the switch shows what is in force now, whatever became of the save
			self.reading.refresh(self.current().facts)
		})
	})
}

// Closes a change that is not being saved. One that was not confirmed changes
// nothing.
func (self *SidecarTeamRulesViewController) CloseChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step != SidecarTeamRulesStepSaving {
			self.changeAsks.drop()
			self.setChange(nil)
		}
	})
}

// A view that stops has no answer to wait for: a change that was being worked out
// is gone, and one that is shown was worked out before, so it is asked for again.
// On the view's goroutine.
func (self *SidecarTeamRulesViewController) stopChange() {
	if change := self.current().change; change != nil && change.step != SidecarTeamRulesStepSaving {
		self.setChange(nil)
	}
}

func sidecarTeamRulesStep(err error) (step string, errorId string) {
	var refusal *sidecarTeamError
	if errors.As(err, &refusal) {
		switch refusal.code {
		case SidecarTeamErrorChanged:
			return SidecarTeamRulesStepChanged, ""
		case SidecarTeamErrorRole, SidecarTeamRulesErrorDevice, SidecarViewNotBuilt, SidecarTeamOwnSessionsEnclavesOff, SidecarTeamRulesNoPolicy:
			return SidecarTeamRulesStepFailed, refusal.code
		}
	}
	return SidecarTeamRulesStepFailed, SidecarTeamErrorFailed
}

// How long the core may take over a plan or a save.
const sidecarTeamRulesTimeout = 60 * time.Second
