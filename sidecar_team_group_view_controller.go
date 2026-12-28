//go:build !ios_extension

package sdk

// sidecar_team_group_view_controller.go -- the people of one group of the Team's
// access policy, opened from the group's page (DESIGN-UI.md's TM6; DESIGN §8.4;
// owner decision 1286).
//
//   - Who may change the policy adds and removes people of the Team by address. What
//     they change goes into the one draft of the policy
//     (sidecar_team_rules_draft.go), so it is reviewed and saved with the rules that
//     they changed (sidecar_team_rules_change.go).
//   - A group that an identity provider keeps is the provider's: its people are
//     shown, and nobody changes them here.
//   - Somebody who left the Team can still stand in a group. No policy is saved with
//     them in it, so the review offers to take them out everywhere.

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamGroupViewListener interface {
	TeamGroupChanged()
}

// One person of the group.
type SidecarTeamGroupPersonRow struct {
	// what the calls take
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Email   string `json:"email"`
	// "" for an address that is nobody's in the Team
	MemberId string `json:"member_id"`
	Me       bool   `json:"me"`
	// in the Team no more
	Gone bool `json:"gone"`
	// SidecarTeamRulesMarkAdded or SidecarTeamRulesMarkRemoved where the draft does so,
	// else ""
	MarkId string `json:"mark_id"`
	// SidecarTeamAddressUnconfirmed where the server's list of the Team doesn't say that
	// the address is this person's, else ""
	AddressId string `json:"address_id"`
}

type SidecarTeamGroupPersonRowList struct {
	exportedList[*SidecarTeamGroupPersonRow]
}

func (self *SidecarTeamGroupPersonRow) rowKey() string {
	return self.Key
}

func (self *SidecarTeamGroupPersonRow) rowVersion() *int64 {
	return &self.Version
}

// The page as it is now.
type SidecarTeamGroupSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the group, nil once the policy has it no more
	Role *SidecarTeamAccessChoice `json:"role"`
	// why the person can't change who is in it, "" where they can:
	// SidecarTeamRuleProblemDirectory for a group that an identity provider keeps, else
	// as SidecarTeamRulesSnapshot.EditReasonId
	EditReasonId string `json:"edit_reason_id"`
	// the whole policy's
	Draft *SidecarTeamRulesDraftState `json:"draft"`

	Query string                         `json:"query"`
	List  *SidecarListWindow             `json:"list"`
	Rows  *SidecarTeamGroupPersonRowList `json:"rows"`

	// the first people of the Team who are not in the group and have the query in
	// their address, and whether there are more. AddPerson takes one's Name
	ChoiceQuery string                   `json:"choice_query"`
	Choices     *SidecarTeamRulePartList `json:"choices"`
	MoreChoices bool                     `json:"more_choices"`
	// why the last address was not added, nil for nothing
	Problem *SidecarTeamRuleProblem `json:"problem"`

	Change *SidecarTeamRulesChange `json:"change"`
}

type sidecarTeamGroupState struct {
	read     sidecarRead
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	book     *sidecarTeamAccessBook

	query       string
	limit       int
	rows        sidecarWindow[SidecarTeamGroupPersonRow]
	choiceQuery string
	choices     *SidecarTeamRulePartList
	moreChoices bool
	problem     *SidecarTeamRuleProblem

	draft  *sidecarTeamRulesDraft
	change *sidecarTeamRulesChangeState
	laid   sidecarTeamRulesLaid
}

// The controller. Safe for concurrent use.
type SidecarTeamGroupViewController struct {
	*sidecarView[sidecarTeamGroupState]
	key string

	// the goroutine's own
	reading   *sidecarTeamAccessReading[sidecarTeamGroupState]
	rowKeeper sidecarRowKeeper[SidecarTeamGroupPersonRow]
	changes   *sidecarTeamRulesChanger[sidecarTeamGroupState]
}

// The people of the group with roleKey, a role's row's Key, in the Team of the
// person signed in to api. An own role's Key opens its people, also of one that is only
// in the draft. Close it with the screen.
func (self *Sidecar) OpenTeamGroupViewController(api *Api, roleKey string) *SidecarTeamGroupViewController {
	source := newSidecarTeamViewSource(self, api)
	return newSidecarTeamGroupViewController(self.ctx, source, source, newSidecarViewPersonMember(self, api), &self.teamRulesDrafts, roleKey)
}

