//go:build !ios_extension

package sdk

// sidecar_team_people_view_controller_perf_test.go -- what the People page
// costs: one read before its first rows, the same at a hundred people and at a
// hundred thousand, and no more than two of the server's pages held.

import (
	"context"
	"testing"
)

// The page opens with one read, and scrolling within what is held makes none.
func TestSidecarTeamPeopleOpensInOneRead(t *testing.T) {
	for _, personCount := range []int{100, 100000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamPeopleSource(personCount)
			view := openTestTeamPeopleView(t, ownerCtx, source)
			if source.readCount != 1 || view.shown() != "1-50" {
				t.Fatalf("%d people: %d reads for %s", personCount, source.readCount, view.shown())
			}
			view.LoadOlder()
			sidecarViewSettle()
			if source.readCount != 1 || view.shown() != "1-100" {
				t.Fatalf("%d people: %d reads for %s", personCount, source.readCount, view.shown())
			}
			_, byteCount := view.app.lastSnapshot()
			t.Logf("%d people: a page of 50 crosses as %d B", personCount, byteCount)
		})
	}
}

// A person who scrolls through ten thousand reads each of the server's pages
// once, and the page holds a window of rows and two of those pages.
func TestSidecarTeamPeopleHoldsAWindow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(10000)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		for view.GetSnapshot().List.HasOlder {
			view.LoadOlder()
			sidecarViewSettle()
		}
		if view.shown() != "9801-10000" || source.readCount != 10 {
			t.Fatalf("%d reads to %s", source.readCount, view.shown())
		}
		people := 0
		for _, held := range view.people.held {
			people += len(held.page.people)
		}
		if len(view.current().window.rows) != 200 || sidecarTeamHeldPageCount*source.pageCount < people {
			t.Fatalf("holds %d rows and %d people", len(view.current().window.rows), people)
		}
	})
}

// A thousand reads of the Team that moved its people are a few reads of the
// list, and the last is not lost.
func TestSidecarTeamPeopleHearsABurstAsAFew(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		source.now.peopleStamp = 1
		view := openTestTeamPeopleView(t, ownerCtx, source)
		reads, calls := source.readCount, view.app.calls()
		for i := range 1000 {
			source.setPeople(func(source *testTeamPeopleSource) { source.personCount = 5 + i%3 })
			source.read(func(facts *sidecarTeamFacts) { facts.peopleStamp = uint64(2 + i) })
		}
		sidecarViewSettle()
		if view.shown() != "1-5" {
			t.Fatalf("the last of the burst was lost: %s", view.shown())
		}
		if reads, calls := source.readCount-reads, view.app.calls()-calls; 3 < reads || 8 < calls {
			t.Fatalf("%d reads and %d calls for a burst", reads, calls)
		}
	})
}
