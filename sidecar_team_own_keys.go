//go:build !ios_extension

package sdk

// sidecar_team_own_keys.go -- the Team page's switch "Members' own keys": whether
// the Team's rules let its members use provider keys of their own (owner decision
// 1210). It is in the rules that every device verifies, so an Owner, an Admin or
// a Network admin changes it on a device that signs them. Nothing here says who
// has a key.
//
// Turning it off asks first: a run that uses a key stops at its next call. Each
// change is sent once, and one whose answer was lost is read again.
//
// On ur.io the row is the page Worker's, which has the rules, and the key origin's
// sheet asks for either way (sidecar_team_own_keys_view_controller_page.go).

import (
	"context"
	"time"
)

// Whether the Team's members may use provider keys of their own.
type SidecarTeamOwnKeys struct {
	// they may. Not known while ReasonId is SidecarTeamNotUnread
	Allowed bool `json:"allowed"`
	// the Team's list of providers allows the keys of some providers alone
	Some bool `json:"some"`
	// why the person cannot change it now, "" where they can: SidecarTeamNotRole,
	// SidecarTeamNotHere, SidecarTeamNotOffline, SidecarTeamNotUnread or
	// SidecarTeamNotBusy
	ReasonId string `json:"reason_id"`
	// nil for none
	Change *SidecarTeamOwnKeysChange `json:"change"`
}

// A change of SidecarTeamOwnKeys. One that is done is gone.
type SidecarTeamOwnKeysChange struct {
	// what ConfirmOwnKeys and CloseOwnKeys name
	Id int64 `json:"id"`
	// what the person asked for
	Allowed bool `json:"allowed"`
	// SidecarTeamStepConfirm, for turning it off alone; SidecarTeamStepSending; or
	// SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// a SidecarTeamError* value, once failed
	ErrorId string `json:"error_id"`
}

// What the Team's rules say of its members' own keys.
type sidecarTeamOwnKeysNow struct {
	// the network takes no rules that say it
	absent  bool
	allowed bool
	some    bool
	// SidecarTeamNotRole or SidecarTeamNotHere, "" where this device may change it
	reason string
}

// A change in the state. Immutable.
type sidecarTeamOwnKeysChange struct {
	id      int64
	allowed bool
	step    string
	err     *sidecarTeamError
}

// The switch in the Team controller's state.
type sidecarTeamOwnKeysState struct {
	read   sidecarRead
	now    sidecarTeamOwnKeysNow
	change *sidecarTeamOwnKeysChange
}

func (self *SidecarTeamViewController) newOwnKeysReader() *sidecarReader[sidecarTeamViewState, sidecarTeamOwnKeysNow] {
	return &sidecarReader[sidecarTeamViewState, sidecarTeamOwnKeysNow]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamViewState) *sidecarRead { return &state.ownKeys.read },
		read: func(ctx context.Context) (sidecarTeamOwnKeysNow, error) {
			now, err := self.source.ownKeys(ctx)
			if err != nil {
				return sidecarTeamOwnKeysNow{}, &sidecarReadError{offline: self.offline(), id: sidecarTeamErrorOf(err).code}
			}
			return *now, nil
		},
		set: func(state *sidecarTeamViewState, now sidecarTeamOwnKeysNow) bool {
			return state.ownKeys.set(now)
		},
	}
}

func (self *sidecarTeamOwnKeysState) sending() bool {
	return self.change != nil && self.change.step == SidecarTeamStepSending
}

// Reads the switch, when a change of it is not on its way.
func (self *SidecarTeamViewController) readOwnKeys(asked bool) {
	state := self.current()
	if state.chargesMemberId() == "" || state.ownKeys.sending() {
		return
	}
	self.ownKeysReader.ask(asked)
}

// Why the switch cannot be changed now, "" where it can.
func (self *sidecarTeamOwnKeysState) reason(offline bool) string {
	switch {
	case !self.read.answered:
		return SidecarTeamNotUnread
	case self.now.reason != "":
		return self.now.reason
	case self.sending():
		return SidecarTeamNotBusy
	case offline:
		return SidecarTeamNotOffline
	}
	return ""
}

