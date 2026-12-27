//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_rules_draft_test.go -- the draft of the Team's access policy
// (sidecar_team_rules_draft.go) through the two pages that share it: what each row
// says, what is sent, what stands in its way, and what it costs with a thousand
// rules.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The policy of newTestTeamAccessSource as a present daemon has it, with a group
// that is the Team's own.
func newTestTeamRulesSource() *testTeamAccessSource {
	source := newTestTeamAccessSource()
	policy := source.policy
	policy.emails[testTeamMemberId] = "ana@fleet.example"
	policy.emails["member-ivy"] = "ivy@fleet.example"
	policy.roles = append(policy.roles, &sidecarTeamAccessRole{key: "group:ops", kind: SidecarTeamAccessGroup, name: "ops", people: []*sidecarTeamAccessPerson{
		{memberId: "member-ben", email: "Ben@fleet.example", inTeam: true, inForce: true},
	}})
	for i, rule := range policy.rules {
		rule.text = fmt.Sprintf("{ rule %d }", i)
	}
	return source
}

func (self *testTeamRulesView) marks() []string {
	marks := []string{}
	for _, row := range self.rules.rows {
		marks = append(marks, row.Key+" "+row.MarkId)
	}
	return marks
}

type testTeamGroupListener func()

func (self testTeamGroupListener) TeamGroupChanged() {
	self()
}

func openTestTeamGroupView(t *testing.T, ownerCtx context.Context, source *testTeamAccessSource, key string) *SidecarTeamGroupViewController {
	t.Helper()
	view := newSidecarTeamGroupViewController(ownerCtx, source, source, &testTeamMember{}, &source.drafts, key)
	view.AddListener(testTeamGroupListener(func() {}))
	view.Start()
	sidecarViewSettle()
	return view
}

func testTeamGroupPeople(snapshot *SidecarTeamGroupSnapshot) []string {
	people := []string{}
	for _, row := range snapshot.Rows.getAll() {
		people = append(people, row.Key+" "+row.MarkId)
	}
	return people
}

// A rule is added, changed, moved and removed, each row says so, and all of it is
// one change that names each rule by its text and is saved once.
func TestSidecarTeamRulesDraftIsOneChange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		if snapshot := view.GetSnapshot(); snapshot.EditReasonId != "" || snapshot.Draft.EditCount != 0 || snapshot.Editor != nil {
			t.Fatalf("opened: %q, %+v", snapshot.EditReasonId, snapshot.Draft)
		}

		view.AddRule(SidecarTeamAccessRuleGrant)
		sidecarViewSettle()
		if editor := view.GetSnapshot().Editor; editor == nil || editor.CanKeep || editor.ChoiceFieldId != SidecarTeamRuleFieldFrom || editor.Choices.Len() == 0 {
			t.Fatalf("a new rule is %+v", editor)
		}
		view.AddRulePart(SidecarTeamRuleFieldFrom, "group:ops")
		view.AddRulePart(SidecarTeamRuleFieldTo, "tag:db")
		view.SetRuleWay("dial", true)
		view.AddRulePart(SidecarTeamRuleFieldPorts, "all of them")
		sidecarViewSettle()
		if editor := view.GetSnapshot().Editor; editor.Problem == nil || editor.Problem.FieldId != SidecarTeamRuleFieldPorts || editor.Ports.Len() != 0 || !editor.CanKeep {
			t.Fatalf("a port that is none: %+v, %+v", editor, editor.Problem)
		}
		view.AddRulePart(SidecarTeamRuleFieldPorts, "tcp:22")
		view.KeepRule()
		view.EditRule("rule-admin")
		view.SetRuleNote("for the night shift")
		view.KeepRule()
		view.RemoveRule("rule-own")
		view.MoveRuleUp("draft:1")
		sidecarViewSettle()
		if marks, want := view.marks(), []string{"rule-own removed", "rule-admin changed", "draft:1 added", "rule-db ", "rule-ask "}; !slices.Equal(marks, want) {
			t.Fatalf("the rows are %q, want %q", marks, want)
		}
		snapshot := view.GetSnapshot()
		if snapshot.Editor != nil || snapshot.Draft.EditCount != 3 || snapshot.Draft.ReviewReasonId != "" || view.rules.rows[1].Note != "for the night shift" || len(source.planned) != 0 {
			t.Fatalf("the draft is %+v, planned %d times", snapshot.Draft, len(source.planned))
		}

		view.Review()
		sidecarViewSettle()
		change := view.GetSnapshot().Change
		if change == nil || change.StateId != SidecarTeamRulesStepConfirm || change.ChangeId != SidecarTeamRulesEdits || !change.CanConfirm {
			t.Fatalf("the change is %+v", change)
		}
		editing, err := sidecarTeamRulesEditingOf(source.planned[0].edits, nil)
		if err != nil {
			t.Fatal(err)
		}
		sent := []string{}
		for _, edit := range editing.Edits {
			line := edit.Act
			if edit.At != nil {
				line += fmt.Sprintf(" at %q added %d", edit.At.Text, edit.At.Added)
			}
			if edit.After != nil {
				line += fmt.Sprintf(" after %q", edit.After.Text)
			}
			sent = append(sent, line)
		}
		want := []string{"rule_add", `rule_set at "{ rule 1 }" added 0`, `rule_move at "" added 1 after "{ rule 1 }"`, `rule_remove at "{ rule 0 }" added 0`}
		if !slices.Equal(sent, want) {
			t.Errorf("sent %q, want %q", sent, want)
		}
		view.ConfirmChange(change.Id)
		view.ConfirmChange(change.Id)
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); !slices.Equal(source.saved, []string{"rules"}) || snapshot.Change.StateId != SidecarTeamRulesStepDone || snapshot.Draft.EditCount != 0 {
			t.Errorf("saved %q: %+v, the draft %+v", source.saved, snapshot.Change, snapshot.Draft)
		}
	})
}

