//go:build !ios_extension

package sdk

// sidecar_team_provider_removal_test.go -- the removal of an identity provider is
// asked with the people whose access stays open, is not made where others would keep
// theirs, and names them again once it is done.

import (
	"context"
	"testing"
)

func testProviderEffect(openCount int64, memberIds ...string) *sidecarTeamProviderEffect {
	effect := &sidecarTeamProviderEffect{openCount: openCount, boundedCount: 2, overCount: 1}
	for _, memberId := range memberIds {
		effect.open = append(effect.open, SidecarTeamOpenPerson{MemberId: memberId, Email: memberId + "@team.example", RoleId: SidecarTeamRoleMember})
	}
	return effect
}

func TestSidecarTeamProviderRemovalNamesWhoseAccessStaysOpen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInChangesSource()
		source.effect = testProviderEffect(3, "a", "b")
		source.effect.endsSync = true
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenRemove("one")
		change := view.settled().Change
		effect := change.Effect
		if change.StateId != SidecarTeamStepConfirm || !change.CanSend || effect == nil || effect.OpenCount != 3 || effect.Open.Len() != 2 || !effect.HasMoreOpen ||
			effect.Open.Get(0).Email != "a@team.example" || effect.BoundedCount != 2 || effect.OverCount != 1 || !effect.EndsSync {
			t.Fatalf("asked: %s", sidecarTestJson(t, change))
		}
		if len(source.changes) != 0 {
			t.Fatalf("before the yes it sent %v", source.changes)
		}

		// somebody more would keep an access: it is not made, and the person looks again
		source.set(func(*testTeamSource) { source.effect = testProviderEffect(4, "a", "b") })
		view.ConfirmChange(change.Id)
		if change = view.settled().Change; change.StateId != SidecarTeamStepFailed || change.ErrorId != SidecarTeamErrorChanged || change.CanSend || len(source.changes) != 0 {
			t.Fatalf("another plan: %+v after %v", change, source.changes)
		}

		view.OpenRemove("one")
		change = view.settled().Change
		view.ConfirmChange(change.Id)
		change = view.settled().Change
		if change.StateId != SidecarTeamStepDone || change.Effect.OpenCount != 4 || change.Effect.Open.Len() != 2 || len(source.changes) != 1 {
			t.Fatalf("made: %s after %v", sidecarTestJson(t, change), source.changes)
		}
	})
}

func TestSidecarTeamProviderRemovalWaitsForItsPlan(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSignInChangesSource()
		source.planErr = &sidecarTeamError{code: SidecarTeamErrorFailed}
		view := openTestTeamSignInView(t, ownerCtx, source)
		view.OpenRemove("one")
		change := view.settled().Change
		if change.StateId != SidecarTeamStepFailed || change.ErrorId != SidecarTeamErrorFailed || change.Effect != nil || change.CanSend {
			t.Fatalf("whose access stays open is not known: %+v", change)
		}
		view.ConfirmChange(change.Id)
		if view.settled(); len(source.changes) != 0 {
			t.Fatalf("it was removed all the same: %v", source.changes)
		}
		source.set(func(*testTeamSource) { source.planErr = nil })
		view.OpenRemove("one")
		if change = view.settled().Change; change.StateId != SidecarTeamStepConfirm || change.Effect == nil {
			t.Fatalf("asked again: %+v", change)
		}
	})
}

func TestSidecarTeamProviderEffectWithin(t *testing.T) {
	shown := testProviderEffect(2, "a", "b")
	syncEnds := testProviderEffect(2, "a", "b")
	syncEnds.endsSync = true
	for name, test := range map[string]struct {
		now, shown *sidecarTeamProviderEffect
		within     bool
	}{
		"the same":                       {testProviderEffect(2, "a", "b"), shown, true},
		"somebody left":                  {testProviderEffect(1, "b"), shown, true},
		"another in the place of one":    {testProviderEffect(2, "a", "c"), shown, false},
		"one more":                       {testProviderEffect(3, "a", "b", "c"), shown, false},
		"the sync ends, which was said":  {testProviderEffect(2, "a", "b"), syncEnds, true},
		"the sync ends, and nobody said": {syncEnds, shown, false},
		"more than are named, as many":   {testProviderEffect(300, "a", "c"), testProviderEffect(300, "a", "b"), true},
		"nothing was shown":              {testProviderEffect(0), nil, false},
	} {
		if within := test.now.within(test.shown); within != test.within {
			t.Errorf("%s: %t", name, within)
		}
	}
}
