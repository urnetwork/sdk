//go:build !ios_extension

package sdk

// sidecar_team_rules_editor.go -- one access rule as a person makes or changes it
// (DESIGN-UI.md's TM7; DESIGN §8.4, §8.5; owner decision 1286): who, what and which
// way, by choosing, and never by writing the policy.
//
//   - A field's entries are the policy's own (group:design, user:<address>, tag:db).
//     The page draws the names, and offers those of the Team that fit the field. What
//     a person writes instead is offered first where the field takes it.
//   - The core says what a field takes. Whether a group, a tag or a person of that
//     name exists, and what the rule then does, is said once the change is worked
//     out (sidecar_team_rules_change.go).
//   - What the policy says of the rule beyond these fields stays as it is, and
//     KeptKeys names it.

import (
	"slices"
	"strings"
	"time"
)

// The fields of a rule (SidecarTeamRuleProblem.FieldId, and what the calls on a
// field take).
const (
	SidecarTeamRuleFieldName        = "id"
	SidecarTeamRuleFieldNote        = "note"
	SidecarTeamRuleFieldFrom        = "src"
	SidecarTeamRuleFieldTo          = "dst"
	SidecarTeamRuleFieldAllow       = "allow"
	SidecarTeamRuleFieldPorts       = "ports"
	SidecarTeamRuleFieldVia         = "via"
	SidecarTeamRuleFieldExpires     = "expires"
	SidecarTeamRuleFieldApprovers   = "approver"
	SidecarTeamRuleFieldCount       = "approvers"
	SidecarTeamRuleFieldMaxDuration = "max_expiry"
	// of a group's page
	SidecarTeamRuleFieldEmail = "email"
	SidecarTeamRuleFieldGroup = "group"
)

// What an entry of a field is (SidecarTeamRulePart.KindId), beside
// SidecarTeamAccessGroup, SidecarTeamAccessTag and SidecarTeamAccessDevice.
const (
	SidecarTeamRulePartPerson = "person"
	// one of DESIGN §8.4's own groups, by Name: member, admin, self, tagged, ...
	SidecarTeamRulePartEveryone = "autogroup"
	// "*"
	SidecarTeamRulePartAll = "all"
	// another network
	SidecarTeamRulePartNetwork = "network"
	// whatever else the policy can name, a port among it: Text says it
	SidecarTeamRulePartOther = "other"
)

// Why the policy doesn't take a rule (SidecarTeamRuleProblem.ReasonId).
const (
	// nothing that a policy can name
	SidecarTeamRuleProblemText = "text"
	// something that this field doesn't take
	SidecarTeamRuleProblemPlace = "place"
	// a field that every rule has
	SidecarTeamRuleProblemEmpty = "empty"
	// the rule's parts don't go together
	SidecarTeamRuleProblemRule = "rule"
	// a person, a group, a tag, a network or a repo of this name isn't in the Team
	SidecarTeamRuleProblemPerson  = "not_in_team"
	SidecarTeamRuleProblemGroup   = "no_group"
	SidecarTeamRuleProblemTag     = "no_tag"
	SidecarTeamRuleProblemNetwork = "no_network"
	SidecarTeamRuleProblemRepo    = "no_repo"
	// ports only go with reaching devices, and going through devices with other
	// networks
	SidecarTeamRuleProblemPorts = "ports"
	SidecarTeamRuleProblemVia   = "via"
	// the Team's plan has no second approver, no permission this long, no more
	// rules or groups
	SidecarTeamRuleProblemApprovers = "approvers"
	SidecarTeamRuleProblemTooLong   = "too_long"
	SidecarTeamRuleProblemLimit     = "limit"
	// an identity provider keeps the group, and a role of the Team's is made of it
	SidecarTeamRuleProblemDirectory = "directory_group"
	SidecarTeamRuleProblemRole      = "role_names_group"
	// of an own role: no role can have the name or another has it, and it still gives
	// rights, which are taken first
	SidecarTeamRuleProblemName       = "name"
	SidecarTeamRuleProblemRoleRights = "role_has_rights"
	SidecarTeamRuleProblemOther      = "other"
)

