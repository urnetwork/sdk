//go:build !ios_extension

package sdk

// sidecar_team_billing_view_controller_test.go -- the billing page's controller
// over bills a test sets: who sees them, and what it never says.

import (
	"context"
	"testing"
)

type testTeamBillingSource struct {
	*testTeamSource
	listed    *sidecarTeamBills
	listedErr error
	readCount int
}

func (self *testTeamBillingSource) bills(ctx context.Context) (*sidecarTeamBills, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.readCount += 1
	return self.listed, self.listedErr
}

func openTestTeamBillingView(ownerCtx context.Context, source *testTeamBillingSource) *SidecarTeamBillingViewController {
	view := newSidecarTeamBillingViewController(ownerCtx, source, &testTeamMember{})
	view.Start()
	sidecarViewSettle()
	return view
}

func newTestTeamBillingSource() *testTeamBillingSource {
	return &testTeamBillingSource{testTeamSource: newTestTeamSource(), listed: &sidecarTeamBills{hasPortal: true, bills: []*SidecarTeamBill{
		sidecarTeamBillOf("stripe", "yearly", "2027-03-01T00:00:00Z", SidecarTeamBillRenews, true, ""),
		sidecarTeamBillOf("apple", "monthly", "", SidecarTeamBillUnknown, false, "https://store.example/subscriptions"),
		sidecarTeamBillOf("solana", "yearly", "2027-03-01T00:00:00Z", SidecarTeamBillEnds, false, "javascript:alert(1)"),
	}}}
}

// The seats and the bills, each with where it is managed, and that the Team's own
// subscription is not among them.
func TestSidecarTeamBillingShowsWhereABillIsManaged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamBillingSource()
		source.now.standing.role = SidecarTeamRoleBillingAdmin
		view := openTestTeamBillingView(ownerCtx, source)
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || !snapshot.SeatsKnown || snapshot.SeatsPaid != 10 || snapshot.SeatsUsed != 7 || !snapshot.HasPortal ||
			snapshot.TeamReasonId != SidecarViewNotBuilt || snapshot.Bills.Len() != 3 {
			t.Fatalf("shows %+v, read %+v", snapshot, snapshot.Read)
		}
		stripe, apple, coin := snapshot.Bills.Get(0), snapshot.Bills.Get(1), snapshot.Bills.Get(2)
		if stripe.ManagedId != SidecarTeamBillPortal || stripe.ManageUrl != "" || !stripe.PastDue || stripe.EndsMillis != 1_803_859_200_000 {
			t.Errorf("Stripe's is %+v", stripe)
		}
		if apple.ManagedId != SidecarTeamBillStore || apple.ManageUrl != "https://store.example/subscriptions" || apple.EndsMillis != 0 || apple.RenewsId != SidecarTeamBillUnknown {
			t.Errorf("the store's is %+v", apple)
		}
		if coin.ManagedId != SidecarTeamBillOnce || coin.ManageUrl != "" {
			t.Errorf("the single payment is %+v", coin)
		}
		source.move(nil, true)
		sidecarViewSettle()
		if source.readCount != 1 {
			t.Errorf("read %d times", source.readCount)
		}
		view.Refresh()
		sidecarViewSettle()
		if source.readCount != 2 || source.refreshCount != 1 {
			t.Errorf("a refresh read the bills %d times and the Team %d", source.readCount, source.refreshCount)
		}
	})
}

// An Admin has no billing: nothing is read, and what was shown goes with the role.
func TestSidecarTeamBillingFollowsTheRole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamBillingSource()
		source.now.standing.role = SidecarTeamRoleAdmin
		view := openTestTeamBillingView(ownerCtx, source)
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.SeatsKnown || source.readCount != 0 {
			t.Errorf("an Admin sees %+v, read %+v, after %d reads", snapshot, snapshot.Read, source.readCount)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleOwner }, false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadContent || snapshot.Bills.Len() != 3 {
			t.Errorf("an Owner sees %+v", snapshot)
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin }, false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Bills.Len() != 0 || snapshot.HasPortal || snapshot.SeatsKnown {
			t.Errorf("after the role went %+v", snapshot)
		}
	})
}
