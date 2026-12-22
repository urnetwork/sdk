//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_memory_view_controller_perf_test.go -- what the memory page costs with
// 10,000 things remembered, as DESIGN-UI.md allows.

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"weak"
)

const sidecarTestMemoryRowCount = 10000

// The first rows need one read of the memory and cross as one page.
func TestSidecarMemoryFirstPageCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(sidecarTestMemoryRowCount)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		synctest.Wait()
		if len(page.holder.rows) != 50 || page.holder.addedRowCount != 50 || memory.readCount != 1 {
			t.Fatalf("%d rows, %d crossed, %d reads", len(page.holder.rows), page.holder.addedRowCount, memory.readCount)
		}
		first, byteCount := page.app.lastSnapshot()
		t.Logf("the first page: %s", sidecarBindingCostOf(t, first))
		if 25*1024 < byteCount {
			t.Errorf("%d B for 50 rows", byteCount)
		}
		page.Close()
	})
}

// One thing that changed costs the same with 100 remembered and with 10,000, and
// crosses as one row.
func TestSidecarMemoryChangeCost(t *testing.T) {
	cost := func(rowCount int) (cost sidecarUpdateCost, change sidecarBindingCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			memory := newSidecarTestMemory(rowCount)
			page := newSidecarTestMemoryPage(t, ownerCtx, memory)
			page.Start()
			for range 10 {
				sidecarViewSettle()
				page.LoadOlder()
			}
			page.settle()
			// the source's answers are made before the measure: they are its cost
			answers := [2][]*SidecarMemoryRow{}
			at := sidecarRowIndex(memory.rows, page.holder.rows[20].Key)
			for i := range answers {
				answers[i] = slices.Clone(memory.rows)
				row := *memory.rows[at]
				row.Text = []string{"one text", "another text"}[i]
				answers[i][at] = &row
			}
			page.app.keepNone = true
			crossed := page.holder.addedRowCount
			updateCount := 0
			cost = measureSidecarUpdate(t, func(i int) {
				memory.rows = answers[i%2]
				page.Refresh()
				sidecarViewSettle()
				updateCount += 1
			})
			if now := page.holder.addedRowCount - crossed; now != updateCount {
				t.Errorf("%d rows crossed for %d changes", now, updateCount)
			}
			page.app.keepNone = false
			memory.rows = answers[updateCount%2]
			page.Refresh()
			page.settle()
			last, _ := page.app.lastSnapshot()
			change = sidecarBindingCostOf(t, last)
			t.Logf("the window whole, with %d remembered: %s", rowCount, sidecarBindingCostOf(t, page.GetSnapshot()))
			page.Close()
		})
		return
	}
	small, smallChange := cost(200)
	large, largeChange := cost(sidecarTestMemoryRowCount)
	checkSidecarUpdateCost(t, "one change", small, large)
	t.Logf("one change with 200 remembered: %s", smallChange)
	t.Logf("one change with %d remembered: %s", sidecarTestMemoryRowCount, largeChange)
	if smallChange.jsonByteCount+16 < largeChange.jsonByteCount || 2048 < largeChange.jsonByteCount || smallChange.callCount < largeChange.callCount {
		t.Error("one change crosses as more than one row")
	}
}

// A thousand keys typed reach the app as a few calls, with the last one's rows.
func TestSidecarMemorySearchBurst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(sidecarTestMemoryRowCount)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		page.settle()
		calls := page.app.calls()
		for i := range 1000 {
			page.Search("", []string{"remembered 7", "remembered 77", "remembered 777"}[i%3])
		}
		page.Search("", "remembered 7777")
		page.settle()
		if now := page.app.calls() - calls; 4 < now {
			t.Errorf("%d calls for 1000 keys", now)
		}
		if !slices.Equal(page.keys(), []string{"entry-007777"}) || memory.readCount != 1 {
			t.Errorf("%v after %d reads", page.keys(), memory.readCount)
		}
		page.Close()
	})
}

// After paging through everything the page holds one window, and once it is
// hidden the controller has let the memory go.
func TestSidecarMemoryHoldsOneWindow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(sidecarTestMemoryRowCount)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.app.keepNone = true
		page.Start()
		seen := map[string]bool{}
		for {
			synctest.Wait()
			sidecarViewSettle()
			for _, row := range page.holder.rows {
				seen[row.Key] = true
			}
			if 200 < len(page.holder.rows) || 200 < len(page.current().window.rows) {
				t.Fatalf("%d rows are held", len(page.holder.rows))
			}
			if !page.GetSnapshot().List.HasOlder {
				break
			}
			page.LoadOlder()
		}
		if len(seen) != sidecarTestMemoryRowCount || page.holder.resetCount != 1 {
			t.Fatalf("%d rows were shown, the window came whole %d times", len(seen), page.holder.resetCount)
		}
		rows := []weak.Pointer[SidecarMemoryRow]{}
		for _, row := range memory.rows {
			rows = append(rows, weak.Make(row))
		}
		page.Stop()
		sidecarViewSettle()
		memory.set(func(memory *sidecarTestMemory) { memory.rows = nil })
		if held := sidecarHeldCount(rows); held != 0 {
			t.Errorf("%d rows of the memory are held by a hidden page", held)
		}
		page.Close()
	})
}

func BenchmarkSidecarMemorySnapshotOfOneChange(b *testing.B) {
	now := newSidecarTestMemory(200).rows
	held := slices.Clone(now)
	row := *held[100]
	row.Version = 1
	held[100] = &row
	b.ReportAllocs()
	for b.Loop() {
		rows := NewSidecarMemoryRowList()
		sidecarListWindowOf(&sidecarWindow[SidecarMemoryRow]{rows: now}, &sidecarWindow[SidecarMemoryRow]{rows: held}, rows.Add)
	}
}
