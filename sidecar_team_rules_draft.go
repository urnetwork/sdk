//go:build !ios_extension

package sdk

// sidecar_team_rules_draft.go -- what a person has changed in the Team's access
// rules and not saved (DESIGN-UI.md's TM6 and TM7; owner decision 1286).
//
//   - The draft is the edits and not a policy. The list is laid out from the rules
//     in force with the edits in them, so a policy that somebody else saved shows
//     at once, with the person's edits still in it.
//   - An edit names its rule by the exact text that the policy had. A rule that
//     somebody changed or took out meanwhile is found no more: the edit is then a
//     conflict, listed beside the rule as it is now, and the person takes it back
//     or keeps it as a rule of its own.
//   - A person has one draft of the whole policy, since the policy is one document
//     and one signature: what they change on the rules' page and in a group is
//     reviewed and saved together (D-UI-65). It stays in memory while the app runs,
//     with or without a connection. Nothing of it is signed or sent before it was
//     shown as a change (sidecar_team_rules_change.go).
//   - The order of rules says nothing about access. A rule is moved to where
//     people look for it.

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
)

// What the draft does with a rule or a person (MarkId), "" for one as it is in
// force.
const (
	SidecarTeamRulesMarkAdded   = "added"
	SidecarTeamRulesMarkChanged = "changed"
	SidecarTeamRulesMarkRemoved = "removed"
	SidecarTeamRulesMarkMoved   = "moved"
	// somebody else changed this rule meanwhile, so what the person did to it can't be
	// saved as it is
	SidecarTeamRulesMarkConflict = "conflict"
)

// A draft as a page shows it: the same one on every page about the Team's policy.
type SidecarTeamRulesDraftState struct {
	// how many rules and people it changes, 0 for no draft, and how many of them are
	// conflicts
	EditCount     int64 `json:"edit_count"`
	ConflictCount int64 `json:"conflict_count"`
	// why it can't be reviewed now, "" where it can: SidecarTeamRulesMarkConflict while
	// a conflict stands, SidecarTeamRulesRoleName while a role has no name that can be
	// saved, or as EditReasonId says, offline too
	ReviewReasonId string `json:"review_reason_id"`
}

// The most edits of one draft, as the core takes them.
const sidecarTeamRulesEditLimit = 500

// The longest that a permission under a request rule can last, where it has no end
// (SidecarTeamRuleEditor.MaxDurationMillis).
const SidecarTeamRuleNoEnd int64 = int64(250 * 365 * 24 * time.Hour / time.Millisecond)

// What an edit does, the core's own words (sidecar.AclPolicyEdit).
const (
	sidecarTeamRulesEditAdd          = "rule_add"
	sidecarTeamRulesEditSet          = "rule_set"
	sidecarTeamRulesEditRemove       = "rule_remove"
	sidecarTeamRulesEditMove         = "rule_move"
	sidecarTeamRulesEditPersonAdd    = "person_add"
	sidecarTeamRulesEditPersonRemove = "person_remove"
	sidecarTeamRulesEditPersonDrop   = "person_drop"
	sidecarTeamRulesEditCheckRemove  = "check_remove"
	sidecarTeamRulesEditStart        = "start"
	sidecarTeamRulesEditRoleAdd      = "role_add"
	sidecarTeamRulesEditRoleSet      = "role_set"
	sidecarTeamRulesEditRoleRemove   = "role_remove"
)

// A rule as the person writes it, each list as DESIGN §8.4 writes its entries.
// Immutable.
type sidecarTeamRuleFields struct {
	name          string
	note          string
	from          []string
	to            []string
	allow         []string
	ports         []string
	via           []string
	expiresMillis int64
	approvers     []string
	approverCount int64
	maxMillis     int64
}

func (self *sidecarTeamAccessRule) fields() *sidecarTeamRuleFields {
	return &sidecarTeamRuleFields{
		name: self.name, note: self.note, from: self.from, to: self.to, allow: self.allow, ports: self.ports, via: self.via,
		expiresMillis: self.expiresMillis, approvers: self.approvers, approverCount: self.approverCount, maxMillis: self.maxMillis,
	}
}