// What takes itself back leaves no draft: an edit to what the policy says, a move
// there and back, a rule that was added and removed, and each undo.
func TestSidecarTeamRulesDraftTakesBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		for name, act := range map[string]func(){
			"a note there and back": func() {
				for _, note := range []string{"new", ""} {
					view.EditRule("rule-admin")
					view.SetRuleNote(note)
					view.KeepRule()
				}
			},
			"a move there and back": func() {
				view.MoveRuleDown("rule-own")
				view.MoveRuleUp("rule-own")
			},
			"a removal undone": func() {
				view.RemoveRule("rule-db")
				view.UndoRule("rule-db")
			},
			"everything thrown away": func() {
				view.RemoveRule("rule-db")
				view.MoveRule("rule-admin", "")
				view.DiscardDraft()
			},
			"a rule below another list's": func() { view.MoveRule("rule-own", "rule-ask") },
		} {
			act()
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.Draft.EditCount != 0 || view.current().draft != nil {
				t.Errorf("%s: %+v, %q", name, snapshot.Draft, view.marks())
			}
			if marks, want := view.marks(), []string{"rule-own ", "rule-admin ", "rule-db ", "rule-ask "}; !slices.Equal(marks, want) {
				t.Errorf("%s: the rows are %q", name, marks)
			}
			view.DiscardDraft()
			sidecarViewSettle()
		}
	})
}

// Somebody else changes a rule that the draft changes: the person's wish stands
// beside it, nothing can be reviewed, and they keep it as a rule of its own or take
// it back. An editor that is open says so too.
func TestSidecarTeamRulesDraftMeetsAnothersSave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		view.EditRule("rule-admin")
		view.SetRuleNote("mine")
		view.KeepRule()
		view.RemoveRule("rule-db")
		view.EditRule("rule-admin")
		sidecarViewSettle()
		source.save(func(policy *sidecarTeamAccess) {
			policy.rules = slices.Clone(policy.rules)
			for _, i := range []int{1, 2} {
				theirs := *policy.rules[i]
				theirs.text, theirs.note = theirs.text+" theirs", "theirs"
				policy.rules[i] = &theirs
			}
		})
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Editor == nil || !snapshot.Editor.ChangedMeanwhile {
			t.Errorf("the open rule is %+v", snapshot.Editor)
		}
		view.CloseRule()
		sidecarViewSettle()
		if marks, want := view.marks(), []string{"rule-own ", "draft:1 conflict", "draft:2 conflict", "rule-admin ", "rule-db ", "rule-ask "}; !slices.Equal(marks, want) {
			t.Fatalf("the rows are %q, want %q", marks, want)
		}
		if mine, gone := view.rules.rows[1], view.rules.rows[2]; mine.WantedId != SidecarTeamRulesMarkChanged || mine.Note != "mine" || gone.WantedId != SidecarTeamRulesMarkRemoved || gone.Ports.Get(0) != "tcp:5432" {
			t.Errorf("the conflicts are %+v and %+v", mine, gone)
		}
		if snapshot = view.GetSnapshot(); snapshot.Draft.ConflictCount != 2 || snapshot.Draft.ReviewReasonId != SidecarTeamRulesMarkConflict {
			t.Errorf("the draft is %+v", snapshot.Draft)
		}
		view.Review()
		sidecarViewSettle()
		if view.GetSnapshot().Change != nil || len(source.planned) != 0 {
			t.Error("a conflict was reviewed")
		}
		view.KeepConflict("draft:2")
		view.UndoRule("draft:2")
		view.KeepConflict("draft:1")
		sidecarViewSettle()
		if marks, want := view.marks(), []string{"rule-own ", "rule-admin ", "rule-db ", "draft:3 added", "rule-ask "}; !slices.Equal(marks, want) {
			t.Errorf("the rows are %q, want %q", marks, want)
		}
	})
}