// The switch as it is drawn, nil in a Team that takes no such rules, and until the
// first read answered or failed.
func (self *sidecarTeamOwnKeysState) snapshot(offline bool) *SidecarTeamOwnKeys {
	if self.now.absent || !self.read.answered && !self.read.failed {
		return nil
	}
	snapshot := &SidecarTeamOwnKeys{Allowed: self.now.allowed, Some: self.now.some, ReasonId: self.reason(offline)}
	if change := self.change; change != nil {
		snapshot.Change = &SidecarTeamOwnKeysChange{Id: change.id, Allowed: change.allowed, StateId: change.step}
		snapshot.Change.ErrorId, _ = change.err.snapshot()
	}
	return snapshot
}

// The answer of a read. A change of which nobody knew whether it was made is known
// by it. Says whether there is no switch.
func (self *sidecarTeamOwnKeysState) set(now sidecarTeamOwnKeysNow) (absent bool) {
	self.now = now
	if change := self.change; change != nil && change.step == SidecarTeamStepFailed &&
		change.err.code == SidecarTeamErrorUnknown && change.allowed == now.allowed {
		self.change = nil
	}
	return now.absent
}

// A change that is in the rules. Those that this device follows catch up a little
// later, and say then whether it is some alone.
func (self *sidecarTeamOwnKeysState) made(allowed bool) {
	self.now.allowed, self.now.some = allowed, false
	self.read.updatedAtMillis = time.Now().UnixMilli()
	self.change = nil
}

func (self *sidecarTeamViewState) ownKeysReason() string {
	return self.ownKeys.reason(self.facts.standing.offline)
}

// The switch as the app draws it, nil outside a Team too.
func (self *sidecarTeamViewState) ownKeysSnapshot() *SidecarTeamOwnKeys {
	if self.chargesMemberId() == "" {
		return nil
	}
	return self.ownKeys.snapshot(self.facts.standing.offline)
}

func (self *SidecarTeamViewController) setOwnKeysChange(change *sidecarTeamOwnKeysChange) {
	self.change(func(state *sidecarTeamViewState) {
		state.ownKeys.change = change
	})
}

// Lets the members use keys of their own, which is done at once, or no longer,
// which opens Change to be confirmed.
func (self *SidecarTeamViewController) OpenOwnKeys(allowed bool) {
	self.do(func() {
		state := self.current()
		if state.chargesMemberId() == "" || state.ownKeys.now.absent || state.ownKeysReason() != "" || state.ownKeys.now.allowed == allowed {
			return
		}
		self.nextOwnKeysId += 1
		change := &sidecarTeamOwnKeysChange{id: self.nextOwnKeysId, allowed: allowed, step: SidecarTeamStepConfirm}
		if allowed {
			self.sendOwnKeys(change)
			return
		}
		self.setOwnKeysChange(change)
	})
}

// Has the members use no keys of their own, as the change id asked.
func (self *SidecarTeamViewController) ConfirmOwnKeys(id int64) {
	self.do(func() {
		state := self.current()
		change := state.ownKeys.change
		if change == nil || change.id != id || change.step != SidecarTeamStepConfirm || state.ownKeysReason() != "" {
			return
		}
		self.sendOwnKeys(change)
	})
}

// Closes the change id, unless it is sent.
func (self *SidecarTeamViewController) CloseOwnKeys(id int64) {
	self.do(func() {
		if keys := &self.current().ownKeys; keys.change != nil && keys.change.id == id && !keys.sending() {
			self.setOwnKeysChange(nil)
		}
	})
}

func (self *SidecarTeamViewController) sendOwnKeys(change *sidecarTeamOwnKeysChange) {
	// a read that is out would answer with what was before
	self.ownKeysReader.drop()
	sending := *change
	sending.step = SidecarTeamStepSending
	self.setOwnKeysChange(&sending)
	sidecarViewSend(self.sidecarView, &self.ownKeysSends, func(ctx context.Context) (bool, error) {
		return sending.allowed, self.source.setOwnKeys(ctx, sending.allowed)
	}, func(allowed bool, err error) {
		if current := self.current().ownKeys.change; current == nil || current.id != sending.id {
			// the person's sign-in ended meanwhile
			return
		}
		if err != nil {
			failed := sending
			failed.step, failed.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			self.setOwnKeysChange(&failed)
			self.readOwnKeys(false)
			return
		}
		self.change(func(state *sidecarTeamViewState) { state.ownKeys.made(allowed) })
	})
}
