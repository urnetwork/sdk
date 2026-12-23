//go:build !ios_extension

package sdk

// sidecar_view_perf_test.go -- what the windowed list and streamed text cost,
// whatever controller they are in.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	sidecarTestFewRows  = 300
	sidecarTestManyRows = 100000
)

// One row the source says changed costs the same in a list of 300 as in one of
// 100,000, and no read.
func TestSidecarListChangeCost(t *testing.T) {
	cost := func(rowCount int) (cost sidecarUpdateCost, change sidecarBindingCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newSidecarCountingTestSource(rowCount)
			view := newSidecarTestListView(t, ownerCtx, source, defaultSidecarListSettings(), false)
			view.Start()
			sidecarViewSettle()
			for range 3 {
				view.act(view.list.loadOlder)
			}
			if count := len(view.current().window.rows); count != 200 {
				t.Fatalf("the window has %d rows", count)
			}
			reads, _, _ := source.counts()
			view.app.keepNone = true
			change = sidecarBindingCost{}
			cost = measureSidecarUpdate(t, func(i int) {
				row := source.rowAt(rowCount - 50)
				row.Value = -1 - i
				view.act(func() { view.list.put(row) })
			})
			view.app.keepNone = false
			row := source.rowAt(rowCount - 50)
			view.act(func() { view.list.put(row) })
			last, _ := view.app.lastSnapshot()
			change = sidecarBindingCostOf(t, last)
			if now, _, _ := source.counts(); now != reads {
				t.Errorf("%d reads for changes that were told", now-reads)
			}
			if last.Rows.Len() != 1 || last.List.Edits.Len() != 1 {
				t.Errorf("one change crossed as %d rows in %d splices", last.Rows.Len(), last.List.Edits.Len())
			}
			view.Close()
		})
		return
	}
	small, _ := cost(sidecarTestFewRows)
	large, change := cost(sidecarTestManyRows)
	checkSidecarUpdateCost(t, "one row of a list", small, large)
	t.Logf("one row of a list: %s", change)
}

// What a change costs with 10 rows held and with 200. One beside the list costs
// the same. One of a row costs a few copies of the window's pointers more, and
// the rows that stay as they were are not remembered to be compared.
func TestSidecarWindowCost(t *testing.T) {
	cost := func(rowCount int, update func(view *sidecarTestListView, row *sidecarTestRow, i int)) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newSidecarCountingTestSource(rowCount)
			view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(200, 200), false)
			view.Start()
			sidecarViewSettle()
			if count := len(view.current().window.rows); count != rowCount {
				t.Fatalf("the window has %d rows", count)
			}
			view.app.keepNone = true
			cost = measureSidecarUpdate(t, func(i int) {
				view.act(func() { update(view, source.rowAt(rowCount/2), i) })
			})
			view.Close()
		})
		return
	}
	beside := func(view *sidecarTestListView, row *sidecarTestRow, i int) {
		view.change(func(state *sidecarTestListState) { state.name = strconv.Itoa(i) })
	}
	checkSidecarUpdateCost(t, "a change beside a list", cost(10, beside), cost(200, beside))

	oneRow := func(view *sidecarTestListView, row *sidecarTestRow, i int) {
		row.Value = -1 - i
		view.list.put(row)
	}
	few, many := cost(10, oneRow), cost(200, oneRow)
	perRow := (many.byteCount - few.byteCount) / 190
	t.Logf("one row changed: %.0f B with 10 rows held and %.0f B with 200, %.1f B for each more", few.byteCount, many.byteCount, perRow)
	if copyCount := perRow / (strconv.IntSize / 8); 4 < copyCount {
		t.Errorf("one row changed costs %.1f copies of the window", copyCount)
	}
}

// A piece of streamed text costs the same after 4 KiB of it as after 2 MiB, and
// crosses alone.
func TestSidecarTextAppendCost(t *testing.T) {
	const piece = "sixteen letters."
	cost := func(byteCount int) (cost sidecarUpdateCost, change sidecarBindingCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newSidecarCountingTestSource(200)
			view := newSidecarTestListView(t, ownerCtx, source, defaultSidecarListSettings(), false)
			view.Start()
			sidecarViewSettle()
			key := source.rowAt(199).Key
			for range byteCount / 4096 {
				view.act(func() { view.list.appendText(key, -1, strings.Repeat("x", 4096)) })
			}
			view.app.keepNone = true
			// the texts the app holds are the app's cost
			view.app.apply = nil
			cost = measureSidecarUpdate(t, func(i int) {
				view.act(func() { view.list.appendText(key, -1, piece) })
			})
			view.app.keepNone = false
			view.act(func() { view.list.appendText(key, -1, piece) })
			last, _ := view.app.lastSnapshot()
			change = sidecarBindingCostOf(t, last)
			if last.Rows.Len() != 0 || last.Texts.Len() != 1 || last.Texts.Get(0).Text != piece || !last.Texts.Get(0).Append {
				t.Errorf("a piece crossed as %d rows and %d texts", last.Rows.Len(), last.Texts.Len())
			}
			view.Close()
		})
		return
	}
	small, _ := cost(4096)
	large, change := cost(2 * 1024 * 1024)
	checkSidecarUpdateCost(t, "16 B of streamed text", small, large)
	t.Logf("16 B of streamed text: %s", change)
}

