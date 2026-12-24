//go:build !ios_extension

package sdk

// sidecar_team_audit_view_controller_perf_test.go -- what the audit log costs
// with years of events behind it: a few small reads to open, one read a page, one
// small read for what is new, and a window that does not grow.

import (
	"context"
	"testing"
	"testing/synctest"
)

// The newest page of a long log is found in a few looks at one event each.
func TestSidecarTeamAuditOpensInAFewReads(t *testing.T) {
	for _, test := range []struct {
		last   int64
		reads  int
		events int
	}{
		{100, 1, 100},
		// two pages of the log's beginning, the looks, and the newest page
		{1000, 9, 250},
		{100000, 20, 250},
		{1000000, 24, 250},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamAuditSource(1, test.last)
			view := openTestTeamAuditView(t, ownerCtx, source)
			view.mustShow(test.last-49, test.last)
			if test.reads < source.eventReads || test.events < source.eventCount {
				t.Fatalf("%d events: %d reads of %d events", test.last, source.eventReads, source.eventCount)
			}
			t.Logf("%d events: %d reads of %d events", test.last, source.eventReads, source.eventCount)
		})
	}
}

// Each page is one read of its own events, however often it is asked for while it
// is read, and the window stays as large.
func TestSidecarTeamAuditScrollingIsOneReadAPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAuditSource(1, 100000)
		view := openTestTeamAuditView(t, ownerCtx, source)
		reads, events := source.eventReads, source.eventCount
		for range 100 {
			// the first read is still out when the second is asked for
			hold := make(chan struct{})
			source.set(func(source *testTeamSource) { source.hold = hold })
			view.LoadOlder()
			view.LoadOlder()
			synctest.Wait()
			close(hold)
			sidecarViewSettle()
		}
		if source.eventReads-reads != 100 || source.eventCount-events != 100*50 {
			t.Fatalf("%d reads of %d events for 100 pages", source.eventReads-reads, source.eventCount-events)
		}
		if held := len(view.current().window.rows); held != 200 {
			t.Fatalf("%d events held", held)
		}
		view.mustShow(100000-50-5000+1, 100000-50-5000+200)
	})
}

// The Team is read each minute: with nothing new the log costs one read with no
// event, and what is new crosses alone.
func TestSidecarTeamAuditFollowsInSmallReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAuditSource(1, 100000)
		view := openTestTeamAuditView(t, ownerCtx, source)
		reads, events, crossed := source.eventReads, source.eventCount, view.holder.addedRowCount
		for range 60 {
			source.read(nil)
			sidecarViewSettle()
		}
		if source.eventReads-reads != 60 || source.eventCount != events || view.holder.addedRowCount != crossed {
			t.Fatalf("an hour with nothing new: %d reads of %d events, %d rows crossed", source.eventReads-reads, source.eventCount-events, view.holder.addedRowCount-crossed)
		}
		source.set(func(*testTeamSource) { source.last += 1 })
		source.read(nil)
		sidecarViewSettle()
		if source.eventCount-events != 1 || view.holder.addedRowCount-crossed != 1 {
			t.Fatalf("one new event: %d read, %d crossed", source.eventCount-events, view.holder.addedRowCount-crossed)
		}
	})
}

// A thousand reads of the Team at once are a few calls and lose nothing.
func TestSidecarTeamAuditBurst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAuditSource(1, 1000)
		view := openTestTeamAuditView(t, ownerCtx, source)
		calls := view.app.calls()
		for range 1000 {
			source.set(func(*testTeamSource) { source.last += 1 })
			source.read(nil)
		}
		if _, last := view.shows(); last != 2000 {
			t.Fatalf("shows to %d", last)
		}
		if burst := view.app.calls() - calls; 8 < burst {
			t.Fatalf("%d calls for a burst", burst)
		}
	})
}