func sidecarTeamRulesSameTexts(a []string, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(text string) bool { return !slices.Contains(b, text) })
}

// Whether both say the same, in whatever order.
func (self *sidecarTeamRuleFields) equal(other *sidecarTeamRuleFields) bool {
	return self.name == other.name && self.note == other.note && self.expiresMillis == other.expiresMillis &&
		self.approverCount == other.approverCount && self.maxMillis == other.maxMillis &&
		sidecarTeamRulesSameTexts(self.from, other.from) && sidecarTeamRulesSameTexts(self.to, other.to) &&
		sidecarTeamRulesSameTexts(self.allow, other.allow) && sidecarTeamRulesSameTexts(self.ports, other.ports) &&
		sidecarTeamRulesSameTexts(self.via, other.via) && sidecarTeamRulesSameTexts(self.approvers, other.approvers)
}

// The field's list, nil for a field that is none.
func (self *sidecarTeamRuleFields) texts(fieldId string) *[]string {
	switch fieldId {
	case SidecarTeamRuleFieldFrom:
		return &self.from
	case SidecarTeamRuleFieldTo:
		return &self.to
	case SidecarTeamRuleFieldAllow:
		return &self.allow
	case SidecarTeamRuleFieldPorts:
		return &self.ports
	case SidecarTeamRuleFieldVia:
		return &self.via
	case SidecarTeamRuleFieldApprovers:
		return &self.approvers
	}
	return nil
}

// A rule of the policy as an edit names it: its exact text, with its place among
// the rules of its kind for one that is written twice. Or a rule that the draft
// adds, by its edit's id.
type sidecarTeamRuleAt struct {
	index   int
	text    string
	addedId int64
}

// One edit. Immutable.
type sidecarTeamRulesEdit struct {
	id int64
	// the same in every version of the edit, and in no other one: a draft that is begun
	// anew gives its ids again
	serial int64
	act    string
	kind   string
	at     sidecarTeamRuleAt
	// what a new or changed rule says, and what a removed one said
	fields *sidecarTeamRuleFields
	// the rule that a new or moved one goes below, nil for the start of the list.
	// atEnd puts a new one last
	after *sidecarTeamRuleAt
	atEnd bool
	// a group's person: the group's key, or an own role's that has no group in the
	// policy yet, and the member behind the address
	group    string
	email    string
	memberId string
	// one line of a test of the policy
	list  string
	check string
	// an own role as the person has it (sidecar_team_own_roles.go), and as it is sent
	role *sidecarTeamOwnRoleFields
	own  *sidecarTeamOwnRole
}

// What a person changed. Immutable; nil is none.
type sidecarTeamRulesDraft struct {
	edits  []*sidecarTeamRulesEdit
	nextId int64
}

// One rule as the list shows it.
type sidecarTeamRuleEntry struct {
	// the rule in force, nil for one that the draft adds and for a conflict
	rule *sidecarTeamAccessRule
	// of a rule that the draft adds, or of a conflict
	edit   *sidecarTeamRulesEdit
	kind   string
	fields *sidecarTeamRuleFields
	mark   string
	// how the draft's edits name the rule, where it stood elsewhere as they were made
	named []sidecarTeamRuleAt
}

// Names an entry to the page: a rule by its id, an edit by its own.
func (self *sidecarTeamRuleEntry) key() string {
	if self.edit != nil {
		return fmt.Sprintf("draft:%d", self.edit.id)
	}
	return self.rule.id
}

func (self *sidecarTeamRuleEntry) at() sidecarTeamRuleAt {
	if self.edit != nil && self.edit.act == sidecarTeamRulesEditAdd {
		return sidecarTeamRuleAt{addedId: self.edit.id}
	}
	if self.edit != nil {
		return self.edit.at
	}
	return sidecarTeamRuleAt{index: int(self.rule.number) - 1, text: self.rule.text}
}

func (self *sidecarTeamRulesDraft) empty() bool {
	return self == nil || len(self.edits) == 0
}

