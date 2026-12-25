//go:build !ios_extension

package sdk

// sidecar_team_rules_change_test.go -- a change of the rules on their page
// (sidecar_team_rules_change.go), over the policy of
// sidecar_team_roles_view_controller_test.go.

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func newTestOwnSessionsSource() *testTeamAccessSource {
	source := newTestTeamAccessSource()
	source.policy.ownSessions = SidecarTeamOwnSessionsOn
	source.planOf = func(on bool) (*sidecarTeamRulesPlan, error) {
		if on {
			return &sidecarTeamRulesPlan{added: []string{"everyone's own"}, digest: "plan-on"}, nil
		}
		return &sidecarTeamRulesPlan{
			removed: []string{"everyone's own", "one group's own"}, digest: "plan-off",
			leftOut: []sidecarTeamLeftOut{{record: SidecarTeamRecordServices, memberId: "member-ben"}},
			pending: []sidecarTeamLeftOut{{record: SidecarTeamRecordPolicy, memberId: "member-ben"}},
		}, nil
	}
	return source
}

// The person sees each rule that goes, what is left out and what else comes in force, confirms, and that plan
// is saved, once; the switch moves with the policy and not before it.
func TestSidecarTeamOwnSessionsSavesThePlanShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestOwnSessionsSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		if snapshot := view.GetSnapshot(); snapshot.OwnSessions.StateId != SidecarTeamOwnSessionsOn || snapshot.OwnSessions.EditReasonId != "" || snapshot.Change != nil {
			t.Fatalf("the switch is %+v, with the change %+v", snapshot.OwnSessions, snapshot.Change)
		}
		view.OpenOwnSessions(false)
		sidecarViewSettle()
		change := view.GetSnapshot().Change
		if change == nil || change.StateId != SidecarTeamRulesStepConfirm || change.ChangeId != SidecarTeamRulesOwnSessionsOff ||
			!slices.Equal(change.Removed.getAll(), []string{"everyone's own", "one group's own"}) || change.Added.Len() != 0 ||
			change.LeftOut.Len() != 1 || change.LeftOut.Get(0).RecordId != SidecarTeamRecordServices || change.LeftOut.Get(0).Signer.Email != "ben@fleet.example" ||
			change.Pending.Len() != 1 || change.Pending.Get(0).RecordId != SidecarTeamRecordPolicy || change.Pending.Get(0).Signer.Email != "ben@fleet.example" {
			t.Fatalf("the change is %+v", change)
		}
		if len(source.saved) != 0 {
			t.Fatal("it is saved before it is confirmed")
		}
		view.ConfirmChange(change.Id + 1)
		view.ConfirmChange(change.Id)
		view.ConfirmChange(change.Id)
		sidecarViewSettle()
		if !slices.Equal(source.saved, []string{"plan-off"}) {
			t.Errorf("saved %q", source.saved)
		}
		snapshot := view.GetSnapshot()
		if snapshot.Change.StateId != SidecarTeamRulesStepDone || snapshot.OwnSessions.StateId != SidecarTeamOwnSessionsOn {
			t.Errorf("before the policy is read again: %+v, the switch %+v", snapshot.Change, snapshot.OwnSessions)
		}
		source.save(func(policy *sidecarTeamAccess) { policy.ownSessions = SidecarTeamOwnSessionsOff })
		sidecarViewSettle()
		view.CloseChange(change.Id)
		sidecarViewSettle()
		if snapshot = view.GetSnapshot(); snapshot.Change != nil || snapshot.OwnSessions.StateId != SidecarTeamOwnSessionsOff {
			t.Errorf("after it: %+v, the switch %+v", snapshot.Change, snapshot.OwnSessions)
		}
	})
}

// A policy that moved, a role that went and a device that saves nothing each say so,
// and nothing is tried again by itself.
func TestSidecarTeamOwnSessionsRefusals(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestOwnSessionsSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		for _, each := range []struct {
			err    error
			state  string
			reason string
		}{
			{err: &sidecarTeamError{code: SidecarTeamErrorChanged}, state: SidecarTeamRulesStepChanged},
			{err: &sidecarTeamError{code: SidecarTeamErrorRole}, state: SidecarTeamRulesStepFailed, reason: SidecarTeamErrorRole},
			{err: errors.New("no answer"), state: SidecarTeamRulesStepFailed, reason: SidecarTeamErrorFailed},
			// the policy may have it
			{err: &sidecarTeamError{code: SidecarTeamErrorUnknown}, state: SidecarTeamRulesStepFailed, reason: SidecarTeamErrorUnknown},
		} {
			source.set(func(*testTeamSource) { source.saveErr = each.err })
			view.OpenOwnSessions(false)
			sidecarViewSettle()
			view.ConfirmChange(view.GetSnapshot().Change.Id)
			sidecarViewSettle()
			change := view.GetSnapshot().Change
			if change.StateId != each.state || change.ErrorId != each.reason || len(source.saved) != 0 {
				t.Errorf("%v: %+v, saved %q", each.err, change, source.saved)
			}
			view.ConfirmChange(change.Id)
			sidecarViewSettle()
			if again := view.GetSnapshot().Change; again.StateId != each.state {
				t.Errorf("%v: confirmed again it is %s", each.err, again.StateId)
			}
		}

		for _, each := range []struct {
			plan   *sidecarTeamRulesPlan
			state  string
			reason string
		}{
			{plan: &sidecarTeamRulesPlan{}, state: SidecarTeamRulesStepChanged},
			{plan: &sidecarTeamRulesPlan{digest: "seen", previewOnly: true}, state: SidecarTeamRulesStepFailed, reason: SidecarTeamRulesErrorDevice},
		} {
			source.planOf = func(on bool) (*sidecarTeamRulesPlan, error) { return each.plan, nil }
			view.OpenOwnSessions(true)
			sidecarViewSettle()
			if change := view.GetSnapshot().Change; change.StateId != each.state || change.ErrorId != each.reason {
				t.Errorf("the plan %+v: %+v", each.plan, change)
			}
		}
	})
}

