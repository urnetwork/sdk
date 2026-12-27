//go:build !ios_extension

package sdk

// sidecar_team_charges.go -- the Team page's switch for what the Team pays: its
// members' data on other networks' sites that ask their visitors to pay (owner
// decision 1145). It is on until an Owner, an Admin or a Billing admin turns it
// off, which ends what members agreed to at those sites. The server says who may
// change it, and no rule here does. The Team's own sites are not affected.
//
// A change is one value, sent once. One whose answer was lost is read again: it
// was done when the value now is the one asked for.

import (
	"context"
	"time"
)

// Whether the Team pays for its members' data on other networks' sites.
type SidecarTeamCharges struct {
	// it pays. Not known while ReasonId is SidecarTeamNotUnread
	Allowed bool `json:"allowed"`
	// why the person cannot change it now, "" where they can:
	// SidecarTeamNotRole, SidecarTeamNotOffline, SidecarTeamNotUnread or
	// SidecarTeamNotBusy
	ReasonId string `json:"reason_id"`
	// nil for none
	Change *SidecarTeamChargesChange `json:"change"`
}

// A change of SidecarTeamCharges.
type SidecarTeamChargesChange struct {
	// what ConfirmCharges and CloseCharges name
	Id int64 `json:"id"`
	// what the person asked for
	Allowed bool `json:"allowed"`
	// SidecarTeamStepConfirm, for turning it off alone; SidecarTeamStepSending;
	// SidecarTeamStepDone, for turning it off alone: sites that are open now stop
	// within about 10 minutes; or SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// a SidecarTeamError* value or a route's own, once failed
	ErrorId string `json:"error_id"`
	// the server's words with it, "" for none
	ErrorMessage string `json:"error_message"`
}

// What the server says of the Team's charges.
type sidecarTeamChargesNow struct {
	// the server has no such switch
	absent    bool
	allowed   bool
	canChange bool
}

// A change in the state. Immutable.
type sidecarTeamChargesChange struct {
	id      int64
	allowed bool
	step    string
	err     *sidecarTeamError
}

// The switch in the Team controller's state.
type sidecarTeamChargesState struct {
	read   sidecarRead
	now    sidecarTeamChargesNow
	change *sidecarTeamChargesChange
}

func (self *SidecarTeamViewController) newChargesReader() *sidecarReader[sidecarTeamViewState, sidecarTeamChargesNow] {
	return &sidecarReader[sidecarTeamViewState, sidecarTeamChargesNow]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamViewState) *sidecarRead { return &state.charges.read },
		read: func(ctx context.Context) (sidecarTeamChargesNow, error) {
			now, err := self.source.charges(ctx, self.current().chargesMemberId())
			if err != nil {
				// what is held stays: the Team's own read says when the person is out
				return sidecarTeamChargesNow{}, &sidecarReadError{offline: self.offline(), id: sidecarTeamErrorOf(err).code}
			}
			return *now, nil
		},
		set: func(state *sidecarTeamViewState, now sidecarTeamChargesNow) bool {
			state.charges.now = now
			if change := state.charges.change; change != nil && change.step == SidecarTeamStepFailed &&
				change.err.code == SidecarTeamErrorUnknown && change.allowed == now.allowed {
				state.charges.change = change.done()
			}
			return now.absent
		},
	}
}

// The member the switch is read and changed for, "" for no Team.
func (self *sidecarTeamViewState) chargesMemberId() string {
	if self.facts == nil || self.facts.refused != nil || !self.facts.standing.member {
		return ""
	}
	return self.facts.memberId
}

// The change once it is done, nil for one with nothing left to say.
func (self *sidecarTeamChargesChange) done() *sidecarTeamChargesChange {
	if self.allowed {
		return nil
	}
	return &sidecarTeamChargesChange{id: self.id, step: SidecarTeamStepDone}
}

// Reads the switch, when a change of it is not on its way.
func (self *SidecarTeamViewController) readCharges(asked bool) {
	state := self.current()
	if state.chargesMemberId() == "" || state.charges.sending() {
		return
	}
	self.chargesReader.ask(asked)
}