// Somebody else saves a rule above those that the draft changes. Nothing of them is a
// conflict, and each can still be changed again and taken back.
func TestSidecarTeamRulesDraftFollowsRulesThatMoved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		view.EditRule("rule-admin")
		view.SetRuleNote("mine")
		view.KeepRule()
		view.RemoveRule("rule-db")
		sidecarViewSettle()
		source.save(func(policy *sidecarTeamAccess) {
			rules := []*sidecarTeamAccessRule{{id: "rule-new", kind: SidecarTeamAccessRuleGrant, number: 1, text: "{ theirs }", from: []string{"autogroup:admin"}, to: []string{"tag:db"}, allow: []string{"dial"}}}
			for _, rule := range policy.rules {
				moved := *rule
				if moved.kind == SidecarTeamAccessRuleGrant {
					moved.number += 1
				}
				rules = append(rules, &moved)
			}
			policy.rules = rules
		})
		sidecarViewSettle()
		if marks, want := view.marks(), []string{"rule-new ", "rule-own ", "rule-admin changed", "rule-db removed", "rule-ask "}; !slices.Equal(marks, want) {
			t.Fatalf("the rows are %q, want %q", marks, want)
		}
		view.EditRule("rule-admin")
		view.SetRuleNote("mine again")
		view.KeepRule()
		sidecarViewSettle()
		if edits := view.current().draft.edits; len(edits) != 2 || edits[1].fields.note != "mine again" {
			t.Errorf("a rule that is changed twice has %d edits with the removal", len(edits))
		}
		view.UndoRule("rule-admin")
		view.UndoRule("rule-db")
		sidecarViewSettle()
		if draft := view.GetSnapshot().Draft; draft.EditCount != 0 || view.current().draft != nil {
			t.Errorf("taken back: %+v, %q", draft, view.marks())
		}
	})
}

// A group's people and the rules are one draft, which another page shows at once and
// a page that opens later takes up; only people of the Team are added.
func TestSidecarTeamGroupSharesTheDraft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		rules := openTestTeamRulesView(t, ownerCtx, source)
		group := openTestTeamGroupView(t, ownerCtx, source, "group:ops")
		rules.RemoveRule("rule-db")
		group.AddPerson("stranger@elsewhere.example")
		sidecarViewSettle()
		if snapshot := group.GetSnapshot(); snapshot.Problem == nil || snapshot.Problem.ReasonId != SidecarTeamRuleProblemPerson || snapshot.Draft.EditCount != 1 {
			t.Errorf("a stranger: %+v, the draft %+v", snapshot.Problem, snapshot.Draft)
		}
		group.AddPerson(" Ivy@Fleet.example ")
		group.RemovePerson("ben@fleet.example")
		sidecarViewSettle()
		snapshot := group.GetSnapshot()
		if people := testTeamGroupPeople(snapshot); !slices.Equal(people, []string{"ben@fleet.example removed", "ivy@fleet.example added"}) || snapshot.Problem != nil {
			t.Errorf("the people are %q", people)
		}
		if own, other := snapshot.Draft.EditCount, rules.GetSnapshot().Draft.EditCount; own != 3 || other != 3 {
			t.Errorf("the pages count %d and %d edits", own, other)
		}
		group.Review()
		sidecarViewSettle()
		if change := group.GetSnapshot().Change; change == nil || change.ChangeId != SidecarTeamRulesEdits || len(source.planned[0].edits) != 3 || source.planned[0].members["ivy@fleet.example"] != "member-ivy" {
			t.Errorf("the change is %+v of %+v", change, source.planned)
		}

		later := openTestTeamRulesView(t, ownerCtx, source)
		if count := later.GetSnapshot().Draft.EditCount; count != 3 {
			t.Errorf("a page that opens later counts %d", count)
		}
		later.DiscardDraft()
		sidecarViewSettle()
		if people := testTeamGroupPeople(group.GetSnapshot()); !slices.Equal(people, []string{"ben@fleet.example "}) || rules.GetSnapshot().Draft.EditCount != 0 {
			t.Errorf("after it was thrown away the people are %q", people)
		}

		// an identity provider's group is shown, and nobody changes it here
		kept := openTestTeamGroupView(t, ownerCtx, source, "group:design")
		kept.AddPerson("ivy@fleet.example")
		sidecarViewSettle()
		if snapshot := kept.GetSnapshot(); snapshot.EditReasonId != SidecarTeamRuleProblemDirectory || snapshot.Draft.EditCount != 0 || snapshot.Rows.Len() != 3 {
			t.Errorf("a provider's group: %q, %+v", snapshot.EditReasonId, snapshot.Draft)
		}
		// the draft of the rules stands on its page too, and is thrown away there
		rules.RemoveRule("rule-db")
		sidecarViewSettle()
		if count := kept.GetSnapshot().Draft.EditCount; count != 1 {
			t.Errorf("a provider's group counts %d edits", count)
		}
		kept.DiscardDraft()
		sidecarViewSettle()
		if own, other := kept.GetSnapshot().Draft.EditCount, rules.GetSnapshot().Draft.EditCount; own != 0 || other != 0 {
			t.Errorf("thrown away on a provider's group, the pages count %d and %d edits", own, other)
		}
	})
}

