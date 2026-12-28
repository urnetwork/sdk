//go:build !ios_extension

package sdk

// sidecar_team_role_edit_view_controller.go -- making and changing a role of the Team's
// own (DESIGN-UI.md's TM5 and TM6; DESIGN §7.5; owner decision 1286).
//
//   - The role's name, whom it is for and its range go into the person's one draft of
//     the policy, so they are reviewed and saved with the rules and people that they
//     changed (sidecar_team_rules_change.go).
//   - What its people may manage in the Team is signed apart from it
//     (sidecar_team_role_rights.go).
//   - A role is for people, for devices or for both.
//   - A new role without a name is nobody's wish: leaving its page drops it.

import (
	"context"
	"strings"
	"time"

	"github.com/urnetwork/connect"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamRoleEditViewListener interface {
	TeamRoleEditChanged()
}

// The role as the person writes it.
type SidecarTeamOwnRole struct {
	// a role's row's Key, which OpenTeamGroupViewController takes for its people
	Key        string `json:"key"`
	Name       string `json:"name"`
	ForPeople  bool   `json:"for_people"`
	ForDevices bool   `json:"for_devices"`
	// how many addresses its range has, 0 for no range, and what it can have
	RangeSize  int64      `json:"range_size"`
	RangeSizes *Int64List `json:"range_sizes"`
	// the group at the sign-in provider that it follows, as the provider called it, so whoever leaves the group loses the
	// role; "" for none
	FollowsGroup string `json:"follows_group"`
	// it is only in the draft
	NewMark bool `json:"new_mark"`
	// what the draft does with it, a SidecarTeamRulesMark* value, "" for nothing
	MarkId string `json:"mark_id"`
	// a SidecarTeamRoleName* value, "" for a name that can be saved
	NameErrorId string `json:"name_error_id"`
}

// The page as it is now.
type SidecarTeamRoleEditSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// why the last call did nothing: SidecarTeamRoleHasRights or
	// SidecarTeamErrorAddressUnconfirmed, "" for nothing
	ErrorId string `json:"error_id"`
	// why the person can't make or change a role, "" where they can, as
	// SidecarTeamRulesSnapshot.EditReasonId
	EditReasonId string `json:"edit_reason_id"`

	// the role that is open, nil for none and for one that is gone
	Role *SidecarTeamOwnRole `json:"role"`
	// its rights and who has them
	Rights       *SidecarTeamRoleRightList   `json:"rights"`
	RightHolders *SidecarTeamRightHolderList `json:"right_holders"`
	// what the person set differs from what is signed, so OpenRightsChange has
	// something to show
	RightsMoved  bool                     `json:"rights_moved"`
	RightsChange *SidecarTeamRightsChange `json:"rights_change"`
	// nil while it isn't asked
	TurnOn *SidecarTeamRolesTurnOn `json:"turn_on"`

	// the whole policy's
	Draft  *SidecarTeamRulesDraftState `json:"draft"`
	Change *SidecarTeamRulesChange     `json:"change"`
}

type sidecarTeamRoleEditState struct {
	read     sidecarRead
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	book     *sidecarTeamAccessBook

	draft  *sidecarTeamRulesDraft
	change *sidecarTeamRulesChangeState
	laid   sidecarTeamRulesLaid

	// the open role's id, "" for none
	roleId  string
	errorId string
	// what the person set and nobody signed yet, by right and by member
	chosenRights  map[string]bool
	chosenHolders map[string]bool
	rights        *sidecarTeamRightsChangeState
	turnOn        *sidecarTeamRolesOnState

	// as they are drawn
	role         *SidecarTeamOwnRole
	rightRows    *SidecarTeamRoleRightList
	rightHolders *SidecarTeamRightHolderList
	rightsMoved  bool
}

// The open role, nil for none.
func (self *sidecarTeamRoleEditState) entry() *sidecarTeamOwnRoleEntry {
	if self.roleId == "" || self.book == nil || self.facts == nil {
		return nil
	}
	return self.laid.role(sidecarTeamOwnRoleKey(self.roleId))
}