// The switch for approving with a computer's own unlock: what is shown is what is saved. A save without an answer is
// said to be made once the policy has it, and not before. A policy whose own test fails takes none.
func TestSidecarTeamComputerUnlock(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestOwnSessionsSource()
		source.policy.computerUnlock, source.policy.unlockRuleCount = SidecarTeamUnlockOn, 2
		view := openTestTeamRulesView(t, ownerCtx, source)
		if shown := view.GetSnapshot().ComputerUnlock; shown.StateId != SidecarTeamUnlockOn || shown.EditReasonId != "" || shown.RuleCount != 2 {
			t.Fatalf("the switch is %+v", shown)
		}
		confirm := func(on bool) *SidecarTeamRulesChange {
			t.Helper()
			view.OpenComputerUnlock(on)
			sidecarViewSettle()
			change := view.GetSnapshot().Change
			if change == nil || change.StateId != SidecarTeamRulesStepConfirm {
				t.Fatalf("the change is %+v", change)
			}
			view.ConfirmChange(change.Id)
			sidecarViewSettle()
			return view.GetSnapshot().Change
		}

		source.set(func(*testTeamSource) { source.saveErr = &sidecarTeamError{code: SidecarTeamErrorUnknown} })
		if change := confirm(false); change.ChangeId != SidecarTeamRulesUnlockOff || change.StateId != SidecarTeamRulesStepFailed || change.ErrorId != SidecarTeamErrorUnknown {
			t.Errorf("without an answer: %+v", change)
		}
		source.save(func(policy *sidecarTeamAccess) {
			policy.computerUnlock, policy.unlockRuleCount = SidecarTeamUnlockOff, 0
		})
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Change.StateId != SidecarTeamRulesStepDone || snapshot.Change.ErrorId != "" || snapshot.ComputerUnlock.StateId != SidecarTeamUnlockOff {
			t.Errorf("the policy has it: %+v, the switch %+v", snapshot.Change, snapshot.ComputerUnlock)
		}

		source.set(func(*testTeamSource) { source.saveErr = nil })
		if change := confirm(true); change.ChangeId != SidecarTeamRulesUnlockOn || change.StateId != SidecarTeamRulesStepDone || !slices.Equal(source.saved, []string{"plan-on"}) {
			t.Errorf("turned on: %+v, saved %q", change, source.saved)
		}

		source.planOf = func(on bool) (*sidecarTeamRulesPlan, error) {
			return &sidecarTeamRulesPlan{digest: "seen", failedTests: 1}, nil
		}
		view.OpenComputerUnlock(true)
		sidecarViewSettle()
		change := view.GetSnapshot().Change
		view.ConfirmChange(change.Id)
		sidecarViewSettle()
		if change.StateId != SidecarTeamRulesStepFailed || change.ErrorId != SidecarTeamRulesErrorTests || change.CanConfirm || len(source.saved) != 1 {
			t.Errorf("a test of the policy fails: %+v, saved %q", change, source.saved)
		}

		view.CloseChange(change.Id)
		for _, each := range []struct {
			change func(policy *sidecarTeamAccess)
			reason string
		}{
			{change: func(policy *sidecarTeamAccess) { policy.computerUnlock = "" }, reason: SidecarViewUpdateRequired},
			{change: func(policy *sidecarTeamAccess) {
				policy.computerUnlock, policy.hasDocument = SidecarTeamUnlockOn, false
			}, reason: SidecarTeamRulesNoPolicy},
		} {
			source.save(each.change)
			sidecarViewSettle()
			view.OpenComputerUnlock(false)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.ComputerUnlock.EditReasonId != each.reason || snapshot.Change != nil {
				t.Errorf("with %q: %+v, the change %+v", each.reason, snapshot.ComputerUnlock, snapshot.Change)
			}
		}
	})
}

// Who can't change a rule sees where the switch stands and why, and opens no change.
func TestSidecarTeamOwnSessionsIsOffered(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestOwnSessionsSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		for _, each := range []struct {
			change func(policy *sidecarTeamAccess)
			state  string
			reason string
		}{
			{change: func(policy *sidecarTeamAccess) { policy.ownSessions = SidecarTeamOwnSessionsEnclavesOff }, state: SidecarTeamOwnSessionsEnclavesOff,
				reason: SidecarTeamOwnSessionsEnclavesOff},
			{change: func(policy *sidecarTeamAccess) { policy.ownSessions = "" }, reason: SidecarViewUpdateRequired},
			{change: func(policy *sidecarTeamAccess) {
				policy.ownSessions, policy.hasDocument = SidecarTeamOwnSessionsOn, false
			}, state: SidecarTeamOwnSessionsOn, reason: SidecarTeamRulesNoPolicy},
		} {
			source.save(each.change)
			sidecarViewSettle()
			if shown := view.GetSnapshot().OwnSessions; shown.StateId != each.state || shown.EditReasonId != each.reason {
				t.Errorf("the switch is %+v, want %q with %q", shown, each.state, each.reason)
			}
			view.OpenOwnSessions(true)
			sidecarViewSettle()
			if change := view.GetSnapshot().Change; change != nil {
				t.Errorf("with %q a change opens: %+v", each.reason, change)
			}
		}
	})
}