// Something that the policy doesn't take.
type SidecarTeamRuleProblem struct {
	// the row it is about, "" for the rule that is open, or for none of the draft's
	RowKey string `json:"row_key"`
	// a SidecarTeamRuleField* value, "" for the whole rule
	FieldId string `json:"field_id"`
	// a SidecarTeamRuleProblem* value
	ReasonId string `json:"reason_id"`
	// what is refused, as it was written, "" for nothing in particular
	Value string `json:"value"`
}

type SidecarTeamRuleProblemList struct {
	exportedList[*SidecarTeamRuleProblem]
}

// One entry of a field, or one to choose for it.
type SidecarTeamRulePart struct {
	// what the calls take, and the policy writes
	Text string `json:"text"`
	// a SidecarTeamRulePart* value, or SidecarTeamAccessGroup, SidecarTeamAccessTag
	// or SidecarTeamAccessDevice
	KindId string `json:"kind_id"`
	// a person's address, a group's, a tag's, a device's or a network's name, which
	// of DESIGN's own groups, or the text
	Name string `json:"name"`
	// a device's: whose it is
	Email string `json:"email"`
	// a person who is in the Team no more, or a device, a group or a tag that is not
	// there
	Gone bool `json:"gone"`
}

type SidecarTeamRulePartList struct {
	exportedList[*SidecarTeamRulePart]
}

// One thing that a rule can allow, by DESIGN §8.4's name for it.
type SidecarTeamRuleWay struct {
	WayId string `json:"way_id"`
	On    bool   `json:"on"`
}

type SidecarTeamRuleWayList struct {
	exportedList[*SidecarTeamRuleWay]
}

// The rule that is open.
type SidecarTeamRuleEditor struct {
	Id int64 `json:"id"`
	// the row it changes, "" for a new rule
	RowKey string `json:"row_key"`
	// SidecarTeamAccessRuleGrant or SidecarTeamAccessRuleRequest
	KindId string `json:"kind_id"`
	Name   string `json:"name"`
	Note   string `json:"note"`

	From *SidecarTeamRulePartList `json:"from"`
	To   *SidecarTeamRulePartList `json:"to"`
	Ways *SidecarTeamRuleWayList  `json:"ways"`
	// none for every port
	Ports *SidecarTeamRulePartList `json:"ports"`
	Via   *SidecarTeamRulePartList `json:"via"`
	// 0 for a rule without an end
	ExpiresMillis int64 `json:"expires_millis"`
	// a request rule's. MaxDurationMillis is SidecarTeamRuleNoEnd for no end
	Approvers         *SidecarTeamRulePartList `json:"approvers"`
	ApproverCount     int64                    `json:"approver_count"`
	MaxDurationMillis int64                    `json:"max_duration_millis"`
	// how long a permission can last, shortest first, MaxDurationMillis among them; none for
	// a rule that asks nobody
	MaxDurationChoices *Int64List `json:"max_duration_choices"`

	// what the policy says of it beside these, which stays: the comment above it,
	// and the names of its other keys
	Comment  string      `json:"comment"`
	KeptKeys *StringList `json:"kept_keys"`

	// what can be chosen for the field with ChoiceFieldId, "" for none
	ChoiceFieldId string                   `json:"choice_field_id"`
	ChoiceQuery   string                   `json:"choice_query"`
	Choices       *SidecarTeamRulePartList `json:"choices"`
	MoreChoices   bool                     `json:"more_choices"`

	// somebody else changed or removed the rule in the policy while it was open. Kept,
	// it is a conflict in the list
	ChangedMeanwhile bool `json:"changed_meanwhile"`

	// why the policy doesn't take it as it is, nil where it may
	Problem *SidecarTeamRuleProblem `json:"problem"`
	Changed bool                    `json:"changed"`
	CanKeep bool                    `json:"can_keep"`
}

// The open rule in the state. Immutable.
type sidecarTeamRuleEditorState struct {
	id     int64
	kind   string
	fields *sidecarTeamRuleFields
	// the row it changes, nil for a new one, and what that said
	entry       *sidecarTeamRuleEntry
	choiceField string
	query       string
	// the policy has the entry no more as it was
	overtaken bool
	// of the last text that a field didn't take
	refused *SidecarTeamRuleProblem
	// the policy and the draft it was drawn over
	book  *sidecarTeamAccessBook
	draft *sidecarTeamRulesDraft
	shown *SidecarTeamRuleEditor
}

