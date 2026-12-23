//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"testing"
)

func testPerfPrograms(count int) *testProgramsSource {
	source := newTestProgramsSource()
	for i := range count {
		section := "all"
		if i < count/10 {
			section = "running"
		}
		source.add(section, i+1, fmt.Sprintf("p%06d", i+1))
	}
	return source
}

// The first screen of 2,000 programs is one read and one page of rows.
func TestProgramsFirstSnapshotIsOneReadAndOnePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testPerfPrograms(2000)
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		_, byteCount := app.lastSnapshot()
		if source.readCount != 1 || snapshot.List.Count != 50 || 64*1024 < byteCount {
			t.Fatalf("%d reads, %d rows, %d bytes", source.readCount, snapshot.List.Count, byteCount)
		}
	})
}

// A thousand statuses in one moment are a handful of calls, with none lost, and
// the app never holds more than the window.
func TestProgramsABurstOfStatusesIsAHandfulOfCalls(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testPerfPrograms(2000)
		app := newTestProgramsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		for range 10 {
			app.vc.LoadOlder()
			app.settle()
		}
		before := app.calls()
		for i := range 1000 {
			busy := "idle"
			if i%2 == 0 {
				busy = "working"
			}
			source.tellStatus(testStatusOf(i%200+1, busy))
		}
		snapshot := app.settle()
		if calls := app.calls() - before; 10 < calls {
			t.Fatalf("%d calls", calls)
		}
		counts := map[string]int{}
		for _, group := range snapshot.Groups.getAll() {
			counts[group.Id] = group.Count
		}
		if counts[SidecarProgramActive] != 100 || counts[SidecarProgramIdle] != 100 || counts[SidecarProgramNotRunning] != 1800 {
			t.Fatalf("groups: %v", counts)
		}
		if 200 < snapshot.List.Count || 1 != source.readCount {
			t.Fatalf("%d rows held, %d reads", snapshot.List.Count, source.readCount)
		}
	})
}

// One status costs the same among 200 programs and among 20,000.
func TestProgramsAStatusCostsTheSameAtAnySize(t *testing.T) {
	measure := func(count int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := testPerfPrograms(count)
			app := newTestProgramsApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			// a full window, with the first row in it
			for range 3 {
				app.vc.LoadOlder()
				app.settle()
			}
			app.keepNone = true
			cost = measureSidecarUpdate(t, func(i int) {
				status := testStatusOf(1, "working")
				status["needs_you"] = i % 2
				source.tellStatus(status)
				sidecarViewSettle()
			})
		})
		return
	}
	checkSidecarUpdateCost(t, "a program's status", measure(200), measure(20000))
}

// Nothing is told after Close, and no goroutine or feed stays: the bubble fails
// on one that does.
func TestProgramsTellNothingAfterClose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testPerfPrograms(200)
		app := newTestProgramsApp(t, ownerCtx, source)
		app.vc.Start()
		app.settle()
		app.vc.Close()
		before := app.calls()
		source.tellStatus(testStatusOf(1, "idle"))
		source.tellList()
		app.settle()
		if app.calls() != before || source.openCount != 0 {
			t.Fatalf("%d calls after Close, %d feeds open", app.calls()-before, source.openCount)
		}
	})
}