// The controller. Safe for concurrent use.
type SidecarTeamRoleEditViewController struct {
	*sidecarView[sidecarTeamRoleEditState]
	*sidecarTeamRulesFoot[sidecarTeamRoleEditState]
	rightsWriter sidecarTeamRightsWriter

	// the goroutine's own
	reading     *sidecarTeamAccessReading[sidecarTeamRoleEditState]
	rightsAsks  sidecarViewAsks
	rightsSends sidecarViewSends
	turnOnAsks  sidecarViewAsks
	turnOnSends sidecarViewSends
	nextId      int64
	// what was asked before the policy was read
	waiting []func()
}

// Makes and changes the roles of the Team of the person signed in to api. Close it with
// the screen.
func (self *Sidecar) OpenTeamRoleEditViewController(api *Api) *SidecarTeamRoleEditViewController {
	source := newSidecarTeamViewSource(self, api)
	return newSidecarTeamRoleEditViewController(self.ctx, source, source, source, newSidecarViewPersonMember(self, api), &self.teamRulesDrafts)
}

func newSidecarTeamRoleEditViewController(ctx context.Context, source sidecarTeamAccessSource, writer sidecarTeamRulesWriter, rightsWriter sidecarTeamRightsWriter,
	member sidecarViewMember, drafts *sidecarTeamRulesDrafts,
) *SidecarTeamRoleEditViewController {
	self := &SidecarTeamRoleEditViewController{rightsWriter: rightsWriter}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamRoleEditState{}, sidecarViewHooks[sidecarTeamRoleEditState]{
		member: member,
		left: func(state *sidecarTeamRoleEditState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			self.reading.start()
			self.changes.start()
		},
		stop: func() {
			self.waiting = nil
			self.changes.stop()
			self.dropRights()
			self.dropTurnOn()
		},
	})
	self.sidecarTeamRulesFoot = &sidecarTeamRulesFoot[sidecarTeamRoleEditState]{
		laidOf: func(state *sidecarTeamRoleEditState) *sidecarTeamRulesLaid { return &state.laid },
		changes: &sidecarTeamRulesChanger[sidecarTeamRoleEditState]{
			view: self.sidecarView, writer: writer, drafts: drafts,
			changeOf: func(state *sidecarTeamRoleEditState) **sidecarTeamRulesChangeState { return &state.change },
			draftOf:  func(state *sidecarTeamRoleEditState) **sidecarTeamRulesDraft { return &state.draft },
			bookOf:   func(state *sidecarTeamRoleEditState) *sidecarTeamAccessBook { return state.book },
			factsOf:  func(state *sidecarTeamRoleEditState) *sidecarTeamFacts { return state.facts },
			show:     self.show,
			refresh:  func() { self.reading.refresh(self.current().facts) },
		},
	}
	self.reading = newSidecarTeamAccessReading(self.sidecarView, source,
		func(state *sidecarTeamRoleEditState) *sidecarRead { return &state.read },
		func(state *sidecarTeamRoleEditState) *sidecarRead { return &state.teamRead },
		func(state *sidecarTeamRoleEditState) **sidecarTeamFacts { return &state.facts },
		func(state *sidecarTeamRoleEditState) **sidecarTeamAccessBook { return &state.book },
		self.show, func() {
			self.changes.takeUp()
			waiting := self.waiting
			self.waiting = nil
			for _, action := range waiting {
				action()
			}
		})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamRoleEditViewController) AddListener(listener SidecarTeamRoleEditViewListener) Sub {
	return self.listen(listener.TeamRoleEditChanged)
}