// Ten thousand pieces of text that come as fast as a source can say them reach
// the app once a frame, and all of them.
func TestSidecarTextBurst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(200)
		view := newSidecarTestListView(t, ownerCtx, source, defaultSidecarListSettings(), false)
		view.Start()
		sidecarViewSettle()
		key := source.rowAt(199).Key
		calls := view.app.calls()
		want := strings.Builder{}
		want.WriteString("text")
		start := time.Now()
		const pieceCount = 10000
		for i := range pieceCount {
			piece := fmt.Sprintf(" %d", i)
			want.WriteString(piece)
			view.do(func() { view.list.appendText(key, -1, piece) })
			if i%10 == 9 {
				time.Sleep(time.Millisecond)
			}
		}
		took := time.Since(start)
		sidecarViewSettle()
		if most := int(took/view.settings.PublishInterval) + 2; most < view.app.calls()-calls {
			t.Errorf("%d calls in %s, more than one a frame", view.app.calls()-calls, took)
		}
		if view.holder.texts[key] != want.String() {
			t.Errorf("the app has %d bytes of %d", len(view.holder.texts[key]), want.Len())
		}
		view.app.checkGiven()
		view.Close()
	})
}

// After paging through 100,000 rows to the oldest and back, one window of them
// is held, and the app was never sent more than was read.
func TestSidecarListHoldsOneWindow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(sidecarTestManyRows)
		view := newSidecarTestListView(t, ownerCtx, source, defaultSidecarListSettings(), false)
		view.app.keepNone = true
		view.Start()
		synctest.Wait()
		if reads, rows, _ := source.counts(); reads != 1 || rows != 50 || len(view.holder.rows) != 50 {
			t.Fatalf("%d rows are shown after %d reads of %d rows", len(view.holder.rows), reads, rows)
		}
		page := func(load func(), more func(list *SidecarListWindow) bool) {
			for more(view.snapshotSince(0).List) {
				view.act(load)
				if view.settings.HeldVersionCount < len(view.held) || 200 < len(view.holder.rows) || 200 < len(view.holder.texts) {
					t.Fatalf("%d versions, %d rows and %d texts are held", len(view.held), len(view.holder.rows), len(view.holder.texts))
				}
			}
		}
		page(view.list.loadOlder, func(list *SidecarListWindow) bool { return list.HasOlder })
		if first, _, _ := view.places(); first != 0 {
			t.Fatalf("the oldest row shown is %d", first)
		}
		page(view.list.loadNewer, func(list *SidecarListWindow) bool { return list.HasNewer })
		_, rows, _ := source.counts()
		if view.holder.resetCount != 1 || rows != view.holder.addedRowCount {
			t.Errorf("%d rows crossed for %d read, the window came whole %d times", view.holder.addedRowCount, rows, view.holder.resetCount)
		}
		// the window, and what a few versions an app may ask from still name
		if held := source.heldRowCount(); 200+50*view.settings.HeldVersionCount < held {
			t.Errorf("%d rows are held of %d read", held, rows)
		} else {
			t.Logf("%d rows are held of %d read", held, rows)
		}
		view.Close()
	})
}

func BenchmarkSidecarTextAppend(b *testing.B) {
	text := sidecarTextOf(strings.Repeat("x", 1024*1024))
	b.ReportAllocs()
	for b.Loop() {
		text = text.appended("sixteen letters.")
	}
}

// The splices of the window that a new row at the end makes, which is the
// commonest change.
func BenchmarkSidecarListEditsOfANewRow(b *testing.B) {
	source := newSidecarCountingTestSource(201)
	rows := []*sidecarTestRow{}
	for i := range 201 {
		rows = append(rows, source.rowAt(i))
	}
	b.ReportAllocs()
	for b.Loop() {
		sidecarListEdits(rows[:200], rows[1:], func(edit *SidecarListEdit, rows []*sidecarTestRow) {})
	}
}
