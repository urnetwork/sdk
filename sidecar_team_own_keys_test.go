//go:build !ios_extension

package sdk

// sidecar_team_own_keys_test.go -- the Team page's switch "Members' own keys": who
// sees it and why it is off, that turning it off asks first, that each change is
// sent once, and what a lost answer and changed rules leave.

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
)

func openTestTeamOwnKeys(t *testing.T, ownerCtx context.Context, now *sidecarTeamOwnKeysNow) (*testTeamView, *testTeamSource) {
	t.Helper()
	source := newTestTeamSource()
	source.ownKeysNow = now
	return openTestTeamView(t, ownerCtx, source), source
}

// Opens the question to turn the switch off.
func (self *testTeamView) ownKeysOff() *SidecarTeamOwnKeysChange {
	self.t.Helper()
	self.OpenOwnKeys(false)
	sidecarViewSettle()
	change := self.GetSnapshot().OwnKeys.Change
	if change == nil || change.StateId != SidecarTeamStepConfirm || change.Allowed {
		self.t.Fatalf("the question is %+v", change)
	}
	return change
}

// The rules say what is allowed, and this device whether it may change that.
func TestSidecarTeamOwnKeysAreShownAsTheRulesSay(t *testing.T) {
	for _, now := range []sidecarTeamOwnKeysNow{
		{allowed: true}, {allowed: true, some: true}, {}, {allowed: true, reason: SidecarTeamNotRole}, {allowed: true, reason: SidecarTeamNotHere},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			view, source := openTestTeamOwnKeys(t, ownerCtx, &now)
			snapshot := view.GetSnapshot()
			keys, row := snapshot.OwnKeys, testTeamRow(t, snapshot, SidecarTeamRowOwnKeys)
			if keys.Allowed != now.allowed || keys.Some != now.some || keys.ReasonId != now.reason || row.ReasonId != now.reason || keys.Change != nil {
				t.Errorf("%+v is shown as %+v", now, *keys)
			}
			// a press asks for what stands, or for what this person may not change
			view.OpenOwnKeys(now.allowed)
			if now.reason != "" {
				view.OpenOwnKeys(!now.allowed)
			}
			sidecarViewSettle()
			if view.GetSnapshot().OwnKeys.Change != nil || source.ownKeysReads != 1 || len(source.ownKeysSent) != 0 {
				t.Errorf("%+v: %d reads, %d sent", now, source.ownKeysReads, len(source.ownKeysSent))
			}
		})
	}
}

// No row where the network takes no such rules and in the person's own network, and
// one that says so where the read failed.
func TestSidecarTeamOwnKeysThatAreNotThere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestTeamView(t, ownerCtx, newTestTeamSource())
		if view.GetSnapshot().OwnKeys != nil {
			t.Error("a switch in a network that takes no such rules")
		}

		personal := newTestTeamSource()
		personal.now.team, personal.now.tier, personal.now.memberId, personal.now.standing = false, "free", "", sidecarTeamStanding{}
		view = openTestTeamView(t, ownerCtx, personal)
		view.Refresh()
		sidecarViewSettle()
		if view.GetSnapshot().OwnKeys != nil || personal.ownKeysReads != 0 {
			t.Errorf("a personal network's switch, %d reads", personal.ownKeysReads)
		}

		failed := newTestTeamSource()
		failed.ownKeysNow, failed.ownKeysErr = &sidecarTeamOwnKeysNow{allowed: true}, &sidecarTeamError{code: SidecarTeamErrorFailed}
		view = openTestTeamView(t, ownerCtx, failed)
		if keys := view.GetSnapshot().OwnKeys; keys == nil || keys.ReasonId != SidecarTeamNotUnread {
			t.Errorf("a read that failed: %+v", keys)
		}
		view.OpenOwnKeys(true)
		sidecarViewSettle()
		if len(failed.ownKeysSent) != 0 {
			t.Error("a switch nobody could read was changed")
		}
		failed.set(func(source *testTeamSource) { source.ownKeysErr = nil })
		view.Refresh()
		sidecarViewSettle()
		if keys := view.GetSnapshot().OwnKeys; keys.ReasonId != "" || !keys.Allowed {
			t.Errorf("after Retry: %+v", keys)
		}
	})
}