// The entry as its row, before it is known where it can go.
func (self *sidecarTeamRuleEntry) row() *SidecarTeamAccessRuleRow {
	rule := sidecarTeamAccessRule{kind: self.kind}
	if self.rule != nil {
		rule = *self.rule
	}
	if fields := self.fields; fields != nil {
		if rule.expiresMillis != fields.expiresMillis {
			rule.expired = 0 < fields.expiresMillis && fields.expiresMillis <= time.Now().UnixMilli()
		}
		rule.name, rule.note, rule.from, rule.to, rule.allow, rule.ports, rule.via = fields.name, fields.note, fields.from, fields.to, fields.allow, fields.ports, fields.via
		rule.expiresMillis, rule.approvers, rule.approverCount, rule.maxMillis = fields.expiresMillis, fields.approvers, fields.approverCount, fields.maxMillis
	}
	row := rule.row()
	row.Key, row.MarkId = self.key(), self.mark
	if self.mark == SidecarTeamRulesMarkConflict {
		if row.WantedId = SidecarTeamRulesMarkChanged; self.edit.act == sidecarTeamRulesEditRemove {
			row.WantedId = SidecarTeamRulesMarkRemoved
		}
	}
	return row
}

// Whether both are one rule, as the policy or the draft has it now.
func (self *sidecarTeamRuleEntry) is(other *sidecarTeamRuleEntry) bool {
	a, b := self.at(), other.at()
	if a.addedId != 0 && b.addedId != 0 {
		return self.edit.serial == other.edit.serial
	}
	return a.addedId == b.addedId && a.text == b.text
}

// Whether the entry's rule can be moved or changed: it is in the policy, or will be.
func (self *sidecarTeamRuleEntry) stands() bool {
	return self.mark != SidecarTeamRulesMarkRemoved && self.mark != SidecarTeamRulesMarkConflict
}

// The rules in force with the draft in them: those that give access, then those
// that let people ask, and how many conflicts there are. A conflict stands where
// its rule was.
func (self *sidecarTeamRulesDraft) lay(rules []*sidecarTeamAccessRule) ([]*sidecarTeamRuleEntry, int) {
	lists := map[string][]*sidecarTeamRuleEntry{}
	first := map[string]map[string]*sidecarTeamRuleEntry{SidecarTeamAccessRuleGrant: {}, SidecarTeamAccessRuleRequest: {}}
	placed := map[string][]*sidecarTeamRuleEntry{}
	for _, rule := range rules {
		entry := &sidecarTeamRuleEntry{rule: rule, kind: rule.kind}
		lists[rule.kind] = append(lists[rule.kind], entry)
		if !self.empty() && first[rule.kind] != nil && first[rule.kind][rule.text] == nil {
			first[rule.kind][rule.text] = entry
		}
	}
	if self.empty() {
		return slices.Concat(lists[SidecarTeamAccessRuleGrant], lists[SidecarTeamAccessRuleRequest]), 0
	}
	for kind, list := range lists {
		placed[kind] = slices.Clone(list)
	}
	added := map[int64]*sidecarTeamRuleEntry{}
	find := func(kind string, at *sidecarTeamRuleAt) *sidecarTeamRuleEntry {
		if at.addedId != 0 {
			return added[at.addedId]
		}
		if at.text == "" {
			return nil
		}
		if list := placed[kind]; 0 <= at.index && at.index < len(list) && list[at.index].rule.text == at.text {
			return list[at.index]
		}
		return first[kind][at.text]
	}
	// the rule that an edit is about, which knows from then on how the edit names it
	about := func(edit *sidecarTeamRulesEdit) *sidecarTeamRuleEntry {
		entry := find(edit.kind, &edit.at)
		if entry != nil && entry.at() != edit.at {
			entry.named = append(entry.named, edit.at)
		}
		return entry
	}
	// right below what after names, and the list's end for a rule that is gone
	below := func(kind string, after *sidecarTeamRuleAt) int {
		if after == nil {
			return 0
		}
		if entry := find(kind, after); entry != nil {
			return slices.Index(lists[kind], entry) + 1
		}
		return -1
	}
	conflictCount := 0
	for _, edit := range self.edits {
		list := lists[edit.kind]
		switch edit.act {
		case sidecarTeamRulesEditAdd:
			entry := &sidecarTeamRuleEntry{edit: edit, kind: edit.kind, fields: edit.fields, mark: SidecarTeamRulesMarkAdded}
			added[edit.id] = entry
			place := len(list)
			if !edit.atEnd {
				if at := below(edit.kind, edit.after); 0 <= at {
					place = at
				}
			}
			lists[edit.kind] = slices.Insert(list, place, entry)
		case sidecarTeamRulesEditSet, sidecarTeamRulesEditRemove:
			entry := about(edit)
			if entry == nil {
				conflictCount += 1
				entry = &sidecarTeamRuleEntry{edit: edit, kind: edit.kind, fields: edit.fields, mark: SidecarTeamRulesMarkConflict}
				lists[edit.kind] = slices.Insert(list, min(edit.at.index, len(list)), entry)
				continue
			}
			if edit.act == sidecarTeamRulesEditRemove {
				entry.mark = SidecarTeamRulesMarkRemoved
			} else {
				entry.fields, entry.mark = edit.fields, SidecarTeamRulesMarkChanged
			}
		case sidecarTeamRulesEditMove:
			entry, to := about(edit), below(edit.kind, edit.after)
			if entry == nil || to < 0 {
				// what it was moved by is gone, and where a rule stands gives nobody anything
				continue
			}
			from := slices.Index(list, entry)
			if to == from || to == from+1 {
				continue
			}
			list = slices.Delete(list, from, from+1)
			if from < to {
				to -= 1
			}
			lists[edit.kind] = slices.Insert(list, to, entry)
			if entry.mark == "" {
				entry.mark = SidecarTeamRulesMarkMoved
			}
		}
	}
	return slices.Concat(lists[SidecarTeamAccessRuleGrant], lists[SidecarTeamAccessRuleRequest]), conflictCount
}