// A save takes what it saved out of the draft, also where its page closed before the
// save ended, and leaves what the person changed on another page meanwhile.
func TestSidecarTeamRulesSaveLeavesWhatCameAfter(t *testing.T) {
	for _, closes := range []bool{false, true} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamRulesSource()
			rules := openTestTeamRulesView(t, ownerCtx, source)
			group := openTestTeamGroupView(t, ownerCtx, source, "group:ops")
			rules.RemoveRule("rule-db")
			rules.Review()
			sidecarViewSettle()
			hold := make(chan struct{})
			source.set(func(source *testTeamSource) { source.hold = hold })
			rules.ConfirmChange(rules.GetSnapshot().Change.Id)
			sidecarViewSettle()
			group.AddPerson("ivy@fleet.example")
			if closes {
				rules.Close()
			}
			sidecarViewSettle()
			close(hold)
			sidecarViewSettle()
			if !slices.Equal(source.saved, []string{"rules"}) {
				t.Fatalf("saved %q", source.saved)
			}
			edits := group.current().draft
			if edits.empty() || len(edits.edits) != 1 || edits.edits[0].act != sidecarTeamRulesEditPersonAdd {
				t.Errorf("closed %t: the draft after the save is %+v", closes, group.GetSnapshot().Draft)
			}
			if !closes {
				if snapshot := rules.GetSnapshot(); snapshot.Change.StateId != SidecarTeamRulesStepDone || snapshot.Draft.EditCount != 1 {
					t.Errorf("the page that saved shows %+v, %+v", snapshot.Change, snapshot.Draft)
				}
			}
		})
	}
}

// The text that the policy of these tests has of a rule that was saved with fields.
func testTeamRuleText(fields *sidecarTeamRuleFields) string {
	return "{ says " + fields.note + " }"
}

// A plan to confirm, with the text of each rule that edits write.
func testTeamRulesWrites(edits []*sidecarTeamRulesEdit) (*sidecarTeamRulesPlan, error) {
	plan := &sidecarTeamRulesPlan{digest: "rules", texts: map[int64]string{}}
	for _, edit := range edits {
		if edit.act == sidecarTeamRulesEditAdd || edit.act == sidecarTeamRulesEditSet {
			plan.texts[edit.serial] = testTeamRuleText(edit.fields)
		}
	}
	return plan, nil
}

// Drafts a rule on the page: the group ops dials the tag db.
func (self *testTeamRulesView) addRule(note string) {
	self.AddRule(SidecarTeamAccessRuleGrant)
	self.AddRulePart(SidecarTeamRuleFieldFrom, "group:ops")
	self.AddRulePart(SidecarTeamRuleFieldTo, "tag:db")
	self.SetRuleWay("dial", true)
	self.SetRuleNote(note)
	self.KeepRule()
	sidecarViewSettle()
}

// The policy with the rule that addRule drafts, as its save has it.
func testTeamRuleAdded(note string) func(policy *sidecarTeamAccess) {
	return func(policy *sidecarTeamAccess) {
		policy.rules = append(slices.Clone(policy.rules), &sidecarTeamAccessRule{
			id: "rule-new", kind: SidecarTeamAccessRuleGrant, number: 4, text: testTeamRuleText(&sidecarTeamRuleFields{note: note}), note: note,
			from: []string{"group:ops"}, to: []string{"tag:db"}, allow: []string{"dial"},
		})
	}
}

