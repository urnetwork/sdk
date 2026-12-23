//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"testing"
)

// A plan of the most steps, with step 1 as the i-th report has it.
func testPlanLarge(revision int64, stepCount int) string {
	steps := []string{}
	for i := range stepCount {
		state := "todo"
		if i == 0 && revision%2 == 0 {
			state = "doing"
		}
		steps = append(steps, testPlanStep(fmt.Sprintf("s%03d", i), state))
	}
	return testPlanState(revision, 1, testPlanWork(revision, 1, steps...), "")
}

// The first screen of a plan of 100 steps is what the run told, with no read.
func TestPlanFirstSnapshotReadsNothingMore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource(testPlanLarge(1, 100))
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		snapshot := app.settle()
		_, byteCount := app.lastSnapshot()
		if snapshot.Steps.Len() != 100 || source.followCount != 1 || len(source.earlierReads)+len(source.queries()) != 0 || 96*1024 < byteCount {
			t.Fatalf("%d steps, %d bytes", snapshot.Steps.Len(), byteCount)
		}
	})
}

// A thousand reports in one moment are a handful of calls, and the last stands.
func TestPlanABurstOfReportsIsAHandfulOfCalls(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource(testPlanLarge(1, 100))
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		before := app.calls()
		for i := range 1000 {
			source.tell(testPlanLarge(int64(i+2), 100))
		}
		snapshot := app.settle()
		if calls := app.calls() - before; 10 < calls {
			t.Fatalf("%d calls", calls)
		}
		if snapshot.Steps.Get(0).State != SidecarWorkStepTodo || 50 < snapshot.Changes.Len() {
			t.Fatalf("%s, %d cards", snapshot.Steps.Get(0).State, snapshot.Changes.Len())
		}
	})
}

// Going through 10,000 items reads each page once and holds a bounded number.
func TestPlanScrollingTenThousandItemsReadsEachPageOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(10000)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.keepNone = true
		app.vc.Start()
		sidecarViewSettle()
		app.vc.OpenStep("batch")
		sidecarViewSettle()
		for app.read().Items.List.HasOlder {
			app.vc.LoadNextItems()
			sidecarViewSettle()
			if 400 < len(app.holder.rows) {
				t.Fatalf("%d items held", len(app.holder.rows))
			}
		}
		if reads := len(source.queries()); reads != 100 || app.held() != "i009600 to i009999, 400" {
			t.Fatalf("%d reads, %s", reads, app.held())
		}
		// each item crossed once
		if app.holder.addedRowCount != 10000 {
			t.Fatalf("%d items crossed", app.holder.addedRowCount)
		}
	})
}

// The strip of 10,000 items comes with their first page, and scrolling them reads
// it no more.
func TestPlanAStripOfTenThousandItemsIsOneRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanBatchSource(10000)
		app := newTestPlanApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.keepNone = true
		app.vc.Start()
		app.vc.SetItemsCellCount(48)
		sidecarViewSettle()
		app.vc.OpenStep("batch")
		sidecarViewSettle()
		if reads, cells := len(source.queries()), app.read().Items.Cells.Len(); reads != 1 || cells != 48 {
			t.Fatalf("%d reads for %d cells", reads, cells)
		}
		for range 5 {
			app.vc.LoadNextItems()
			sidecarViewSettle()
		}
		if reads := len(source.queries()); reads != 6 {
			t.Fatalf("%d reads", reads)
		}
	})
}

// A report costs the same with 200 items to a step and with 10,000.
func TestPlanAReportCostsTheSameWithAnyItems(t *testing.T) {
	measure := func(itemCount int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestPlanBatchSource(itemCount)
			app := newTestPlanApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			app.keepNone = true
			cost = measureSidecarUpdate(t, func(i int) {
				source.tell(testPlanBatch(int64(i+2), itemCount))
				sidecarViewSettle()
			})
		})
		return
	}
	checkSidecarUpdateCost(t, "a report", measure(200), measure(10000))
}

func TestPlanTellsNothingAfterClose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPlanSource(testPlanTwoSteps(1))
		app := newTestPlanApp(t, ownerCtx, source)
		app.vc.Start()
		app.settle()
		app.vc.Close()
		before := app.calls()
		source.tell(testPlanTwoSteps(2))
		app.settle()
		if app.calls() != before || source.openCount != 0 {
			t.Fatalf("%d calls after Close, %d open", app.calls()-before, source.openCount)
		}
	})
}