func newSidecarTeamGroupViewController(ctx context.Context, source sidecarTeamAccessSource, writer sidecarTeamRulesWriter, member sidecarViewMember,
	drafts *sidecarTeamRulesDrafts, roleKey string,
) *SidecarTeamGroupViewController {
	self := &SidecarTeamGroupViewController{key: roleKey}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamGroupState{limit: sidecarTeamAccessPageRowCount}, sidecarViewHooks[sidecarTeamGroupState]{
		member: member,
		left: func(state *sidecarTeamGroupState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			self.reading.start()
			self.changes.start()
		},
		stop: func() { self.changes.stop() },
	})
	self.changes = &sidecarTeamRulesChanger[sidecarTeamGroupState]{
		view: self.sidecarView, writer: writer, drafts: drafts,
		changeOf: func(state *sidecarTeamGroupState) **sidecarTeamRulesChangeState { return &state.change },
		draftOf:  func(state *sidecarTeamGroupState) **sidecarTeamRulesDraft { return &state.draft },
		bookOf:   func(state *sidecarTeamGroupState) *sidecarTeamAccessBook { return state.book },
		factsOf:  func(state *sidecarTeamGroupState) *sidecarTeamFacts { return state.facts },
		show:     self.show,
		refresh:  func() { self.reading.refresh(self.current().facts) },
	}
	self.reading = newSidecarTeamAccessReading(self.sidecarView, source,
		func(state *sidecarTeamGroupState) *sidecarRead { return &state.read },
		func(state *sidecarTeamGroupState) *sidecarRead { return &state.teamRead },
		func(state *sidecarTeamGroupState) **sidecarTeamFacts { return &state.facts },
		func(state *sidecarTeamGroupState) **sidecarTeamAccessBook { return &state.book },
		self.show, self.changes.takeUp)
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamGroupViewController) AddListener(listener SidecarTeamGroupViewListener) Sub {
	return self.listen(listener.TeamGroupChanged)
}

// The group in the policy or in the draft, nil for none, and its key among the draft's
// edits.
func (self *SidecarTeamGroupViewController) group(state *sidecarTeamGroupState) (*sidecarTeamAccessRole, string) {
	return state.laid.group(self.key)
}

func (self *SidecarTeamGroupViewController) editReason(state *sidecarTeamGroupState) string {
	reason := sidecarTeamRulesEditReason(state.facts, state.book)
	if reason != "" {
		return reason
	}
	switch group, _ := self.group(state); {
	case group == nil:
		return SidecarTeamRuleProblemGroup
	case group.directory:
		return SidecarTeamRuleProblemDirectory
	}
	return ""
}

// Works out what is shown. On the view's goroutine.
func (self *SidecarTeamGroupViewController) show(state *sidecarTeamGroupState) {
	state.laid = state.laid.of(state.book, state.draft)
	rows, matchCount := []*SidecarTeamGroupPersonRow{}, 0
	state.choices, state.moreChoices = &SidecarTeamRulePartList{}, false
	if group, key := self.group(state); group != nil {
		query, inGroup := sidecarTeamAccessQuery(state.query), map[string]bool{}
		add := func(row *SidecarTeamGroupPersonRow) {
			inGroup[row.Key] = true
			if !sidecarTeamAccessFinds(query, row.Email) {
				return
			}
			if matchCount += 1; matchCount <= state.limit {
				rows = append(rows, row)
			}
		}
		for _, person := range group.people {
			email := state.book.personEmail(person)
			row := state.book.groupPerson(email, person.memberId)
			row.Gone = !person.inTeam
			if edit := state.draft.personEdit(key, email); edit != nil && edit.act == sidecarTeamRulesEditPersonRemove {
				row.MarkId = SidecarTeamRulesMarkRemoved
			}
			add(row)
		}
		for _, edit := range state.draft.people(key) {
			if edit.act == sidecarTeamRulesEditPersonAdd && !inGroup[strings.ToLower(edit.email)] {
				row := state.book.groupPerson(edit.email, edit.memberId)
				row.MarkId = SidecarTeamRulesMarkAdded
				add(row)
			}
		}
		if self.editReason(state) == "" {
			choiceQuery := sidecarTeamAccessQuery(state.choiceQuery)
			for _, person := range state.book.people {
				if inGroup[strings.ToLower(person.email)] || !sidecarTeamAccessFinds(choiceQuery, person.email) {
					continue
				}
				if state.choices.Len() == sidecarTeamAccessChoiceCount {
					state.moreChoices = true
					break
				}
				state.choices.Add(state.book.part("user:" + person.email))
			}
		}
	}
	state.rows = self.rowKeeper.keep(&state.rows, rows, matchCount)
}