// The draft with its edits as edited makes them of the ones held.
func (self *sidecarTeamRulesDraft) with(edited func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit) *sidecarTeamRulesDraft {
	next := &sidecarTeamRulesDraft{nextId: 1}
	if self != nil {
		next.nextId, next.edits = self.nextId, slices.Clone(self.edits)
	}
	next.edits = edited(next.edits)
	return next
}

var sidecarTeamRulesEditSerial atomic.Int64

// The draft with edit at its end, under an id of its own.
func (self *sidecarTeamRulesDraft) add(edit sidecarTeamRulesEdit) *sidecarTeamRulesDraft {
	next := self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit { return edits })
	if edit.id = next.nextId; edit.serial == 0 {
		edit.serial = sidecarTeamRulesEditSerial.Add(1)
	}
	next.nextId += 1
	next.edits = append(next.edits, &edit)
	return next
}

// Whether the edit is about entry's rule.
func (self *sidecarTeamRulesEdit) of(entry *sidecarTeamRuleEntry) bool {
	at := entry.at()
	if at.addedId != 0 {
		return self.id == at.addedId || self.at.addedId == at.addedId
	}
	return self.kind == entry.kind && self.at.text != "" && (self.at == at || slices.Contains(entry.named, self.at))
}

// The draft with entry's rule saying fields: no edit where that is what the policy
// says.
func (self *sidecarTeamRulesDraft) set(entry *sidecarTeamRuleEntry, fields *sidecarTeamRuleFields) *sidecarTeamRulesDraft {
	at := entry.at()
	if at.addedId != 0 {
		return self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
			for i, edit := range edits {
				if edit.id == at.addedId {
					changed := *edit
					changed.fields = fields
					edits[i] = &changed
				}
			}
			return edits
		})
	}
	without := self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
		return slices.DeleteFunc(edits, func(edit *sidecarTeamRulesEdit) bool {
			return edit.of(entry) && edit.act != sidecarTeamRulesEditMove
		})
	})
	if entry.rule != nil && entry.rule.fields().equal(fields) {
		return without
	}
	return without.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditSet, kind: entry.kind, at: at, fields: fields})
}