// Works out what is shown. On the view's goroutine.
func (self *SidecarTeamRoleEditViewController) show(state *sidecarTeamRoleEditState) {
	state.laid = state.laid.of(state.book, state.draft)
	state.role, state.rightRows, state.rightHolders, state.rightsMoved = nil, nil, nil, false
	entry := state.entry()
	if entry == nil {
		return
	}
	state.role = &SidecarTeamOwnRole{
		// the name is the person's own text while they write it
		Key: sidecarTeamOwnRoleKey(state.roleId), Name: entry.fields.name, ForPeople: entry.fields.forPeople, ForDevices: entry.fields.forDevices,
		RangeSize: entry.fields.rangeSize, RangeSizes: sidecarTeamRangeSizes(), NewMark: entry.role == nil, MarkId: entry.mark, NameErrorId: state.laid.roleNameError(entry),
	}
	if entry.role != nil && entry.role.name == entry.fields.name {
		state.role.Name = sidecarViewLine(entry.fields.name)
	}
	if entry.role != nil {
		state.role.FollowsGroup = sidecarViewLine(entry.role.follows)
	}
	state.rightRows, state.rightHolders = state.rightsShown(entry)
	state.rightsMoved = state.rightsAsked(entry) != nil
}

// Runs action once the policy is read: at once where it is.
func (self *SidecarTeamRoleEditViewController) whenRead(action func()) {
	self.do(func() {
		if state := self.current(); state.book == nil || state.facts == nil {
			self.waiting = append(self.waiting, action)
			return
		}
		action()
	})
}

// Changes the draft, for who may change the policy and while nothing is being saved.
func (self *SidecarTeamRoleEditViewController) edit(change func(state *sidecarTeamRoleEditState, entry *sidecarTeamOwnRoleEntry)) {
	self.whenRead(func() {
		state := self.current()
		if self.changes.saving() || state.entry() == nil || sidecarTeamRulesEditReason(state.facts, state.book) != "" {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamRoleEditState) {
			state.errorId = ""
			change(state, state.entry())
			self.show(state)
		})
	})
}

// Reads the policy again, as the person asked.
func (self *SidecarTeamRoleEditViewController) Refresh() {
	self.do(func() { self.reading.refresh(self.current().facts) })
}

// Begins a role, in the draft alone. In a Team that hasn't turned own roles on, TurnOn
// asks for that first, and the role begins once it is done.
func (self *SidecarTeamRoleEditViewController) NewRole() {
	self.whenRead(func() {
		state := self.current()
		if self.changes.saving() || sidecarTeamRulesEditReason(state.facts, state.book) != "" {
			return
		}
		if !state.book.ownRolesOn {
			self.openTurnOn(true)
			return
		}
		self.begin()
	})
}

func (self *SidecarTeamRoleEditViewController) begin() {
	self.leaveRole()
	id := connect.NewId().String()
	sidecarViewSet(self.sidecarView, func(state *sidecarTeamRoleEditState) {
		state.roleId = id
		self.changes.redraft(state, state.draft.addRole(&sidecarTeamOwnRoleFields{id: id, forPeople: true}))
		self.show(state)
	})
}

// Opens the role with key, an own role's row's.
func (self *SidecarTeamRoleEditViewController) OpenRole(key string) {
	self.do(func() {
		id, own := strings.CutPrefix(key, SidecarTeamAccessOwn+":")
		if !own || id == self.current().roleId {
			return
		}
		self.leaveRole()
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamRoleEditState) {
			state.roleId = id
			self.show(state)
		})
	})
}

// Closes the role's page. A new role without a name is gone, and so are rights that
// were set and not signed; the rest stays in the draft.
func (self *SidecarTeamRoleEditViewController) LeaveRole() {
	self.do(self.leaveRole)
}

func (self *SidecarTeamRoleEditViewController) leaveRole() {
	// what was asked of the page that is left, a new role among it
	self.waiting = nil
	self.dropRights()
	sidecarViewSet(self.sidecarView, func(state *sidecarTeamRoleEditState) {
		if entry := state.entry(); entry != nil && entry.role == nil && strings.TrimSpace(entry.fields.name) == "" && !self.changes.saving() {
			self.changes.redraft(state, state.draft.undoRole(state.roleId))
		}
		state.roleId, state.errorId, state.chosenRights, state.chosenHolders = "", "", nil, nil
		self.show(state)
	})
}

// Ends the controller, and leaves the role that is open.
func (self *SidecarTeamRoleEditViewController) Close() {
	self.do(self.leaveRole)
	self.sidecarView.Close()
}