// The person's address, as the policy writes it or else as the Team has it.
func (self *sidecarTeamAccessBook) personEmail(person *sidecarTeamAccessPerson) string {
	if person.email != "" {
		return person.email
	}
	return self.emails[person.memberId]
}

func (self *sidecarTeamAccessBook) groupPerson(email string, memberId string) *SidecarTeamGroupPersonRow {
	row := &SidecarTeamGroupPersonRow{
		Key: strings.ToLower(email), Email: sidecarViewLine(email), MemberId: memberId, Me: memberId != "" && memberId == self.memberId,
	}
	if memberId != "" && len(self.sidecarTeamAccess.emails) != 0 {
		// a list that wasn't read says nothing against anybody
		row.AddressId = self.addressId(memberId, email)
	}
	return row
}

// The draft's edits of the people of group.
func (self *sidecarTeamRulesDraft) people(group string) []*sidecarTeamRulesEdit {
	if self == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(self.edits), func(edit *sidecarTeamRulesEdit) bool { return edit.group != group })
}

func (self *SidecarTeamGroupViewController) set(change func(state *sidecarTeamGroupState)) {
	self.do(func() {
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamGroupState) {
			change(state)
			self.show(state)
		})
	})
}

// Changes the draft, for who may change the group and while nothing is being saved.
func (self *SidecarTeamGroupViewController) edit(change func(state *sidecarTeamGroupState, group *sidecarTeamAccessRole, key string)) {
	self.do(func() {
		if self.changes.saving() || self.editReason(self.current()) != "" {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamGroupState) {
			state.problem = nil
			group, key := self.group(state)
			change(state, group, key)
			self.show(state)
		})
	})
}

// The person of group with key as the policy has them, with their address there, nil
// for none.
func (self *sidecarTeamAccessBook) personOf(group *sidecarTeamAccessRole, key string) (*sidecarTeamAccessPerson, string) {
	for _, person := range group.people {
		if email := self.personEmail(person); strings.ToLower(email) == key {
			return person, email
		}
	}
	return nil, key
}

// Reads the policy again, as the person asked.
func (self *SidecarTeamGroupViewController) Refresh() {
	self.do(func() { self.reading.refresh(self.current().facts) })
}

// Lists the people of the group who have query in their address; "" for all.
func (self *SidecarTeamGroupViewController) SetQuery(query string) {
	self.set(func(state *sidecarTeamGroupState) {
		state.query, state.limit = query, sidecarTeamAccessPageRowCount
	})
}

func (self *SidecarTeamGroupViewController) LoadOlder() {
	self.set(func(state *sidecarTeamGroupState) {
		if state.rows.hasOlder {
			state.limit += sidecarTeamAccessPageRowCount
		}
	})
}

// Finds people of the Team to add.
func (self *SidecarTeamGroupViewController) SetChoices(query string) {
	self.set(func(state *sidecarTeamGroupState) {
		state.choiceQuery, state.problem = query, nil
	})
}

// Puts a person of the Team into the group, by their address. Another address is
// Problem, and changes nothing; so is one that the server's list doesn't have as this
// person's.
func (self *SidecarTeamGroupViewController) AddPerson(email string) {
	self.edit(func(state *sidecarTeamGroupState, group *sidecarTeamAccessRole, groupKey string) {
		key := strings.ToLower(strings.TrimSpace(email))
		held, address := state.book.personOf(group, key)
		memberId := state.book.memberIds[key]
		reason := ""
		switch {
		case held != nil:
			// one whom the draft took out
		case memberId == "":
			reason = SidecarTeamRuleProblemPerson
		case state.book.groupPerson(key, memberId).AddressId != "":
			reason = SidecarTeamErrorAddressUnconfirmed
		}
		if reason != "" {
			state.problem = &SidecarTeamRuleProblem{FieldId: SidecarTeamRuleFieldEmail, ReasonId: reason, Value: sidecarViewLine(email)}
			return
		}
		state.choiceQuery = ""
		self.changes.redraft(state, state.draft.person(groupKey, address, memberId, true, held != nil))
	})
}