// Turning it off asks first, turning it on doesn't. Each is sent once.
func TestSidecarTeamOwnKeysAreSentOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestTeamOwnKeys(t, ownerCtx, &sidecarTeamOwnKeysNow{allowed: true, some: true})
		closed := view.ownKeysOff()
		view.CloseOwnKeys(closed.Id)
		view.ConfirmOwnKeys(closed.Id)
		sidecarViewSettle()
		if view.GetSnapshot().OwnKeys.Change != nil || len(source.ownKeysSent) != 0 {
			t.Fatalf("a question that was closed sent %v", source.ownKeysSent)
		}

		change := view.ownKeysOff()
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.ConfirmOwnKeys(closed.Id)
		view.ConfirmOwnKeys(change.Id)
		view.ConfirmOwnKeys(change.Id)
		view.CloseOwnKeys(change.Id)
		view.OpenOwnKeys(false)
		synctest.Wait()
		keys := view.GetSnapshot().OwnKeys
		if keys.ReasonId != SidecarTeamNotBusy || keys.Change == nil || keys.Change.StateId != SidecarTeamStepSending || !keys.Allowed {
			t.Fatalf("while it is sent: %+v, %+v", keys, keys.Change)
		}
		close(hold)
		sidecarViewSettle()
		if keys = view.GetSnapshot().OwnKeys; keys.Allowed || keys.Some || keys.ReasonId != "" || keys.Change != nil {
			t.Fatalf("after it: %+v, %+v", keys, keys.Change)
		}
		view.OpenOwnKeys(true)
		sidecarViewSettle()
		if keys = view.GetSnapshot().OwnKeys; !keys.Allowed || keys.Change != nil || !slices.Equal(source.ownKeysSent, []bool{false, true}) {
			t.Fatalf("turned on: %+v, sent %v", keys, source.ownKeysSent)
		}
	})
}

// A refusal says why. After an answer that was lost the rules are read, and nothing
// is sent again; rules that another device changed are read too.
func TestSidecarTeamOwnKeysAfterALostAnswerAndOtherRules(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestTeamOwnKeys(t, ownerCtx, &sidecarTeamOwnKeysNow{allowed: true})
		send := func(code string, now sidecarTeamOwnKeysNow) *SidecarTeamOwnKeys {
			t.Helper()
			change := view.ownKeysOff()
			source.set(func(source *testTeamSource) {
				source.setOwnKeysErr, source.ownKeysNow = &sidecarTeamError{code: code}, &now
			})
			view.ConfirmOwnKeys(change.Id)
			sidecarViewSettle()
			return view.GetSnapshot().OwnKeys
		}
		if keys := send(SidecarTeamErrorUnknown, sidecarTeamOwnKeysNow{allowed: true}); !keys.Allowed || keys.Change == nil ||
			keys.Change.StateId != SidecarTeamStepFailed || keys.Change.ErrorId != SidecarTeamErrorUnknown {
			t.Errorf("not done: %+v, %+v", keys, keys.Change)
		}
		if keys := send(SidecarTeamErrorRole, sidecarTeamOwnKeysNow{allowed: true}); keys.Change == nil || keys.Change.ErrorId != SidecarTeamErrorRole {
			t.Errorf("refused: %+v, %+v", keys, keys.Change)
		}
		if keys := send(SidecarTeamErrorUnknown, sidecarTeamOwnKeysNow{}); keys.Allowed || keys.Change != nil {
			t.Errorf("done, its answer lost: %+v, %+v", keys, keys.Change)
		}
		if !slices.Equal(source.ownKeysSent, []bool{false, false, false}) {
			t.Errorf("sent %v", source.ownKeysSent)
		}

		reads := source.ownKeysReads
		source.set(func(source *testTeamSource) { source.ownKeysNow = &sidecarTeamOwnKeysNow{allowed: true, some: true} })
		source.rulesChanged()
		sidecarViewSettle()
		if keys := view.GetSnapshot().OwnKeys; !keys.Allowed || !keys.Some || source.ownKeysReads != reads+1 {
			t.Errorf("other rules: %+v after %d more reads", keys, source.ownKeysReads-reads)
		}
	})
}