// Changes what the draft says of the open role, unless the draft removes it.
func (self *SidecarTeamRoleEditViewController) setFields(set func(fields *sidecarTeamOwnRoleFields)) {
	self.edit(func(state *sidecarTeamRoleEditState, entry *sidecarTeamOwnRoleEntry) {
		if entry.mark == SidecarTeamRulesMarkRemoved || entry.mark == SidecarTeamRulesMarkConflict {
			return
		}
		fields := *entry.fields
		if set(&fields); fields == *entry.fields || !fields.forPeople && !fields.forDevices {
			return
		}
		if entry.fields.forPeople && !fields.forPeople && len(state.book.rightsOf(state.roleId).memberIds) != 0 {
			state.errorId = SidecarTeamRoleHasRights
			return
		}
		self.changes.redraft(state, state.draft.setRole(entry, &fields))
	})
}

func (self *SidecarTeamRoleEditViewController) SetName(name string) {
	self.setFields(func(fields *sidecarTeamOwnRoleFields) { fields.name = name })
}

// Sets whether people can be in the role. A role for nobody and nothing is none, so the
// last of the two stays on.
func (self *SidecarTeamRoleEditViewController) SetForPeople(on bool) {
	self.setFields(func(fields *sidecarTeamOwnRoleFields) { fields.forPeople = on })
}

// Sets whether devices can have the role, as SetForPeople.
func (self *SidecarTeamRoleEditViewController) SetForDevices(on bool) {
	self.setFields(func(fields *sidecarTeamOwnRoleFields) { fields.forDevices = on })
}

// Gives the role a range of size addresses, one of RangeSizes, or none for 0.
func (self *SidecarTeamRoleEditViewController) SetRangeSize(size int64) {
	sizes := sidecarTeamRangeSizes()
	known := size == 0
	for i := range sizes.Len() {
		known = known || sizes.Get(i) == size
	}
	if known {
		self.setFields(func(fields *sidecarTeamOwnRoleFields) { fields.rangeSize = size })
	}
}

// Takes the role out of the draft: one that is saved goes with the next save. A role
// that still has rights stays, and ErrorId says so.
func (self *SidecarTeamRoleEditViewController) RemoveRole() {
	self.edit(func(state *sidecarTeamRoleEditState, entry *sidecarTeamOwnRoleEntry) {
		rights := state.book.rightsOf(state.roleId)
		if len(rights.rights) != 0 || len(rights.memberIds) != 0 {
			state.errorId = SidecarTeamRoleHasRights
			return
		}
		self.changes.redraft(state, state.draft.removeRole(entry))
	})
}

// Takes back what the draft does with the role: its removal, its changes, and a
// conflict with somebody else's removal of it.
func (self *SidecarTeamRoleEditViewController) RestoreRole() {
	self.edit(func(state *sidecarTeamRoleEditState, entry *sidecarTeamOwnRoleEntry) {
		if entry.mark != SidecarTeamRulesMarkAdded {
			self.changes.redraft(state, state.draft.undoRole(state.roleId))
		}
	})
}

// The snapshot now.
func (self *SidecarTeamRoleEditViewController) GetSnapshot() *SidecarTeamRoleEditSnapshot {
	state, nowVersion, _ := self.since(0)
	snapshot := &SidecarTeamRoleEditSnapshot{
		Version:      nowVersion,
		Read:         sidecarTeamAccessReadState(&state.read, &state.teamRead, state.facts),
		ErrorId:      state.errorId,
		EditReasonId: sidecarTeamRulesEditReason(state.facts, state.book),
		Role:         state.role,
		Rights:       state.rightRows,
		RightHolders: state.rightHolders,
		RightsMoved:  state.rightsMoved,
		RightsChange: state.rights.snapshot(state.book),
		TurnOn:       state.turnOn.snapshot(state.book),
		Draft:        sidecarTeamRulesDraftState(state.facts, state.book, &state.laid),
	}
	if snapshot.Rights == nil {
		snapshot.Rights, snapshot.RightHolders = &SidecarTeamRoleRightList{}, &SidecarTeamRightHolderList{}
	}
	if state.change != nil {
		snapshot.Change = state.change.shown
	}
	return snapshot
}