// Takes a row's person out of the group.
func (self *SidecarTeamGroupViewController) RemovePerson(key string) {
	self.edit(func(state *sidecarTeamGroupState, group *sidecarTeamAccessRole, groupKey string) {
		held, address := state.book.personOf(group, key)
		self.changes.redraft(state, state.draft.person(groupKey, address, "", false, held != nil))
	})
}

// Takes back what the draft does with a row's person.
func (self *SidecarTeamGroupViewController) UndoPerson(key string) {
	self.edit(func(state *sidecarTeamGroupState, group *sidecarTeamAccessRole, groupKey string) {
		held, address := state.book.personOf(group, key)
		self.changes.redraft(state, state.draft.person(groupKey, address, "", held != nil, held != nil))
	})
}

// Forgets what the person changed in the policy and has not saved, here and on the
// rules' page. Also where nobody changes this group itself.
func (self *SidecarTeamGroupViewController) DiscardDraft() {
	self.do(func() {
		if self.changes.saving() {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamGroupState) {
			state.problem = nil
			self.changes.redraft(state, nil)
			self.show(state)
		})
	})
}

// Works out what the draft changes, and shows it to be confirmed.
func (self *SidecarTeamGroupViewController) Review() {
	self.do(func() {
		state := self.current()
		if sidecarTeamRulesDraftState(state.facts, state.book, &state.laid).ReviewReasonId == "" {
			self.changes.review()
		}
	})
}

// Saves the change that is shown, once.
func (self *SidecarTeamGroupViewController) ConfirmChange(id int64) {
	self.do(func() { self.changes.confirm(id) })
}

// Closes a change that is not being saved. One that was not confirmed changes
// nothing, and the draft stays.
func (self *SidecarTeamGroupViewController) CloseChange(id int64) {
	self.do(func() { self.changes.close(id) })
}

// Says yes to what the change warns of, or takes it back.
func (self *SidecarTeamGroupViewController) SetChangeUnderstood(id int64, understood bool) {
	self.do(func() { self.changes.understand(id, understood) })
}

// Takes the test with key, one of a blocked change's Failed, out of the policy too.
func (self *SidecarTeamGroupViewController) RemoveCheck(id int64, key string) {
	self.do(func() { self.changes.removeCheck(id, key) })
}

// Takes the people who left the Team, a blocked change's Departed, out of the rules
// and groups too.
func (self *SidecarTeamGroupViewController) DropDeparted(id int64) {
	self.do(func() { self.changes.dropDeparted(id) })
}

// The snapshot now, with every row.
func (self *SidecarTeamGroupViewController) GetSnapshot() *SidecarTeamGroupSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, with the rows that changed since the snapshot of version,
// which the app holds; all of them for a version that is held no more.
func (self *SidecarTeamGroupViewController) GetSnapshotSince(version int64) *SidecarTeamGroupSnapshot {
	state, nowVersion, held := self.since(version)
	var heldRows *sidecarWindow[SidecarTeamGroupPersonRow]
	if held != nil {
		heldRows = &held.rows
	}
	rows := &SidecarTeamGroupPersonRowList{}
	snapshot := &SidecarTeamGroupSnapshot{
		Version:      nowVersion,
		Read:         sidecarTeamAccessReadState(&state.read, &state.teamRead, state.facts),
		EditReasonId: self.editReason(state),
		Draft:        sidecarTeamRulesDraftState(state.facts, state.book, &state.laid),
		Query:        state.query,
		List:         sidecarListWindowOf(&state.rows, heldRows, rows.Add),
		Rows:         rows,
		ChoiceQuery:  state.choiceQuery,
		Choices:      state.choices,
		MoreChoices:  state.moreChoices,
		Problem:      state.problem,
	}
	if group, _ := self.group(state); group != nil {
		snapshot.Role = group.choice()
		if entry := state.laid.role(self.key); entry != nil {
			snapshot.Role = &SidecarTeamAccessChoice{Key: self.key, KindId: SidecarTeamAccessOwn, Name: sidecarViewLine(entry.fields.name)}
		}
	}
	if snapshot.Choices == nil {
		snapshot.Choices = &SidecarTeamRulePartList{}
	}
	if state.change != nil {
		snapshot.Change = state.change.shown
	}
	return snapshot
}
