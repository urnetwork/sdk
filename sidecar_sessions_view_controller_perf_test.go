//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"testing"
)

func newTestSessionRuns(count int) []sidecarSessionRun {
	runs := make([]sidecarSessionRun, 0, count)
	for i := range count {
		runs = append(runs, testSessionRun(fmt.Sprintf("r%06d", i), int64(1+i), func(run *sidecarSessionRun) {
			run.label = "limiter-fix"
		}))
	}
	return runs
}

// The screen opens with one read and one page, however long the history is, and an agent that comes or goes costs the
// same behind a thousand runs and behind a hundred thousand.
func TestSidecarSessionsCostIsTheSameAtEverySize(t *testing.T) {
	costs := map[int]sidecarUpdateCost{}
	byteCounts := map[int]int{}
	for _, count := range []int{1000, 100_000} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSessionsSource(newTestSessionRuns(count)...)
			source.answer.agents = []sidecarSessionAgent{
				{agentId: "a1", runId: fmt.Sprintf("r%06d", count-1)}, {agentId: "a2", runId: fmt.Sprintf("r%06d", count-2)},
			}
			screen := openTestSessions(t, ownerCtx, source)
			defer screen.Close()
			screen.SetDays(3, 2, 1)
			screen.Start()
			if screen.settled(); len(screen.rows.rows) != 50 {
				t.Fatalf("it opens with %d rows", len(screen.rows.rows))
			}
			// all of it, as an app that opens now reads it: the last snapshot may be only what the agents' answer changed
			if byteCounts[count] = len(sidecarTestJson(t, screen.GetSnapshotSince(0))); 64*1024 < byteCounts[count] {
				t.Errorf("the first page is %d bytes", byteCounts[count])
			}
			screen.calls("read")
			screen.app.keepNone = true
			costs[count] = measureSidecarUpdate(t, func(i int) {
				agentId := fmt.Sprintf("a%d", 1+i%2)
				screen.SetCurrentAgent(agentId)
				sidecarViewSettle()
				if screen.rows.rows[i%2].Action != SidecarSessionActionCompact {
					t.Fatalf("after change %d the row offers %s", i, screen.rows.rows[i%2].Action)
				}
			})
			// what one change sends the app is the rows that changed
			screen.app.keepNone = false
			added := screen.rows.addedRowCount
			screen.SetCurrentAgent("")
			if screen.settled(); 2 < screen.rows.addedRowCount-added {
				t.Errorf("one change sent %d rows", screen.rows.addedRowCount-added)
			}
			if _, byteCount := screen.app.lastSnapshot(); 4*1024 < byteCount {
				t.Errorf("one change sent %d bytes", byteCount)
			}
		})
	}
	checkSidecarUpdateCost(t, "another session shown", costs[1000], costs[100_000])
	if byteCounts[1000]+256 < byteCounts[100_000] {
		t.Errorf("the first page grew from %d bytes to %d", byteCounts[1000], byteCounts[100_000])
	}
}

// A thousand messages at once are a few calls to the app, and it ends with the newest of them.
func TestSidecarSessionsAFloodIsAFewCalls(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, testSessionHeldBy(testSessionsElsewhere)))
		screen := openTestSessions(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		screen.choose("a")
		screen.settled()
		calls := screen.app.calls()
		for i := range 1000 {
			source.receives[0](&sidecarSessionMessage{sequence: int64(1 + i), text: "a line of text"})
		}
		snapshot := screen.settled()
		if n := len(screen.joined.rows); n != 200 || screen.joined.rows[n-1].Key != "1000" || !snapshot.JoinList.HasOlder {
			t.Fatalf("after a flood it holds %d messages", n)
		}
		if n := screen.app.calls() - calls; n < 1 || 8 < n {
			t.Errorf("a flood told the app %d times", n)
		}
		// typing is one search
		source.take()
		calls = screen.app.calls()
		for i := range 1000 {
			screen.SetQuery(fmt.Sprintf("word%d", i))
		}
		screen.calls("search word999")
		if n := screen.app.calls() - calls; 8 < n {
			t.Errorf("typing told the app %d times", n)
		}

		// after a Close nothing is told
		screen.Close()
		calls = screen.app.calls()
		source.receives[0](&sidecarSessionMessage{sequence: 5000, text: "late"})
		screen.Retry()
		sidecarViewSettle()
		if n := screen.app.calls() - calls; n != 0 {
			t.Errorf("a closed screen was told %d times", n)
		}
	})
}

// The app may do anything from the listener: nothing of the controller is held while it is called.
func TestSidecarSessionsTheListenerMayCallBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(newTestSessionRuns(3)...)
		controller := newSidecarSessionsViewController(ownerCtx, source, &testSessionsMember{}, defaultSidecarSessionsSettings())
		calls := 0
		var sub Sub
		sub = controller.AddListener(&testSessionsListener{changed: func() {
			calls += 1
			controller.GetSnapshot()
			controller.SetQuery(fmt.Sprintf("word%d", calls))
			if calls == 3 {
				sub.Close()
				controller.Stop()
				controller.Close()
			}
		}})
		controller.Start()
		sidecarViewSettle()
		if calls != 3 {
			t.Errorf("the listener was called %d times", calls)
		}
	})
}
