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