func (self *sidecarTeamChargesState) sending() bool {
	return self.change != nil && self.change.step == SidecarTeamStepSending
}

// Why the switch cannot be changed now, "" where it can.
func (self *sidecarTeamViewState) chargesReason() string {
	charges := &self.charges
	switch {
	case !charges.read.answered:
		return SidecarTeamNotUnread
	case !charges.now.canChange:
		return SidecarTeamNotRole
	case charges.sending():
		return SidecarTeamNotBusy
	case self.facts.standing.offline:
		return SidecarTeamNotOffline
	}
	return ""
}

// The switch as the app draws it, nil where there is none: outside a Team, at a
// server without it, and until the first read answered or failed.
func (self *sidecarTeamViewState) chargesSnapshot() *SidecarTeamCharges {
	read := &self.charges.read
	if self.chargesMemberId() == "" || self.charges.now.absent || !read.answered && !read.failed {
		return nil
	}
	snapshot := &SidecarTeamCharges{Allowed: self.charges.now.allowed, ReasonId: self.chargesReason()}
	if change := self.charges.change; change != nil {
		snapshot.Change = &SidecarTeamChargesChange{Id: change.id, Allowed: change.allowed, StateId: change.step}
		snapshot.Change.ErrorId, snapshot.Change.ErrorMessage = change.err.snapshot()
	}
	return snapshot
}

func (self *SidecarTeamViewController) setChargesChange(change *sidecarTeamChargesChange) {
	self.change(func(state *sidecarTeamViewState) {
		state.charges.change = change
	})
}

// Has the Team pay, which is sent at once, or no longer pay, which opens Change
// to be confirmed.
func (self *SidecarTeamViewController) OpenCharges(allowed bool) {
	self.do(func() {
		state := self.current()
		if state.chargesMemberId() == "" || state.charges.now.absent || state.chargesReason() != "" || state.charges.now.allowed == allowed {
			return
		}
		self.nextChargesId += 1
		change := &sidecarTeamChargesChange{id: self.nextChargesId, allowed: allowed, step: SidecarTeamStepConfirm}
		if allowed {
			self.sendCharges(change)
			return
		}
		self.setChargesChange(change)
	})
}

// Has the Team no longer pay, as the change id asked.
func (self *SidecarTeamViewController) ConfirmCharges(id int64) {
	self.do(func() {
		state := self.current()
		change := state.charges.change
		if change == nil || change.id != id || change.step != SidecarTeamStepConfirm || state.chargesReason() != "" {
			return
		}
		self.sendCharges(change)
	})
}

// Closes the change id, unless it is sent.
func (self *SidecarTeamViewController) CloseCharges(id int64) {
	self.do(func() {
		if change := self.current().charges.change; change != nil && change.id == id {
			self.dropCharges()
		}
	})
}

func (self *SidecarTeamViewController) dropCharges() {
	if charges := &self.current().charges; charges.change != nil && !charges.sending() {
		self.setChargesChange(nil)
	}
}

func (self *SidecarTeamViewController) sendCharges(change *sidecarTeamChargesChange) {
	memberId := self.current().chargesMemberId()
	// a read that is out would answer with what was before
	self.chargesReader.drop()
	sending := *change
	sending.step = SidecarTeamStepSending
	self.setChargesChange(&sending)
	sidecarViewSend(self.sidecarView, &self.chargesSends, func(ctx context.Context) (bool, error) {
		return self.source.setCharges(ctx, memberId, sending.allowed)
	}, func(allowed bool, err error) {
		if current := self.current().charges.change; current == nil || current.id != sending.id {
			// the person's sign-in ended meanwhile
			return
		}
		if err != nil {
			failed := sending
			failed.step, failed.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			self.setChargesChange(&failed)
			self.readCharges(false)
			return
		}
		self.change(func(state *sidecarTeamViewState) {
			state.charges.now.allowed = allowed
			state.charges.read.updatedAtMillis = time.Now().UnixMilli()
			state.charges.change = sending.done()
		})
	})
}