// A rule that one page saves while another changes it is added once: what the other
// page says is then a change of the rule that the policy has.
func TestSidecarTeamRulesSaveAddsARuleOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		source.rulesPlanOf = testTeamRulesWrites
		saves, changes := openTestTeamRulesView(t, ownerCtx, source), openTestTeamRulesView(t, ownerCtx, source)
		saves.addRule("first")
		late := openTestTeamRulesView(t, ownerCtx, source)
		late.EditRule("draft:1")
		saves.Review()
		sidecarViewSettle()
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		saves.ConfirmChange(saves.GetSnapshot().Change.Id)
		sidecarViewSettle()
		changes.EditRule("draft:1")
		changes.SetRuleNote("second")
		changes.KeepRule()
		sidecarViewSettle()
		close(hold)
		sidecarViewSettle()
		source.save(testTeamRuleAdded("first"))
		sidecarViewSettle()
		for _, view := range []*testTeamRulesView{saves, changes} {
			if marks, want := view.marks(), []string{"rule-own ", "rule-admin ", "rule-db ", "rule-new changed", "rule-ask "}; !slices.Equal(marks, want) {
				t.Errorf("the rows are %q, want %q", marks, want)
			}
		}
		// one that had it open all the while changes the same rule
		late.SetRuleNote("third")
		late.KeepRule()
		sidecarViewSettle()
		changes.Review()
		sidecarViewSettle()
		sent := source.planned[len(source.planned)-1].edits
		if len(source.planned) != 2 || len(sent) != 1 || sent[0].act != sidecarTeamRulesEditSet || sent[0].at.text != "{ says first }" || sent[0].fields.note != "third" {
			t.Errorf("%d plans, the last of %+v", len(source.planned), sent)
		}
	})
}

// A save without an answer isn't told as one that failed. The policy says what became of
// it, once a page hears of it or before the next save at the latest, and what it has of
// the draft isn't saved again.
func TestSidecarTeamRulesSaveWithoutAnAnswer(t *testing.T) {
	for _, each := range []struct {
		name string
		// the policy has it, and the pages heard so before the person asks again
		made  bool
		heard bool

		state     string
		editCount int64
		planCount int
	}{
		{name: "made", made: true, heard: true, state: SidecarTeamRulesStepDone, planCount: 1},
		{name: "made, and no page heard of it", made: true, state: SidecarTeamRulesStepSame, planCount: 2},
		{name: "not made", state: SidecarTeamRulesStepConfirm, editCount: 1, planCount: 2},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamRulesSource()
			source.rulesPlanOf = testTeamRulesWrites
			view, other := openTestTeamRulesView(t, ownerCtx, source), openTestTeamRulesView(t, ownerCtx, source)
			view.addRule("first")
			view.Review()
			sidecarViewSettle()
			source.set(func(*testTeamSource) { source.saveErr = &sidecarTeamError{code: SidecarTeamErrorUnknown} })
			view.ConfirmChange(view.GetSnapshot().Change.Id)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.Change.StateId != SidecarTeamRulesStepFailed || snapshot.Change.ErrorId != SidecarTeamErrorUnknown || snapshot.Draft.EditCount != 1 {
				t.Fatalf("%s: without an answer it is %+v, the draft %+v", each.name, snapshot.Change, snapshot.Draft)
			}
			source.set(func(*testTeamSource) {
				source.saveErr = nil
				if each.made && !each.heard {
					policy := *source.policy
					policy.stateNumber += 1
					testTeamRuleAdded("first")(&policy)
					source.policy = &policy
				}
			})
			if each.heard {
				source.save(testTeamRuleAdded("first"))
			} else {
				view.Review()
			}
			sidecarViewSettle()
			snapshot := view.GetSnapshot()
			if snapshot.Change == nil || snapshot.Change.StateId != each.state || snapshot.Change.ErrorId != "" || len(source.planned) != each.planCount {
				t.Errorf("%s: the change is %+v after %d plans", each.name, snapshot.Change, len(source.planned))
			}
			if left := other.GetSnapshot().Draft.EditCount; snapshot.Draft.EditCount != each.editCount || left != each.editCount {
				t.Errorf("%s: %d edits are left, and %d on another page", each.name, snapshot.Draft.EditCount, left)
			}
			if rows := len(view.rules.rows); rows != 5 {
				t.Errorf("%s: the page shows %q", each.name, view.marks())
			}
		})
	}
}

// Another page reviews the draft while its save is on its way: the policy has the rule
// already, so it isn't planned to be added again.
func TestSidecarTeamRulesReviewDuringASave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		source.rulesPlanOf = testTeamRulesWrites
		saves, reviews := openTestTeamRulesView(t, ownerCtx, source), openTestTeamRulesView(t, ownerCtx, source)
		saves.addRule("first")
		saves.Review()
		sidecarViewSettle()
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		saves.ConfirmChange(saves.GetSnapshot().Change.Id)
		sidecarViewSettle()
		source.set(func(shared *testTeamSource) {
			shared.hold = nil
			policy := *source.policy
			policy.stateNumber += 1
			testTeamRuleAdded("first")(&policy)
			source.policy = &policy
		})
		reviews.Review()
		sidecarViewSettle()
		if snapshot := reviews.GetSnapshot(); snapshot.Change == nil || snapshot.Change.StateId != SidecarTeamRulesStepSame || snapshot.Draft.EditCount != 0 {
			t.Errorf("the review is %+v, the draft %+v", snapshot.Change, snapshot.Draft)
		}
		close(hold)
		sidecarViewSettle()
		if snapshot := saves.GetSnapshot(); snapshot.Change.StateId != SidecarTeamRulesStepDone || snapshot.Draft.EditCount != 0 || !slices.Equal(source.saved, []string{"rules"}) {
			t.Errorf("the save is %+v, the draft %+v, saved %q", snapshot.Change, snapshot.Draft, source.saved)
		}
	})
}

