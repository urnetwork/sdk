//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_standing_approvals_view_controller_perf_test.go -- what the list of lasting approvals costs with 2,000 of them:
// one read and one page to open, a few reads for a burst of changes, and nothing for a read that says the same.

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

// The approvals of a person with count of them, of every kind, and half as many taken back.
func openTestManyStanding(t *testing.T, ownerCtx context.Context, count int) *testStandingScreen {
	kindIds := []string{
		SidecarStandingKindProgramShare, SidecarStandingKindRepository, SidecarStandingKindTemplate, SidecarStandingKindForward, SidecarStandingKindNetwork,
	}
	source := &testStandingSource{outcomeId: SidecarStandingOutcomeDone}
	for i := range count {
		approval := testStandingApproval(kindIds[i%len(kindIds)], fmt.Sprintf("name-%06d", i))
		source.reading.approvals = append(source.reading.approvals, approval)
		if i%2 == 0 {
			source.reading.ended = append(source.reading.ended, &SidecarStandingApprovalEnded{Key: approval.Key + "@1", Approval: approval, EndedAtMillis: 1})
		}
	}
	return openTestStandingOver(t, ownerCtx, source)
}

// The first screen is one read, one page of those that stand and one of those taken back.
func TestSidecarStandingApprovalsFirstSnapshotIsOneReadAndOnePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestManyStanding(t, ownerCtx, 2000)
		sidecarViewSettle()
		snapshot := screen.app.read()
		bytes, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if asked := screen.source.take(); asked != "read" || snapshot.ApprovalCount != 2000 || snapshot.Approvals.Len() != 100 || snapshot.Ended.Len() != 20 || 128*1024 < len(bytes) {
			t.Fatalf("asked %q, %d of %d rows, %d taken back, %d bytes", asked, snapshot.Approvals.Len(), snapshot.ApprovalCount, snapshot.Ended.Len(), len(bytes))
		}
	})
}

// A thousand changes in one moment are a few reads and calls, and what they come to is shown.
func TestSidecarStandingApprovalsABurstOfChangesIsAHandfulOfReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestManyStanding(t, ownerCtx, 2000)
		sidecarViewSettle()
		screen.source.take()
		calls := screen.app.calls()
		for i := range 1000 {
			screen.source.set(func(source *testStandingSource) {
				changed := source.reading.approvals[0].copied()
				changed.UseLeftCount = int64(i + 1)
				source.reading.approvals[0] = changed
			})
			screen.source.tell()
		}
		sidecarViewSettle()
		screen.source.stateLock.Lock()
		reads := len(screen.source.calls)
		screen.source.stateLock.Unlock()
		left := screen.app.read().Approvals.Get(0).UseLeftCount
		if calls := screen.app.calls() - calls; 4 < calls || 4 < reads || left != 1000 {
			t.Fatalf("%d calls, %d reads, %d left", calls, reads, left)
		}
	})
}

// A read that says the same tells the app nothing, an hour of them neither.
func TestSidecarStandingApprovalsTheSameAnswerTellsNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestManyStanding(t, ownerCtx, 2000)
		sidecarViewSettle()
		calls, version := screen.app.calls(), screen.app.read().Version
		for range 60 {
			screen.source.tell()
			sidecarViewSettle()
		}
		if told := screen.app.calls() - calls; told != 0 || screen.app.read().Version != version {
			t.Fatalf("%d calls, version %d after %d", told, screen.app.read().Version, version)
		}
	})
}