// What an entry of a rule is, for the page to draw it.
func (self *sidecarTeamAccessBook) part(text string) *SidecarTeamRulePart {
	part := &SidecarTeamRulePart{Text: text, KindId: SidecarTeamRulePartOther, Name: sidecarViewLine(text)}
	scheme, name, _ := strings.Cut(text, ":")
	switch scheme {
	case "*":
		part.KindId = SidecarTeamRulePartAll
	case "autogroup":
		part.KindId, part.Name = SidecarTeamRulePartEveryone, name
	case "group", "tag":
		part.KindId, part.Name, part.Gone = scheme, sidecarViewLine(name), self.roles[text] == nil
	case "user":
		part.KindId, part.Name, part.Gone = SidecarTeamRulePartPerson, sidecarViewLine(name), self.memberIds[strings.ToLower(name)] == ""
	case "network":
		part.KindId, part.Name = SidecarTeamRulePartNetwork, sidecarViewLine(name)
	case "sidecar":
		part.KindId, part.Name = SidecarTeamAccessDevice, ""
		device := self.devices[name]
		if part.Gone = device == nil; device != nil {
			choice := self.deviceChoice(device)
			part.Name, part.Email = choice.Name, choice.Email
		}
	}
	return part
}

func (self *sidecarTeamAccessBook) parts(texts []string) *SidecarTeamRulePartList {
	list := &SidecarTeamRulePartList{}
	for _, text := range texts {
		list.Add(self.part(text))
	}
	return list
}

// What the Team has for a field, with query in it, and whether there is more. What
// was written stands first where the field takes it, and what the field has already
// is left out.
func (self *sidecarTeamAccessBook) ruleChoices(writer sidecarTeamRulesWriter, state *sidecarTeamRuleEditorState) (*SidecarTeamRulePartList, bool) {
	list := &SidecarTeamRulePartList{}
	held := state.fields.texts(state.choiceField)
	if held == nil || state.choiceField == SidecarTeamRuleFieldAllow {
		return list, false
	}
	query := sidecarTeamAccessQuery(state.query)
	offered := map[string]bool{}
	for _, text := range *held {
		offered[text] = true
	}
	add := func(text string, texts ...string) bool {
		if offered[text] || !sidecarTeamAccessFinds(query, texts...) {
			return true
		}
		if list.Len() == sidecarTeamAccessChoiceCount {
			return false
		}
		offered[text] = true
		list.Add(self.part(text))
		return true
	}
	if query != "" {
		if text, problem := writer.rulePart(state.kind, state.choiceField, state.query); problem == nil {
			add(text, query)
		}
	}
	if state.choiceField == SidecarTeamRuleFieldPorts {
		return list, false
	}
	words := writer.ruleWords(state.kind, state.choiceField)
	for _, text := range words {
		if !add(text, text) {
			return list, true
		}
	}
	// a field that takes a group of people takes people and, but for who approves, tags
	// and devices
	takes := func(text string) bool {
		_, problem := writer.rulePart(state.kind, state.choiceField, text)
		return problem == nil
	}
	for _, role := range self.sidecarTeamAccess.roles {
		if role.kind != SidecarTeamAccessBuiltIn && takes(role.key) && !add(role.key, role.name) {
			return list, true
		}
	}
	if takes("user:somebody@team.example") {
		for _, person := range self.people {
			if !add("user:"+person.email, person.email) {
				return list, true
			}
		}
	}
	for i, device := range self.sidecarTeamAccess.devices {
		text := "sidecar:" + device.id
		if i == 0 && !takes(text) {
			break
		}
		if choice := self.deviceChoice(device); !add(text, choice.Name, choice.Email, choice.Address, choice.Key) {
			return list, true
		}
	}
	return list, false
}

func (self *sidecarTeamRuleEditorState) changed() bool {
	if self.entry == nil {
		return true
	}
	return !self.entry.now().equal(self.fields)
}

// What the entry's rule says, the draft in it.
func (self *sidecarTeamRuleEntry) now() *sidecarTeamRuleFields {
	if self.fields != nil {
		return self.fields
	}
	if self.rule != nil {
		return self.rule.fields()
	}
	return &sidecarTeamRuleFields{}
}