// What a policy has of a save, by what it had before.
func TestSidecarTeamRulesSaveIsFoundInThePolicy(t *testing.T) {
	grant := SidecarTeamAccessRuleGrant
	policy := func(number uint64, people []string, texts ...string) *sidecarTeamAccess {
		group := &sidecarTeamAccessRole{key: "group:ops"}
		for _, email := range people {
			group.people = append(group.people, &sidecarTeamAccessPerson{email: email})
		}
		access := &sidecarTeamAccess{stateNumber: number, roles: []*sidecarTeamAccessRole{group}}
		for _, text := range texts {
			access.rules = append(access.rules, &sidecarTeamAccessRule{kind: grant, text: text})
		}
		return access
	}
	draft := (*sidecarTeamRulesDraft)(nil).add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditAdd, kind: grant}).
		add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditRemove, kind: grant, at: sidecarTeamRuleAt{text: "gone"}}).
		add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditMove, kind: grant, at: sidecarTeamRuleAt{text: "stays"}}).
		add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditPersonAdd, group: "group:ops", email: "ivy@fleet.example"}).
		add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditPersonRemove, group: "group:ops", email: "away@fleet.example"})
	save := &sidecarTeamRulesSave{edits: draft.edits, texts: map[int64]string{draft.edits[0].serial: "new"}, before: policy(7, nil, "gone", "stays", "new")}
	ivy := []string{"Ivy@fleet.example"}
	for _, each := range []struct {
		name   string
		access *sidecarTeamAccess
		made   int
	}{
		{name: "before it", access: save.before},
		{name: "an older one, without the rule that it removes", access: policy(6, nil, "stays", "new")},
		{name: "after it", access: policy(8, ivy, "stays", "new", "new"), made: 5},
		{name: "somebody else removed the rule", access: policy(8, nil, "stays", "new"), made: 1},
		{name: "all but the new rule", access: policy(8, ivy, "stays", "new"), made: 2},
	} {
		if made := save.madeIn(each.access); len(made) != each.made {
			t.Errorf("%s: it has %d edits, want %d", each.name, len(made), each.made)
		}
	}
}

// What a save leaves of a draft that another page changed meanwhile.
func TestSidecarTeamRulesDraftWithoutASave(t *testing.T) {
	says := func(note string) *sidecarTeamRuleFields { return &sidecarTeamRuleFields{note: note} }
	grant := SidecarTeamAccessRuleGrant
	draft := (*sidecarTeamRulesDraft)(nil).add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditAdd, kind: grant, fields: says("new")}).
		add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditSet, kind: grant, at: sidecarTeamRuleAt{index: 2, text: "old"}, fields: says("set")}).
		add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditRoleAdd, role: &sidecarTeamOwnRoleFields{id: "role", name: "Night"}})
	save := &sidecarTeamRulesSave{edits: draft.edits, texts: map[int64]string{draft.edits[0].serial: "{ new }", draft.edits[1].serial: "{ set }"}}
	// the draft with edit in the place of the one with its id
	changed := func(id int64, change func(edit *sidecarTeamRulesEdit)) *sidecarTeamRulesDraft {
		return draft.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit {
			next := *edits[id-1]
			change(&next)
			edits[id-1] = &next
			return edits
		})
	}
	for _, each := range []struct {
		name  string
		held  *sidecarTeamRulesDraft
		wants string
	}{
		{name: "nothing", held: draft},
		{name: "the added rule as it was", held: changed(1, func(edit *sidecarTeamRulesEdit) { edit.fields = says("new") })},
		{name: "the added rule", held: changed(1, func(edit *sidecarTeamRulesEdit) { edit.fields = says("newer") }), wants: "rule_set { new } newer"},
		{name: "the added role", held: changed(3, func(edit *sidecarTeamRulesEdit) { edit.role = &sidecarTeamOwnRoleFields{id: "role", name: "Day"} }), wants: "role_set Day"},
		{name: "the changed rule", held: draft.with(func(edits []*sidecarTeamRulesEdit) []*sidecarTeamRulesEdit { return slices.Delete(edits, 1, 2) }).
			add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditSet, kind: grant, at: sidecarTeamRuleAt{index: 2, text: "old"}, fields: says("set again")}), wants: "rule_set { set } set again"},
		{name: "a rule of a draft begun since", held: (*sidecarTeamRulesDraft)(nil).add(sidecarTeamRulesEdit{act: sidecarTeamRulesEditAdd, kind: grant, fields: says("other")}),
			wants: "rule_add  other"},
	} {
		left := []string{}
		for _, edit := range each.held.without(save).edits {
			if edit.role != nil {
				left = append(left, edit.act+" "+edit.role.name)
			} else {
				left = append(left, edit.act+" "+edit.at.text+" "+edit.fields.note)
			}
		}
		if said := strings.Join(left, ", "); said != each.wants {
			t.Errorf("%s: %q is left, want %q", each.name, said, each.wants)
		}
	}
}