// The draft without what it does to entry's rule. A rule that it added is gone, and
// those that stood below it are where it was.
func (self *sidecarTeamRulesDraft) undo(entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
	at := entry.at()
	return self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
		if at.addedId != 0 {
			for i, edit := range edits {
				if edit.after != nil && edit.after.addedId == at.addedId {
					moved := *edit
					moved.after, moved.atEnd = entry.edit.after, entry.edit.atEnd
					edits[i] = &moved
				}
			}
		}
		return slices.DeleteFunc(edits, func(edit *sidecarTeamRulesEdit) bool {
			return edit.of(entry) && (entry.mark != SidecarTeamRulesMarkConflict || edit.id == entry.edit.id)
		})
	})
}

// The draft without entry's rule.
func (self *sidecarTeamRulesDraft) remove(entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
	next := self.undo(entry)
	if entry.rule == nil {
		return next
	}
	return next.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditRemove, kind: entry.kind, at: entry.at(), fields: entry.rule.fields()})
}

// The draft with entry's rule right below the one that after names, nil for the
// first place. Moves in a row of one rule are one. rules are those in force: a rule
// that is back where it was has not moved.
func (self *sidecarTeamRulesDraft) move(entry *sidecarTeamRuleEntry, after *sidecarTeamRuleAt, rules []*sidecarTeamAccessRule) *sidecarTeamRulesDraft {
	at := entry.at()
	next := self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
		if last := len(edits) - 1; 0 <= last && edits[last].act == sidecarTeamRulesEditMove && edits[last].of(entry) {
			return edits[:last]
		}
		return edits
	})
	moved := next.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditMove, kind: entry.kind, at: at, after: after})
	keys := func(draft *sidecarTeamRulesDraft) []string {
		entries, _ := draft.lay(rules)
		keys := make([]string, len(entries))
		for i, entry := range entries {
			keys[i] = entry.key()
		}
		return keys
	}
	if slices.Equal(keys(next), keys(moved)) {
		return next
	}
	return moved
}

// The draft with a conflict's rule as a rule of its own, below everything of its
// kind.
func (self *sidecarTeamRulesDraft) keep(entry *sidecarTeamRuleEntry) *sidecarTeamRulesDraft {
	next := self.undo(entry)
	if entry.edit.act == sidecarTeamRulesEditRemove {
		return next
	}
	return next.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditAdd, kind: entry.kind, fields: entry.fields, atEnd: true})
}

// The edit of person in group, nil for none.
func (self *sidecarTeamRulesDraft) personEdit(group string, email string) *sidecarTeamRulesEdit {
	if self == nil {
		return nil
	}
	for _, edit := range self.edits {
		if edit.group == group && strings.EqualFold(edit.email, email) {
			return edit
		}
	}
	return nil
}

// The draft with the person in group or not, as in force says it is now.
func (self *sidecarTeamRulesDraft) person(group string, email string, memberId string, in bool, inForce bool) *sidecarTeamRulesDraft {
	next := self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
		return slices.DeleteFunc(edits, func(edit *sidecarTeamRulesEdit) bool {
			return edit.group == group && strings.EqualFold(edit.email, email)
		})
	})
	if in == inForce {
		return next
	}
	act := sidecarTeamRulesEditPersonRemove
	if in {
		act = sidecarTeamRulesEditPersonAdd
	}
	return next.add(sidecarTeamRulesEdit{act: act, group: group, email: email, memberId: memberId})
}

// How many rules and people the draft changes, as the pages mark them, with the
// repairs of a blocked change.
func (self *sidecarTeamRulesDraft) count(entries []*sidecarTeamRuleEntry) int64 {
	if self.empty() {
		return 0
	}
	count := int64(0)
	for _, entry := range entries {
		if entry.mark != "" {
			count += 1
		}
	}
	for _, edit := range self.edits {
		if edit.kind == "" {
			count += 1
		}
	}
	return count
}

