//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"testing"
)

func testPerfGoApps(count int) *testGoAppsSource {
	apps := []*sidecarGoApp{}
	for i := range count {
		app := testGoApp(i+1, fmt.Sprintf("app-%06d", i+1))
		if i < count/10 {
			app.runs = []*sidecarGoAppRun{testGoAppRun("", SidecarGoAppStateRunning)}
		}
		apps = append(apps, app)
	}
	return newTestGoAppsSource(apps...)
}

// The first screen of 2,000 Go apps is one read and one page of rows.
func TestGoAppsFirstSnapshotIsOneReadAndOnePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testPerfGoApps(2000)
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		_, byteCount := app.lastSnapshot()
		if source.readCount != 1 || snapshot.List.Count != 50 || 64*1024 < byteCount {
			t.Fatalf("%d reads, %d rows, %d bytes", source.readCount, snapshot.List.Count, byteCount)
		}
	})
}

// A thousand changes in one moment are a few reads and calls, and one Go app that
// changed is one row that crosses.
func TestGoAppsABurstOfChangesIsAHandfulOfReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testPerfGoApps(2000)
		app := newTestGoAppsApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		calls, reads, rows := app.calls(), source.readCount, app.holder.addedRowCount
		for i := range 1000 {
			source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) { app.building = i%2 == 0 })
			source.tell(testGoAppKey(1), false)
		}
		app.settle()
		if calls, reads, rows := app.calls()-calls, source.readCount-reads, app.holder.addedRowCount-rows; 4 < calls || 4 < reads || 4 < rows {
			t.Fatalf("%d calls, %d reads, %d rows", calls, reads, rows)
		}
	})
}

// The first screen of a Go app with 5,000 faults is one read, one page of them
// and a list of its files.
func TestGoAppFirstSnapshotIsOneReadAndOnePageOfFaults(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) {
			page.build = &sidecarGoAppBuild{}
			for i := range 5000 {
				page.build.faults = append(page.build.faults, testGoAppFault(fmt.Sprintf("file%d.go", i%40), int64(i+1)))
			}
		})
		defer app.vc.Close()
		snapshot := app.settle()
		_, byteCount := app.lastSnapshot()
		if source.readCount != 1 || snapshot.Faults.List.Count != 50 || 64*1024 < byteCount {
			t.Fatalf("%d reads, %d faults, %d bytes", source.readCount, snapshot.Faults.List.Count, byteCount)
		}
	})
}

// A build that tells of a thousand steps in one moment is a few reads and calls,
// and the lines it prints are none.
func TestGoAppABurstOfStepsIsAHandfulOfReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoApp(t, ownerCtx, func(page *sidecarGoAppPage, app *sidecarGoApp) { app.building = true })
		defer app.vc.Close()
		calls, reads := app.calls(), source.readCount
		for i := range 1000 {
			source.turn(func(page *sidecarGoAppPage, app *sidecarGoApp) {
				page.build = &sidecarGoAppBuild{phaseId: SidecarGoAppPhaseModules, doneCount: int64(i + 1), totalCount: 1000}
			})
			source.tell(testGoAppKey(1), false)
			source.tell(testGoAppKey(1), true)
			source.tell(testGoAppKey(2), false)
		}
		snapshot := app.settle()
		if calls, reads := app.calls()-calls, source.readCount-reads; 4 < calls || 4 < reads || snapshot.Build.DoneCount != 1000 {
			t.Fatalf("%d calls, %d reads, %d done", calls, reads, snapshot.Build.DoneCount)
		}
	})
}

// A log that prints a thousand lines in one moment is a few reads and calls, the
// last line is there, and the app never holds more than its window of them.
func TestGoAppLogABurstOfLinesIsAHandfulOfReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		app, source := openTestGoAppLog(t, ownerCtx, 100000)
		defer app.vc.Close()
		calls, reads, given := app.calls(), source.logReadCount, source.logGivenCount
		for range 1000 {
			source.change(func(source *testGoAppsSource) { source.logCounts[""] += 1 })
			source.tell(testGoAppKey(1), true)
		}
		app.settle()
		_, last, count := app.held()
		if last != 100999 || 300 < count {
			t.Fatalf("%d lines to %d", count, last)
		}
		// the thousand lines and a page or two around them, never the whole log
		if calls, reads, given := app.calls()-calls, source.logReadCount-reads, source.logGivenCount-given; 25 < calls || 25 < reads || 1500 < given {
			t.Fatalf("%d calls, %d reads, %d lines", calls, reads, given)
		}
	})
}

// A new line costs the same after 1,000 lines and after a million.
func TestGoAppLogALineCostsTheSameAtAnySize(t *testing.T) {
	measure := func(count int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			app, source := openTestGoAppLog(t, ownerCtx, count)
			defer app.vc.Close()
			// a full window
			for range 5 {
				app.vc.LoadOlder()
				app.settle()
			}
			app.vc.OpenNewest()
			app.settle()
			app.keepNone = true
			cost = measureSidecarUpdate(t, func(i int) {
				source.change(func(source *testGoAppsSource) { source.logCounts[""] += 1 })
				source.tell(testGoAppKey(1), true)
				sidecarViewSettle()
			})
		})
		return
	}
	checkSidecarUpdateCost(t, "a line of the log", measure(1000), measure(1000000))
}

// Nothing is told after Close, and no goroutine or feed stays: the bubble fails
// on one that does.
func TestGoAppsTellNothingAfterClose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testPerfGoApps(200)
		source.logCounts[""] = 500
		list, page, log := newTestGoAppsApp(t, ownerCtx, source), newTestGoAppApp(t, ownerCtx, source), newTestGoAppLogApp(t, ownerCtx, source)
		list.vc.Start()
		page.vc.Start()
		log.vc.Start()
		sidecarViewSettle()
		list.vc.Close()
		page.vc.Close()
		log.vc.Close()
		before := list.calls() + page.calls() + log.calls()
		source.tell("", false)
		source.tell(testGoAppKey(1), true)
		sidecarViewSettle()
		if after := list.calls() + page.calls() + log.calls(); after != before || source.openCount != 0 {
			t.Fatalf("%d calls after Close, %d feeds open", after-before, source.openCount)
		}
	})
}
