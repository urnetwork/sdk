//go:build !ios_extension

package sdk

// sidecar_team_waiting_view_controller_perf_test.go -- what the waiting list
// costs: one read before its first rows, one comparison the same with a hundred
// waiting and with ten thousand, and a burst as a few calls.

import (
	"context"
	"testing"
	"testing/synctest"
)

func testTeamAdmissions(count int) []sidecarTeamAdmission {
	admissions := []sidecarTeamAdmission{}
	for i := range count {
		admissions = append(admissions, testTeamAdmission(i+1))
	}
	return admissions
}

// One read, one page of rows.
func TestSidecarTeamWaitingOpensInOneRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmissions(1000)...)
		view := openTestTeamWaitingView(t, ownerCtx, source)
		snapshot, byteCount := view.app.lastSnapshot()
		if source.waitsCount != 1 || snapshot.List.Count != 50 || snapshot.List.TotalCount != 1000 {
			t.Fatalf("%d reads for %+v", source.waitsCount, snapshot.List)
		}
		t.Logf("a page of %d crosses as %d B", snapshot.List.Count, byteCount)
		for snapshot := view.GetSnapshot(); snapshot.List.HasOlder; snapshot = view.GetSnapshot() {
			view.LoadOlder()
			sidecarViewSettle()
		}
		if source.waitsCount != 1 || len(view.holder.rows) != 200 {
			t.Fatalf("%d reads to the end, %d rows", source.waitsCount, len(view.holder.rows))
		}
	})
}

// A comparison costs what its request costs, whatever waits beside it.
func TestSidecarTeamWaitingComparisonCost(t *testing.T) {
	costs := []sidecarUpdateCost{}
	for _, count := range []int{100, 10000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamWaitingSource(testTeamAdmissions(count)...)
			view := openTestTeamWaitingView(t, ownerCtx, source)
			view.app.keepNone = true
			id := view.compare(1).Id
			costs = append(costs, measureSidecarUpdate(t, func(i int) {
				view.SetCompared(id, i%2 == 0)
				sidecarViewSettle()
			}))
		})
	}
	checkSidecarUpdateCost(t, "a comparison", costs[0], costs[1])
}

// Many changes at once reach the app as a few, the last among them.
func TestSidecarTeamWaitingHearsABurstAsAFew(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamWaitingSource(testTeamAdmissions(3)...)
		view := openTestTeamWaitingView(t, ownerCtx, source)
		calls := view.app.calls()
		for i := range 1000 {
			source.say(testTeamAdmissions(3 + i%8)...)
		}
		synctest.Wait()
		sidecarViewSettle()
		if view.GetSnapshot().List.Count != 3+999%8 {
			t.Fatalf("the last of the burst was lost: %s", view.shown())
		}
		if burst := view.app.calls() - calls; 8 < burst || source.waitsCount != 1 {
			t.Fatalf("%d calls and %d reads for a burst", burst, source.waitsCount)
		}
	})
}