// The edits as the core takes them, a removal after everything that names the rule
// it takes out, and without the moves that a policy of somebody else's made
// pointless.
func (self *sidecarTeamRulesDraft) sent(rules []*sidecarTeamAccessRule) []*sidecarTeamRulesEdit {
	if self.empty() {
		return nil
	}
	texts := map[string]bool{}
	for _, rule := range rules {
		texts[sidecarTeamRuleTextKey(rule.kind, rule.text)] = true
	}
	stands := func(edit *sidecarTeamRulesEdit, at *sidecarTeamRuleAt) bool {
		return at == nil || at.addedId != 0 || texts[sidecarTeamRuleTextKey(edit.kind, at.text)]
	}
	edits, removals := []*sidecarTeamRulesEdit{}, []*sidecarTeamRulesEdit{}
	for _, edit := range self.edits {
		switch {
		case edit.act == sidecarTeamRulesEditRemove:
			removals = append(removals, edit)
		case edit.act == sidecarTeamRulesEditMove && !(stands(edit, &edit.at) && stands(edit, edit.after)):
		default:
			edits = append(edits, edit)
		}
	}
	return append(edits, removals...)
}

// What a save puts into the policy. Immutable.
type sidecarTeamRulesSave struct {
	edits []*sidecarTeamRulesEdit
	// the exact text that the policy has then of each rule that they add or change, by
	// the edit's serial
	texts map[int64]string
}

// The draft without what save put into the policy. What another page changed meanwhile
// of a rule or a role that it added is a change of the one that the policy has now, so
// that nothing is added twice, and an edit of a rule that it changed names the rule as
// it is now. Where a rule stood below one that was added, it is the last of its kind.
func (self *sidecarTeamRulesDraft) without(save *sidecarTeamRulesSave) *sidecarTeamRulesDraft {
	// by the edit's serial, and the ids that a draft names them by
	added, addedIds := map[int64]*sidecarTeamRulesEdit{}, map[int64]bool{}
	rewritten, roles := map[string]*sidecarTeamRulesEdit{}, map[string]*sidecarTeamRulesEdit{}
	for _, edit := range save.edits {
		switch {
		case edit.act == sidecarTeamRulesEditAdd:
			added[edit.serial], addedIds[edit.id] = edit, true
		case edit.act == sidecarTeamRulesEditSet && save.texts[edit.serial] != "":
			rewritten[sidecarTeamRuleTextKey(edit.kind, edit.at.text)] = edit
		case edit.act == sidecarTeamRulesEditRoleAdd:
			roles[edit.role.id] = edit
		}
	}
	return self.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
		for _, edit := range edits {
			switch {
			case added[edit.serial] == nil:
				// a rule of a draft begun since can have the id
				delete(addedIds, edit.id)
			case edit.act == sidecarTeamRulesEditAdd:
				addedIds[edit.id] = true
			}
		}
		kept := edits[:0]
		for _, edit := range edits {
			if slices.Contains(save.edits, edit) || addedIds[edit.at.addedId] {
				continue
			}
			next := *edit
			if saved := rewritten[sidecarTeamRuleTextKey(edit.kind, edit.at.text)]; saved != nil {
				if edit.act == sidecarTeamRulesEditSet && edit.fields.equal(saved.fields) {
					continue
				}
				next.at.text = save.texts[saved.serial]
			}
			if after := edit.after; after != nil {
				if addedIds[after.addedId] {
					if edit.act == sidecarTeamRulesEditMove {
						continue
					}
					next.after, next.atEnd = nil, true
				} else if saved := rewritten[sidecarTeamRuleTextKey(edit.kind, after.text)]; saved != nil {
					next.after = &sidecarTeamRuleAt{index: after.index, text: save.texts[saved.serial]}
				}
			}
			switch saved := added[edit.serial]; {
			case edit.act == sidecarTeamRulesEditAdd && saved != nil:
				text := save.texts[saved.serial]
				if text == "" || edit.fields.equal(saved.fields) {
					continue
				}
				kept = slices.DeleteFunc(kept, func(before *sidecarTeamRulesEdit) bool {
					return before.act == sidecarTeamRulesEditSet && before.kind == edit.kind && before.at.text == text
				})
				next.act, next.at, next.after, next.atEnd = sidecarTeamRulesEditSet, sidecarTeamRuleAt{text: text}, nil, false
			case edit.act == sidecarTeamRulesEditRoleAdd && roles[edit.role.id] != nil:
				if *edit.role == *roles[edit.role.id].role {
					continue
				}
				next.act = sidecarTeamRulesEditRoleSet
			}
			if next != *edit {
				edit = &next
			}
			kept = append(kept, edit)
		}
		return kept
	})
}