// A policy that can't be saved as it would be says why, and each repair is an edit
// of the draft that works the change out again. A hard warning waits for its yes.
func TestSidecarTeamRulesBlockedChange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		source.rulesPlanOf = func(edits []*sidecarTeamRulesEdit) (*sidecarTeamRulesPlan, error) {
			has := func(act string) bool {
				return slices.ContainsFunc(edits, func(edit *sidecarTeamRulesEdit) bool { return edit.act == act })
			}
			plan := &sidecarTeamRulesPlan{warnings: []*sidecarTeamRulesPlanWarning{{id: SidecarTeamRulesWarnYou, hard: true, memberIds: []string{testTeamMemberId}}}}
			switch {
			case !has(sidecarTeamRulesEditPersonDrop):
				plan.departed = []string{"gone@fleet.example"}
			case !has(sidecarTeamRulesEditCheckRemove):
				plan.failed = []*sidecarTeamRulesPlanFailed{{at: sidecarTeamRuleAt{text: "{ a test }"}, list: "accept", asker: "group:ops", check: "tag:db#dial"}}
			default:
				plan.digest = "repaired"
			}
			return plan, nil
		}
		view := openTestTeamRulesView(t, ownerCtx, source)
		view.RemoveRule("rule-db")
		view.Review()
		sidecarViewSettle()
		change := view.GetSnapshot().Change
		if change.StateId != SidecarTeamRulesStepBlocked || change.CanConfirm || change.Departed.Len() != 1 {
			t.Fatalf("with somebody who left: %+v", change)
		}
		view.DropDeparted(change.Id)
		sidecarViewSettle()
		if change = view.GetSnapshot().Change; change.StateId != SidecarTeamRulesStepBlocked || change.Failed.Len() != 1 || !change.Failed.Get(0).WantsAllowed {
			t.Fatalf("with a test that fails: %+v", change)
		}
		view.RemoveCheck(change.Id, change.Failed.Get(0).Key)
		sidecarViewSettle()
		change = view.GetSnapshot().Change
		if change.StateId != SidecarTeamRulesStepConfirm || !change.NeedsUnderstood || change.CanConfirm || !change.Warnings.Get(0).Subjects.Get(0).Me || view.GetSnapshot().Draft.EditCount != 3 {
			t.Fatalf("repaired: %+v", change)
		}
		view.ConfirmChange(change.Id)
		sidecarViewSettle()
		if len(source.saved) != 0 {
			t.Fatal("a hard warning was saved without its yes")
		}
		view.SetChangeUnderstood(change.Id, true)
		view.ConfirmChange(change.Id)
		sidecarViewSettle()
		if !slices.Equal(source.saved, []string{"repaired"}) {
			t.Errorf("saved %q", source.saved)
		}
	})
}

// Offline a person drafts and reviews nothing; a role that may not, and a Team with
// no policy of its own, draft nothing; and that Team takes its first policy.
func TestSidecarTeamRulesWhoDrafts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		source.move(func(facts *sidecarTeamFacts) { facts.standing.offline = true }, false)
		view.RemoveRule("rule-db")
		view.Review()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.EditReasonId != "" || snapshot.Draft.EditCount != 1 || snapshot.Draft.ReviewReasonId != SidecarTeamNotOffline || snapshot.Change != nil {
			t.Errorf("offline: %q, %+v, %+v", snapshot.EditReasonId, snapshot.Draft, snapshot.Change)
		}
		source.move(func(facts *sidecarTeamFacts) {
			facts.standing.offline, facts.standing.role = false, SidecarTeamRoleItAdmin
		}, false)
		sidecarViewSettle()
		view.RemoveRule("rule-own")
		view.Review()
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.EditReasonId != SidecarTeamNotRole || snapshot.Draft.EditCount != 1 || snapshot.Change != nil {
			t.Errorf("an IT admin: %q, %+v", snapshot.EditReasonId, snapshot.Draft)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleOwner }, false)
		source.save(func(policy *sidecarTeamAccess) { policy.hasDocument = false })
		sidecarViewSettle()
		view.DiscardDraft()
		view.AddRule(SidecarTeamAccessRuleGrant)
		view.StartPolicy()
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.EditReasonId != SidecarTeamRulesNoPolicy || snapshot.Editor != nil || snapshot.Change == nil || snapshot.Change.ChangeId != SidecarTeamRulesStart ||
			len(source.planned) != 1 || source.planned[0].edits[0].act != sidecarTeamRulesEditStart {
			t.Errorf("no policy: %q, %+v, planned %d", snapshot.EditReasonId, snapshot.Change, len(source.planned))
		}
	})
}

