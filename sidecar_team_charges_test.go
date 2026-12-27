//go:build !ios_extension

package sdk

// sidecar_team_charges_test.go -- the switch for what the Team pays: who sees it,
// that turning it off asks first, that each change is sent once, and what a lost
// answer and a late read leave.

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
)

func openTestTeamCharges(t *testing.T, ownerCtx context.Context, allowed bool, canChange bool) (*testTeamView, *testTeamSource) {
	t.Helper()
	source := newTestTeamSource()
	source.chargesNow = &sidecarTeamChargesNow{allowed: allowed, canChange: canChange}
	return openTestTeamView(t, ownerCtx, source), source
}

// Opens the question to turn the switch off.
func (self *testTeamView) chargesOff() *SidecarTeamChargesChange {
	self.t.Helper()
	self.OpenCharges(false)
	sidecarViewSettle()
	change := self.GetSnapshot().Charges.Change
	if change == nil || change.StateId != SidecarTeamStepConfirm || change.Allowed {
		self.t.Fatalf("the question is %+v", change)
	}
	return change
}

// The server says who may change it, whatever the role; everyone in the Team sees
// it.
func TestSidecarTeamChargesAreShownAsTheServerSays(t *testing.T) {
	for _, each := range []struct {
		role      string
		canChange bool
		reason    string
	}{
		{SidecarTeamRoleOwner, true, ""},
		{SidecarTeamRoleBillingAdmin, true, ""},
		{SidecarTeamRoleMember, false, SidecarTeamNotRole},
		{SidecarTeamRoleOwner, false, SidecarTeamNotRole},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamSource()
			source.now.standing.role = each.role
			source.chargesNow = &sidecarTeamChargesNow{allowed: true, canChange: each.canChange}
			view := openTestTeamView(t, ownerCtx, source)
			snapshot := view.GetSnapshot()
			row := testTeamRow(t, snapshot, SidecarTeamRowCharges)
			if !snapshot.Charges.Allowed || snapshot.Charges.ReasonId != each.reason || row.ReasonId != each.reason || snapshot.Charges.Change != nil {
				t.Errorf("%s: %+v", each.role, *snapshot.Charges)
			}
			view.OpenCharges(false)
			sidecarViewSettle()
			if asked := view.GetSnapshot().Charges.Change != nil; asked != each.canChange {
				t.Errorf("%s: asked %t", each.role, asked)
			}
			if source.chargesReads != 1 || len(source.chargesSent) != 0 {
				t.Errorf("%s: %d reads, %d sent", each.role, source.chargesReads, len(source.chargesSent))
			}
		})
	}
}

// No row where there is no switch, and one that says so where it was not read.
func TestSidecarTeamChargesThatAreNotThere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		// an older server
		view := openTestTeamView(t, ownerCtx, newTestTeamSource())
		if view.GetSnapshot().Charges != nil {
			t.Error("a switch that the server does not have")
		}

		// the person's own network
		personal := newTestTeamSource()
		personal.now.team, personal.now.tier, personal.now.memberId, personal.now.standing = false, "free", "", sidecarTeamStanding{}
		view = openTestTeamView(t, ownerCtx, personal)
		view.Refresh()
		sidecarViewSettle()
		if view.GetSnapshot().Charges != nil || personal.chargesReads != 0 {
			t.Errorf("a personal network's switch, %d reads", personal.chargesReads)
		}

		failed := newTestTeamSource()
		failed.chargesNow, failed.chargesErr = &sidecarTeamChargesNow{allowed: true, canChange: true}, &sidecarTeamError{code: SidecarTeamErrorFailed}
		view = openTestTeamView(t, ownerCtx, failed)
		if charges := view.GetSnapshot().Charges; charges == nil || charges.ReasonId != SidecarTeamNotUnread {
			t.Errorf("a read that failed: %+v", charges)
		}
		view.OpenCharges(true)
		sidecarViewSettle()
		if len(failed.chargesSent) != 0 {
			t.Error("a switch nobody could read was changed")
		}
		failed.set(func(source *testTeamSource) { source.chargesErr = nil })
		view.Refresh()
		sidecarViewSettle()
		if charges := view.GetSnapshot().Charges; charges.ReasonId != "" || !charges.Allowed {
			t.Errorf("after Retry: %+v", charges)
		}
		// a later failure takes nothing away
		failed.set(func(source *testTeamSource) { source.chargesErr = &sidecarTeamError{code: SidecarTeamErrorFailed} })
		view.Refresh()
		sidecarViewSettle()
		if charges := view.GetSnapshot().Charges; charges.ReasonId != "" || !charges.Allowed {
			t.Errorf("after a refresh that failed: %+v", charges)
		}
	})
}