// Names a rule by its kind and exact text.
func sidecarTeamRuleTextKey(kind string, text string) string {
	return kind + "\x00" + text
}

// The drafts that a Sidecar holds while the app runs, by member. Safe for
// concurrent use; the zero value holds none.
type sidecarTeamRulesDrafts struct {
	stateLock sync.Mutex
	drafts    map[string]*sidecarTeamRulesDraft
	// what saves added, by the edit's serial: a page can have such a rule open still
	added     map[int64]*sidecarTeamRulesAdded
	listeners *connect.CallbackList[func()]
}

// A rule that a save added, with the text that the policy has of it.
type sidecarTeamRulesAdded struct {
	edit *sidecarTeamRulesEdit
	text string
}

func (self *sidecarTeamRulesDrafts) callbacks() *connect.CallbackList[func()] {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.listeners == nil {
		self.listeners = connect.NewCallbackList[func()]()
	}
	return self.listeners
}

// Hears a draft change on any page, until the answer closes.
func (self *sidecarTeamRulesDrafts) listen(changed func()) Sub {
	callbacks := self.callbacks()
	callbackId := callbacks.Add(changed)
	return newSub(func() { callbacks.Remove(callbackId) })
}

func (self *sidecarTeamRulesDrafts) get(key string) *sidecarTeamRulesDraft {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.drafts[key]
}

func (self *sidecarTeamRulesDrafts) change(change func(drafts map[string]*sidecarTeamRulesDraft)) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.drafts == nil {
			self.drafts = map[string]*sidecarTeamRulesDraft{}
		}
		change(self.drafts)
	}()
	for _, changed := range self.callbacks().Get() {
		changed()
	}
}

// Takes what save put into the policy out of the draft under key. What the person
// changed on another page meanwhile stays.
func (self *sidecarTeamRulesDrafts) saved(key string, save *sidecarTeamRulesSave) {
	if len(save.edits) == 0 {
		return
	}
	self.change(func(drafts map[string]*sidecarTeamRulesDraft) { self.takeOutWithLock(key, save) })
}

func (self *sidecarTeamRulesDrafts) takeOutWithLock(key string, save *sidecarTeamRulesSave) {
	for _, edit := range save.edits {
		if edit.act == sidecarTeamRulesEditAdd {
			if self.added == nil {
				self.added = map[int64]*sidecarTeamRulesAdded{}
			}
			self.added[edit.serial] = &sidecarTeamRulesAdded{edit: edit, text: save.texts[edit.serial]}
		}
	}
	held := self.drafts[key]
	if held.empty() {
		return
	}
	if self.drafts[key] = held.without(save); self.drafts[key].empty() {
		delete(self.drafts, key)
	}
}

// What saves put into the policy of the rules that draft adds, nil for none: a page can
// change its draft before it hears of a save.
func (self *sidecarTeamRulesDrafts) addedWithLock(draft *sidecarTeamRulesDraft) *sidecarTeamRulesSave {
	if draft.empty() {
		return nil
	}
	save := &sidecarTeamRulesSave{texts: map[int64]string{}}
	for _, edit := range draft.edits {
		if added := self.added[edit.serial]; added != nil && edit.act == sidecarTeamRulesEditAdd {
			save.edits = append(save.edits, added.edit)
			save.texts[edit.serial] = added.text
		}
	}
	if len(save.edits) == 0 {
		return nil
	}
	return save
}

// Keeps draft under key, or forgets the one there where it says nothing.
func (self *sidecarTeamRulesDrafts) keep(key string, draft *sidecarTeamRulesDraft) {
	self.change(func(drafts map[string]*sidecarTeamRulesDraft) {
		if added := self.addedWithLock(draft); added != nil {
			draft = draft.without(added)
		}
		if draft.empty() {
			delete(drafts, key)
		} else {
			drafts[key] = draft
		}
	})
}