// The filter by a role falls when the policy has the role no more, so the page never
// says that a Team without the role has no rules.
func TestSidecarTeamRulesForgetsARoleThatIsGone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		view.SetRole("group:design")
		sidecarViewSettle()
		if len(view.shown()) != 2 {
			t.Fatalf("of the group it shows %q", view.shown())
		}
		source.save(func(policy *sidecarTeamAccess) {
			policy.roles = slices.DeleteFunc(slices.Clone(policy.roles), func(role *sidecarTeamAccessRole) bool { return role.key == "group:design" })
		})
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Role != nil || len(view.shown()) != 4 {
			t.Errorf("without the group: %+v, %q", snapshot.Role, view.shown())
		}
	})
}

// The rules of one of the Team's own roles have those that the draft adds for its group
// among them.
func TestSidecarTeamRulesOfAnOwnRoleShowTheDraft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamOwnRolesSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		view.SetRole(sidecarTeamOwnRoleKey(testTeamOwnRoleId))
		view.AddRule(SidecarTeamAccessRuleGrant)
		view.AddRulePart(SidecarTeamRuleFieldFrom, "group:ops")
		view.AddRulePart(SidecarTeamRuleFieldTo, "tag:db")
		view.SetRuleWay("dial", true)
		view.KeepRule()
		sidecarViewSettle()
		if marks := view.marks(); !slices.Equal(marks, []string{"draft:1 added"}) || view.GetSnapshot().Draft.EditCount != 1 {
			t.Errorf("of the role it shows %q", marks)
		}
	})
}

// A thousand rules and five hundred people: the page opens in one read with a window
// of rows, an edit sends the rows that it changed and asks nobody, and so does a
// letter typed into the choices.
func TestSidecarTeamRulesOfAThousandRules(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamRulesSource()
		policy := source.policy
		for i := range 500 {
			policy.emails[fmt.Sprintf("member-%d", i)] = fmt.Sprintf("person-%03d@fleet.example", i)
		}
		for i := range 1000 {
			policy.rules = append(policy.rules, &sidecarTeamAccessRule{
				id: fmt.Sprintf("rule-%d", i), kind: SidecarTeamAccessRuleGrant, number: int64(i + 4), text: fmt.Sprintf("{ many %d }", i),
				from: []string{"group:ops"}, to: []string{"tag:db"}, allow: []string{"dial"}, ports: []string{fmt.Sprintf("tcp:%d", i+1)},
			})
		}
		view := openTestTeamRulesView(t, ownerCtx, source)
		if len(view.rules.rows) != sidecarTeamAccessPageRowCount || source.readCount != 1 {
			t.Fatalf("opened with %d rows in %d reads", len(view.rules.rows), source.readCount)
		}
		version := view.GetSnapshot().Version
		view.RemoveRule("rule-3")
		sidecarViewSettle()
		if snapshot := view.GetSnapshotSince(version); snapshot.Rows.Len() != 1 || snapshot.Draft.EditCount != 1 {
			t.Errorf("a removal sends %d rows", snapshot.Rows.Len())
		}
		view.AddRule(SidecarTeamAccessRuleGrant)
		sidecarViewSettle()
		version = view.GetSnapshot().Version
		view.SetRuleChoices(SidecarTeamRuleFieldFrom, "person-4")
		sidecarViewSettle()
		if snapshot := view.GetSnapshotSince(version); snapshot.Rows.Len() != 0 || snapshot.Editor.Choices.Len() != sidecarTeamAccessChoiceCount || !snapshot.Editor.MoreChoices {
			t.Errorf("typing sends %d rows and %d choices", snapshot.Rows.Len(), snapshot.Editor.Choices.Len())
		}
		if source.readCount != 1 || len(source.planned) != 0 {
			t.Errorf("%d reads and %d plans for edits", source.readCount, len(source.planned))
		}
	})
}