// The editor as it is drawn.
func (self *sidecarTeamAccessBook) editor(writer sidecarTeamRulesWriter, state *sidecarTeamRuleEditorState) *SidecarTeamRuleEditor {
	fields := state.fields
	shown := &SidecarTeamRuleEditor{
		Id: state.id, KindId: state.kind, Name: fields.name, Note: fields.note, From: self.parts(fields.from), To: self.parts(fields.to),
		Ways: &SidecarTeamRuleWayList{}, Ports: self.parts(fields.ports), Via: self.parts(fields.via), ExpiresMillis: fields.expiresMillis,
		Approvers: self.parts(fields.approvers), ApproverCount: fields.approverCount, MaxDurationMillis: fields.maxMillis, KeptKeys: NewStringList(),
		MaxDurationChoices: NewInt64List(),
		ChoiceFieldId:      state.choiceField, ChoiceQuery: state.query, Problem: state.refused, Changed: state.changed(),
	}
	for _, way := range writer.ruleWords(state.kind, SidecarTeamRuleFieldAllow) {
		shown.Ways.Add(&SidecarTeamRuleWay{WayId: way, On: slices.Contains(fields.allow, way)})
	}
	if state.kind == SidecarTeamAccessRuleRequest {
		shown.MaxDurationChoices.addAll(sidecarTeamDurationChoices(fields.maxMillis)...)
	}
	if entry := state.entry; entry != nil {
		shown.RowKey = entry.key()
		if entry.rule != nil {
			shown.Comment, shown.KeptKeys = sidecarShownText(entry.rule.comment), sidecarTeamAccessTexts(entry.rule.keptKeys)
		}
	}
	shown.ChangedMeanwhile = state.overtaken
	shown.Choices, shown.MoreChoices = self.ruleChoices(writer, state)
	problem := writer.checkRule(state.kind, fields)
	if shown.Problem == nil {
		shown.Problem = problem
	}
	shown.CanKeep = problem == nil && shown.Changed
	return shown
}

// Opens a new rule: one that gives access, or one that lets people ask for it. It
// goes last among the rules of its kind.
func (self *SidecarTeamRulesViewController) AddRule(kindId string) {
	fields := &sidecarTeamRuleFields{}
	switch kindId {
	case SidecarTeamAccessRuleGrant:
	case SidecarTeamAccessRuleRequest:
		// as the policy has it where nothing is said: the person who owns the device
		// approves, for 30 days at most
		fields.approvers, fields.approverCount, fields.maxMillis = []string{"autogroup:self"}, 1, (30 * 24 * time.Hour).Milliseconds()
	default:
		return
	}
	self.edit(func(state *sidecarTeamRulesState) {
		self.openEditor(state, &sidecarTeamRuleEditorState{kind: kindId, fields: fields, choiceField: SidecarTeamRuleFieldFrom})
	})
}

// Opens a row's rule.
func (self *SidecarTeamRulesViewController) EditRule(key string) {
	self.edit(func(state *sidecarTeamRulesState) {
		entry := state.entry(key)
		if entry == nil || entry.mark == SidecarTeamRulesMarkRemoved || entry.mark == SidecarTeamRulesMarkConflict {
			return
		}
		self.openEditor(state, &sidecarTeamRuleEditorState{kind: entry.kind, fields: entry.now(), entry: entry})
	})
}

// Draws the open rule, where it or the rules moved.
func (self *SidecarTeamRulesViewController) showEditor(state *sidecarTeamRulesState) {
	if state.editor == nil {
		return
	}
	switch sidecarTeamRulesEditReason(state.facts, state.book) {
	case "":
	case SidecarTeamNotUnread:
		// the policy is on its way
		return
	default:
		state.editor = nil
		return
	}
	if held := state.editor; held.shown != nil && held.book == state.book && held.draft == state.draft {
		return
	}
	editor := *state.editor
	editor.book, editor.draft = state.book, state.draft
	if editor.entry != nil {
		now := state.entry(editor.entry.key())
		editor.overtaken = now == nil || !now.is(editor.entry)
	}
	editor.shown = state.book.editor(self.writer, &editor)
	state.editor = &editor
}

func (self *SidecarTeamRulesViewController) openEditor(state *sidecarTeamRulesState, editor *sidecarTeamRuleEditorState) {
	self.nextEditorId += 1
	editor.id = self.nextEditorId
	state.editor = editor
}