// Turning it off asks first and says what follows; turning it on does neither.
// Each is sent once.
func TestSidecarTeamChargesAreSentOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestTeamCharges(t, ownerCtx, true, true)
		closed := view.chargesOff()
		view.CloseCharges(closed.Id)
		view.ConfirmCharges(closed.Id)
		sidecarViewSettle()
		if view.GetSnapshot().Charges.Change != nil || len(source.chargesSent) != 0 {
			t.Fatalf("a question that was closed sent %v", source.chargesSent)
		}

		change := view.chargesOff()
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.ConfirmCharges(closed.Id)
		view.ConfirmCharges(change.Id)
		view.ConfirmCharges(change.Id)
		view.CloseCharges(change.Id)
		view.OpenCharges(false)
		synctest.Wait()
		charges := view.GetSnapshot().Charges
		if charges.ReasonId != SidecarTeamNotBusy || charges.Change == nil || charges.Change.StateId != SidecarTeamStepSending || !charges.Allowed {
			t.Fatalf("while it is sent: %+v, %+v", charges, charges.Change)
		}
		close(hold)
		sidecarViewSettle()
		charges = view.GetSnapshot().Charges
		if charges.Allowed || charges.ReasonId != "" || charges.Change == nil || charges.Change.StateId != SidecarTeamStepDone {
			t.Fatalf("after it: %+v, %+v", charges, charges.Change)
		}

		view.OpenCharges(true)
		sidecarViewSettle()
		charges = view.GetSnapshot().Charges
		if !charges.Allowed || charges.Change != nil || !slices.Equal(source.chargesSent, []bool{false, true}) {
			t.Fatalf("turned on: %+v, sent %v", charges, source.chargesSent)
		}
	})
}

// A refusal says why and changes nothing. After an answer that was lost the value
// is read, and nothing is sent again.
func TestSidecarTeamChargesAfterARefusalAndALostAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestTeamCharges(t, ownerCtx, true, true)
		send := func(err error, now bool, canChange bool) *SidecarTeamCharges {
			t.Helper()
			change := view.chargesOff()
			source.set(func(source *testTeamSource) {
				source.setChargesErr = err
				source.chargesNow = &sidecarTeamChargesNow{allowed: now, canChange: canChange}
			})
			view.ConfirmCharges(change.Id)
			sidecarViewSettle()
			return view.GetSnapshot().Charges
		}
		charges := send(&sidecarTeamError{code: SidecarTeamErrorUnknown}, true, true)
		if !charges.Allowed || charges.Change.StateId != SidecarTeamStepFailed || charges.Change.ErrorId != SidecarTeamErrorUnknown {
			t.Errorf("not done: %+v, %+v", charges, charges.Change)
		}
		// the server did it, and only its answer was lost
		charges = send(&sidecarTeamError{code: SidecarTeamErrorUnknown}, false, true)
		if charges.Allowed || charges.Change.StateId != SidecarTeamStepDone || charges.Change.ErrorId != "" {
			t.Errorf("done: %+v, %+v", charges, charges.Change)
		}
		source.set(func(source *testTeamSource) { source.setChargesErr = nil })
		view.OpenCharges(true)
		sidecarViewSettle()
		// the role moved
		charges = send(&sidecarTeamError{code: SidecarTeamErrorRole}, true, false)
		if !charges.Allowed || charges.ReasonId != SidecarTeamNotRole || charges.Change.ErrorId != SidecarTeamErrorRole {
			t.Errorf("refused: %+v, %+v", charges, charges.Change)
		}
		if !slices.Equal(source.chargesSent, []bool{false, false, true, false}) {
			t.Errorf("sent %v", source.chargesSent)
		}
	})
}

// A read from before a change does not show the value from before it.
func TestSidecarTeamChargesDropALateRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestTeamCharges(t, ownerCtx, true, true)
		change := view.chargesOff()
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.Refresh()
		synctest.Wait()
		reads := source.chargesReads
		view.ConfirmCharges(change.Id)
		synctest.Wait()
		// none is asked while the change is on its way
		view.Refresh()
		synctest.Wait()
		close(hold)
		sidecarViewSettle()
		if charges := view.GetSnapshot().Charges; charges.Allowed || reads != 2 || source.chargesReads != reads {
			t.Errorf("%+v after %d reads, %d before", charges, source.chargesReads, reads)
		}
	})
}

// A question ends with the screen and with the person's place in the Team. One
// that was sent is done all the same, and the screen that comes back reads it.
func TestSidecarTeamChargesEndWithTheirScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestTeamCharges(t, ownerCtx, true, true)
		view.chargesOff()
		view.Stop()
		view.Start()
		sidecarViewSettle()
		if view.GetSnapshot().Charges.Change != nil || source.chargesReads != 2 {
			t.Errorf("the question came back, after %d reads", source.chargesReads)
		}
		change := view.chargesOff()
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.ConfirmCharges(change.Id)
		synctest.Wait()
		view.Stop()
		close(hold)
		sidecarViewSettle()
		view.Start()
		sidecarViewSettle()
		if charges := view.GetSnapshot().Charges; charges.Allowed || !slices.Equal(source.chargesSent, []bool{false}) {
			t.Errorf("%+v, sent %v", charges, source.chargesSent)
		}
		source.read(func(facts *sidecarTeamFacts) { facts.standing = sidecarTeamStanding{} })
		sidecarViewSettle()
		if view.GetSnapshot().Charges != nil {
			t.Error("a switch for someone who is not in the Team")
		}
	})
}

// A burst of the config's entries reads the switch no second time.
func TestSidecarTeamChargesAreReadOnceForAScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestTeamCharges(t, ownerCtx, true, true)
		for i := range 1000 {
			source.read(func(facts *sidecarTeamFacts) { facts.devices.count = int64(i) })
		}
		sidecarViewSettle()
		if source.chargesReads != 1 || !view.GetSnapshot().Charges.Allowed {
			t.Errorf("%d reads", source.chargesReads)
		}
	})
}