// Changes the open rule.
func (self *SidecarTeamRulesViewController) editRule(change func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields)) {
	self.edit(func(state *sidecarTeamRulesState) {
		if state.editor == nil {
			return
		}
		editor, fields := *state.editor, *state.editor.fields
		editor.refused, editor.shown = nil, nil
		change(&editor, &fields)
		editor.fields = &fields
		state.editor = &editor
	})
}

func (self *SidecarTeamRulesViewController) SetRuleName(name string) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		fields.name = strings.TrimSpace(name)
	})
}

func (self *SidecarTeamRulesViewController) SetRuleNote(note string) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		fields.note = strings.TrimSpace(note)
	})
}

// Puts an entry into a field: one of Choices by its Text, or what the person wrote.
// One that the field doesn't take is Problem, and changes nothing.
func (self *SidecarTeamRulesViewController) AddRulePart(fieldId string, text string) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		texts := fields.texts(fieldId)
		if texts == nil {
			return
		}
		written, problem := self.writer.rulePart(editor.kind, fieldId, text)
		if problem != nil {
			editor.refused = problem
			return
		}
		if !slices.Contains(*texts, written) {
			*texts = append(slices.Clone(*texts), written)
		}
		editor.query = ""
	})
}

func (self *SidecarTeamRulesViewController) RemoveRulePart(fieldId string, text string) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		if texts := fields.texts(fieldId); texts != nil {
			*texts = slices.DeleteFunc(slices.Clone(*texts), func(held string) bool { return held == text })
		}
	})
}

// Has the rule allow wayId, or not.
func (self *SidecarTeamRulesViewController) SetRuleWay(wayId string, on bool) {
	if on {
		self.AddRulePart(SidecarTeamRuleFieldAllow, wayId)
	} else {
		self.RemoveRulePart(SidecarTeamRuleFieldAllow, wayId)
	}
}

// Ends the rule at a time, 0 for never.
func (self *SidecarTeamRulesViewController) SetRuleExpires(expiresMillis int64) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		// the policy writes it to the second
		fields.expiresMillis = max(0, expiresMillis/1000*1000)
	})
}

// Has a permission under the rule take count approvers, 1 or 2.
func (self *SidecarTeamRulesViewController) SetRuleApproverCount(count int64) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		fields.approverCount = min(max(count, 1), 2)
	})
}

// Has a permission under the rule last for so long at most, SidecarTeamRuleNoEnd for
// no end.
func (self *SidecarTeamRulesViewController) SetRuleMaxDuration(durationMillis int64) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		minute := time.Minute.Milliseconds()
		fields.maxMillis = min(max(durationMillis/minute*minute, minute), SidecarTeamRuleNoEnd)
	})
}

// Offers what the Team has for a field, with query in it.
func (self *SidecarTeamRulesViewController) SetRuleChoices(fieldId string, query string) {
	self.editRule(func(editor *sidecarTeamRuleEditorState, fields *sidecarTeamRuleFields) {
		editor.choiceField, editor.query = fieldId, query
	})
}

// Takes the open rule into the draft and closes it.
func (self *SidecarTeamRulesViewController) KeepRule() {
	self.edit(func(state *sidecarTeamRulesState) {
		editor := state.editor
		if editor == nil || editor.shown == nil || !editor.shown.CanKeep {
			return
		}
		state.editor = nil
		if editor.entry == nil {
			self.changes.redraft(state, state.draft.add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditAdd, kind: editor.kind, fields: editor.fields, atEnd: true}))
			return
		}
		// the policy can have moved while it was open: the rule at another place is the
		// same rule, and one that says something else is a conflict
		entry := editor.entry
		if now := state.entry(entry.key()); now != nil && now.is(entry) {
			entry = now
		} else if entry.rule == nil {
			// another page threw the draft away that it was of, or saved it: the draft is
			// then kept with a change of the rule that the policy has
			self.changes.redraft(state, state.draft.add(sidecarTeamRulesEdit{
				serial: entry.edit.serial, act: sidecarTeamRulesEditAdd, kind: editor.kind, fields: editor.fields, atEnd: true,
			}))
			return
		}
		self.changes.redraft(state, state.draft.set(entry, editor.fields))
	})
}

// Closes the open rule and forgets what was changed in it.
func (self *SidecarTeamRulesViewController) CloseRule() {
	self.edit(func(state *sidecarTeamRulesState) { state.editor = nil })
}
