//go:build !ios_extension

package sdk

// sidecar_view_list_test.go -- the windowed list of the sidecar view
// controllers, with a small controller of its own.

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type sidecarTestRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Place   int    `json:"place"`
	Value   int    `json:"value"`

	text sidecarText
}

func (self *sidecarTestRow) rowKey() string {
	return self.Key
}

func (self *sidecarTestRow) rowVersion() *int64 {
	return &self.Version
}

func (self *sidecarTestRow) rowText() *sidecarText {
	return &self.text
}

type sidecarTestRowList struct {
	exportedList[*sidecarTestRow]
}

type sidecarTestListState struct {
	read   sidecarRead
	window sidecarWindow[sidecarTestRow]
	// what a screen shows beside its list
	name string
}

type sidecarTestListSnapshot struct {
	Version int64                `json:"version"`
	Read    *SidecarReadState    `json:"read"`
	List    *SidecarListWindow   `json:"list"`
	Rows    *sidecarTestRowList  `json:"rows"`
	Texts   *SidecarTextEditList `json:"texts"`
}

// A controller of one list, and an app that follows it.
type sidecarTestListView struct {
	*sidecarView[sidecarTestListState]
	list   *sidecarList[sidecarTestListState, sidecarTestRow]
	app    *sidecarTestApp[sidecarTestListSnapshot]
	holder sidecarTestHolder[sidecarTestRow]
}

func newSidecarTestListView(
	t *testing.T,
	ownerCtx context.Context,
	source sidecarListSource[sidecarTestRow],
	settings *sidecarListSettings,
	newestFirst bool,
) *sidecarTestListView {
	self := &sidecarTestListView{}
	self.sidecarView = newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarTestListState{}, sidecarViewHooks[sidecarTestListState]{
		start: func() { self.list.open() },
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarTestListState, sidecarTestRow]{
		source:      source,
		settings:    settings,
		windowOf:    func(state *sidecarTestListState) *sidecarWindow[sidecarTestRow] { return &state.window },
		readOf:      func(state *sidecarTestListState) *sidecarRead { return &state.read },
		compare:     func(a *sidecarTestRow, b *sidecarTestRow) int { return a.Place - b.Place },
		newestFirst: newestFirst,
	})
	self.app = &sidecarTestApp[sidecarTestListSnapshot]{
		t:         t,
		since:     self.snapshotSince,
		versionOf: func(snapshot *sidecarTestListSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *sidecarTestListSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), snapshot.Texts)
		},
	}
	self.listen(self.app.changed)
	return self
}

func (self *sidecarTestListView) snapshotSince(version int64) *sidecarTestListSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[sidecarTestRow]
	if held != nil {
		heldWindow = &held.window
	}
	rows := &sidecarTestRowList{}
	return &sidecarTestListSnapshot{
		Version: nowVersion,
		Read:    state.read.snapshot(),
		List:    sidecarListWindowOf(&state.window, heldWindow, rows.Add),
		Rows:    rows,
		Texts:   sidecarTextEditsOf(&state.window, heldWindow),
	}
}

// Makes an action and waits until the app has all that came of it.
func (self *sidecarTestListView) act(action func()) {
	self.do(action)
	sidecarViewSettle()
}

func newSidecarCountingTestSource(rowCount int) *sidecarCountingSource[sidecarTestRow] {
	return &sidecarCountingSource[sidecarTestRow]{
		rowCount: rowCount,
		rowAt: func(i int) *sidecarTestRow {
			return &sidecarTestRow{Key: fmt.Sprintf("row-%08d", i), Place: i, Value: i, text: sidecarTextOf("text")}
		},
		placeOf: func(row *sidecarTestRow) int { return row.Place },
	}
}

func sidecarTestListSettings(rowLimit int, pageRowCount int) *sidecarListSettings {
	settings := defaultSidecarListSettings()
	settings.RowLimit = rowLimit
	settings.PageRowCount = pageRowCount
	return settings
}

// The places of the rows the app holds.
func (self *sidecarTestListView) places() (first int, last int, count int) {
	rows := self.holder.rows
	if len(rows) == 0 {
		return -1, -1, 0
	}
	return rows[0].Place, rows[len(rows)-1].Place, len(rows)
}

// The window opens at the newest page, grows to its limit, and then lets go of
// the rows at the other edge, and back.
func TestSidecarListPages(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newSidecarCountingTestSource(1000)
			view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(100, 40), newestFirst)
			check := func(what string, first int, last int, hasOlder bool, hasNewer bool) {
				t.Helper()
				gotFirst, gotLast, count := view.places()
				if newestFirst {
					gotFirst, gotLast = gotLast, gotFirst
				}
				list := view.app.read().List
				if gotFirst != first || gotLast != last || count != last-first+1 || list.HasOlder != hasOlder || list.HasNewer != hasNewer {
					t.Fatalf("%s: %d rows, %d to %d, %+v", what, count, gotFirst, gotLast, *list)
				}
				if list.TotalCount != 1000 {
					t.Fatalf("%s: %d in all", what, list.TotalCount)
				}
			}
			if state := view.app.read(); state.Read.State != SidecarReadLoading || state.List.TotalCount != 0 {
				t.Fatalf("before the first read: %+v %+v", *state.Read, *state.List)
			}
			view.Start()
			sidecarViewSettle()
			check("open", 960, 999, true, false)
			view.act(view.list.loadOlder)
			check("one page older", 920, 999, true, false)
			view.act(view.list.loadOlder)
			check("past the limit", 880, 979, true, true)
			for range 100 {
				view.act(view.list.loadOlder)
			}
			check("the oldest", 0, 99, false, true)
			reads, _, _ := source.counts()
			view.act(view.list.loadOlder)
			if now, _, _ := source.counts(); now != reads {
				t.Fatal("read beyond the oldest row")
			}
			view.act(view.list.loadNewer)
			check("back", 40, 139, true, true)
			view.act(view.list.openNewest)
			check("to the newest", 960, 999, true, false)
			if view.holder.resetCount != 1 {
				t.Fatalf("the app read the window whole %d times", view.holder.resetCount)
			}
			view.app.checkGiven()
			view.Close()
		})
	}
}

// Many calls at an edge while it is being read are one read, and turning around
// cancels it.
func TestSidecarListReadsOnePageAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(1000)
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(100, 40), false)
		view.Start()
		for range 4 {
			sidecarViewSettle()
			view.do(view.list.loadOlder)
		}
		sidecarViewSettle()
		before, _, _ := source.counts()
		source.set(func(source *sidecarCountingSource[sidecarTestRow]) { source.delay = time.Second })
		for range 10 {
			view.do(view.list.loadOlder)
		}
		synctest.Wait()
		if list := view.app.read().List; list.Older != SidecarListLoading || list.Newer != SidecarListIdle {
			t.Fatalf("while reading older: %+v", *list)
		}
		if reads, _, _ := source.counts(); reads != before+1 {
			t.Fatalf("%d reads for one edge", reads-before)
		}
		first, last, _ := view.places()
		for range 10 {
			view.do(view.list.loadNewer)
		}
		synctest.Wait()
		if list := view.app.read().List; list.Older != SidecarListIdle || list.Newer != SidecarListLoading {
			t.Fatalf("after turning around: %+v", *list)
		}
		sidecarViewSettle()
		if nowFirst, nowLast, _ := view.places(); nowFirst != first+40 || nowLast != last+40 {
			t.Fatalf("%d to %d became %d to %d", first, last, nowFirst, nowLast)
		}
		view.Close()
	})
}

// A page that failed says so at its edge and keeps the rows; the first read
// that failed is the screen's. One that hides the list clears what is beside it
// in the same change.
func TestSidecarListShowsWhatFailed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(1000)
		fail := func(err error) {
			source.set(func(source *sidecarCountingSource[sidecarTestRow]) { source.err = err })
		}
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(100, 40), false)
		view.hooks.forget = func(state *sidecarTestListState) {
			if state.read.hidden != "" {
				state.name = ""
			}
		}
		fail(errors.New("no"))
		view.Start()
		sidecarViewSettle()
		if state := view.app.read(); state.Read.State != SidecarReadFailed || !state.Read.CanRetry || state.List.Count != 0 {
			t.Fatalf("%+v", *state.Read)
		}
		fail(nil)
		view.act(func() { view.list.refresh(true) })
		if state := view.app.read(); state.Read.State != SidecarReadContent || state.List.Count != 40 {
			t.Fatalf("%+v %+v", *state.Read, *state.List)
		}
		fail(errors.New("no"))
		view.act(view.list.loadOlder)
		if state := view.app.read(); state.List.Older != SidecarListFailed || state.List.Count != 40 || state.Read.Stale != SidecarStaleNone {
			t.Fatalf("%+v %+v", *state.Read, *state.List)
		}
		view.act(func() { view.list.refresh(false) })
		if state := view.app.read(); state.Read.Stale != SidecarStaleRefreshFailed || state.List.Count != 40 {
			t.Fatalf("%+v %+v", *state.Read, *state.List)
		}
		fail(nil)
		view.act(view.list.loadOlder)
		if state := view.app.read(); state.List.Older != SidecarListIdle || state.List.Count != 80 {
			t.Fatalf("%+v", *state.List)
		}
		view.act(func() {
			view.change(func(state *sidecarTestListState) { state.name = "name" })
		})
		_, version, _ := view.since(0)
		fail(&sidecarReadError{state: SidecarReadNotAllowed})
		view.act(func() { view.list.refresh(false) })
		if state, nowVersion, _ := view.since(0); state.name != "" || nowVersion != version+1 {
			t.Fatalf("%q beside the hidden list, %d changes", state.name, nowVersion-version)
		}
		if state := view.app.read(); state.Read.State != SidecarReadNotAllowed || state.List.Count != 0 || len(view.holder.rows) != 0 {
			t.Fatalf("%+v %+v", *state.Read, *state.List)
		}
		view.Close()
	})
}

// A new row goes in at the newest end; away from it, one that finds no room
// stays with the source, and the rows the person reads stay.
func TestSidecarListKeepsWhatThePersonReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(200)
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(100, 40), false)
		view.Start()
		sidecarViewSettle()
		grow := func() {
			view.act(func() {
				place := 0
				source.set(func(source *sidecarCountingSource[sidecarTestRow]) {
					place = source.rowCount
					source.rowCount += 1
				})
				view.list.put(source.rowAt(place))
			})
		}
		for range 100 {
			grow()
		}
		if first, last, count := view.places(); first != 200 || last != 299 || count != 100 {
			t.Fatalf("at the end: %d rows, %d to %d", count, first, last)
		}
		view.act(func() { view.list.setAtNewest(false) })
		for range 10 {
			grow()
		}
		if first, last, count := view.places(); first != 200 || last != 299 || count != 100 || !view.app.read().List.HasNewer {
			t.Fatalf("away from it: %d rows, %d to %d", count, first, last)
		}
		view.act(view.list.loadNewer)
		if first, last, count := view.places(); first != 210 || last != 309 || count != 100 || view.app.read().List.HasNewer {
			t.Fatalf("back at it: %d rows, %d to %d", count, first, last)
		}
		view.Close()
	})
}

// A row at an edge that moves past the rows beyond it leaves the window, which
// has none of the rows between.
func TestSidecarListLetsGoOfARowThatMovedAway(t *testing.T) {
	for _, newestFirst := range []bool{false, true} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newSidecarCountingTestSource(1000)
			view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(80, 40), newestFirst)
			view.Start()
			sidecarViewSettle()
			for range 5 {
				view.act(view.list.loadOlder)
			}
			view.act(view.list.loadNewer)
			move := func(from int, to int) {
				row := source.rowAt(from)
				row.Place = to
				view.act(func() { view.list.put(row) })
			}
			check := func(what string, first int, last int) {
				t.Helper()
				gotFirst, gotLast, count := view.places()
				if newestFirst {
					gotFirst, gotLast = gotLast, gotFirst
				}
				if list := view.app.read().List; gotFirst != first || gotLast != last || count != last-first+1 || !list.HasOlder || !list.HasNewer {
					t.Fatalf("%s: %d rows, %d to %d, %+v", what, count, gotFirst, gotLast, *list)
				}
			}
			check("in the middle", 800, 879)
			move(879, 1000)
			check("the newest row became the newest of all", 800, 878)
			move(800, -1)
			check("the oldest row became the oldest of all", 801, 878)
			// with none left to read on from, the newest page is shown
			for place := 802; place < 879; place += 1 {
				view.do(func() { view.list.remove(source.rowAt(place).Key) })
			}
			move(801, 2000)
			if first, last, count := view.places(); min(first, last) != 960 || max(first, last) != 999 || count != 40 {
				t.Fatalf("all of them left: %d rows, %d to %d", count, first, last)
			}
			view.Close()
		})
	}
}

// A page asked for from a row that was let go of while it was read is dropped,
// since it would leave a gap in the window. The edge stays there to be asked.
func TestSidecarListDropsAPageThatNoLongerJoins(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(1000)
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(80, 40), false)
		view.Start()
		sidecarViewSettle()
		view.act(view.list.loadOlder)
		source.set(func(source *sidecarCountingSource[sidecarTestRow]) { source.delay = time.Second })
		view.do(view.list.loadOlder)
		synctest.Wait()
		// the person scrolls back to the newest end, where a new row takes the
		// place of the oldest
		view.do(func() { view.list.setAtNewest(true) })
		source.set(func(source *sidecarCountingSource[sidecarTestRow]) { source.rowCount += 1 })
		view.act(func() { view.list.put(source.rowAt(1000)) })
		list := view.app.read().List
		if first, last, count := view.places(); first != 921 || last != 1000 || count != 80 || !list.HasOlder || list.Older != SidecarListIdle {
			t.Fatalf("%d rows, %d to %d, %+v", count, first, last, *list)
		}
		view.act(view.list.loadOlder)
		if first, last, count := view.places(); first != 881 || last != 960 || count != 80 {
			t.Fatalf("asked again: %d rows, %d to %d", count, first, last)
		}
		view.Close()
	})
}

// Text that comes while a page is read is kept when it goes on from the page's,
// with no other read, and never brings back the rest of the row as the window
// held it before.
func TestSidecarListJoinsTextToThePageRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(200)
		text := "one"
		value := 0
		rowAt := source.rowAt
		source.rowAt = func(i int) *sidecarTestRow {
			row := rowAt(i)
			if i == 199 {
				row.Value = value
				row.text = sidecarTextOf(text)
			}
			return row
		}
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(100, 40), false)
		view.Start()
		sidecarViewSettle()
		key := rowAt(199).Key
		source.set(func(source *sidecarCountingSource[sidecarTestRow]) { source.delay = time.Second })
		// a refresh whose page has pageText, while piece is said to come at at
		refresh := func(pageText string, pageValue int, at int, piece string) (readCount int) {
			before, _, _ := source.counts()
			source.set(func(*sidecarCountingSource[sidecarTestRow]) { text, value = pageText, pageValue })
			view.do(func() { view.list.refresh(false) })
			synctest.Wait()
			view.act(func() { view.list.appendText(key, at, piece) })
			after, _, _ := source.counts()
			return after - before
		}
		check := func(what string, wantText string, wantValue int) {
			t.Helper()
			if got := view.holder.texts[key]; got != wantText || view.list.row(key).Value != wantValue {
				t.Fatalf("%s: %q with %d", what, got, view.list.row(key).Value)
			}
		}
		if reads := refresh("one", 1, 3, " two"); reads != 1 {
			t.Fatalf("%d reads for a page whose text goes on", reads)
		}
		check("it goes on", "one two", 1)
		if reads := refresh("one two", 2, -1, " six"); reads != 1 {
			t.Fatalf("%d reads for a page whose text goes on", reads)
		}
		check("it goes on from an end that is not told", "one two six", 2)
		// the source set the text anew, and the piece is of the new one
		refresh("ten eleven!", 3, 10, "!")
		check("another text", "ten eleven!", 3)
		view.Close()
	})
}

// A row that did not change is the same value after a refresh, and no change is
// told; one that did crosses alone.
func TestSidecarListKeepsRowsThatDidNotChange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(1000)
		value := 0
		rowAt := source.rowAt
		source.rowAt = func(i int) *sidecarTestRow {
			row := rowAt(i)
			if i == 980 {
				row.Value = value
			}
			return row
		}
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(100, 40), false)
		view.Start()
		sidecarViewSettle()
		rows := slices.Clone(view.current().window.rows)
		calls := view.app.calls()
		view.act(func() { view.list.refresh(false) })
		if view.app.calls() == calls {
			t.Fatal("a refresh that read more rows was not told")
		}
		calls = view.app.calls()
		view.act(func() { view.list.refresh(false) })
		view.act(func() { view.list.refresh(false) })
		calls = view.app.calls()
		added := view.holder.addedRowCount
		view.act(func() { view.list.refresh(false) })
		now := view.current().window.rows
		if view.app.calls() != calls || !slices.Equal(now[len(now)-len(rows):], rows) {
			t.Fatal("rows that did not change are other values")
		}
		source.set(func(*sidecarCountingSource[sidecarTestRow]) { value = 1 })
		version := view.list.row("row-00000980").Version
		view.act(func() { view.list.refresh(false) })
		if view.app.calls() != calls+1 || view.holder.addedRowCount != added+1 {
			t.Fatalf("one changed row crossed as %d", view.holder.addedRowCount-added)
		}
		if row := view.list.row("row-00000980"); row.Version <= version || row.Value != 1 {
			t.Fatalf("version %d after %d", row.Version, version)
		}
		view.app.checkGiven()
		view.Close()
	})
}

// Text that streams crosses as what was added, without its row; a piece that
// comes twice is added once, and one that is missing is read from the source.
func TestSidecarListStreamsText(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(10)
		sourceText := "text"
		rowAt := source.rowAt
		source.rowAt = func(i int) *sidecarTestRow {
			row := rowAt(i)
			if i == 9 {
				row.text = sidecarTextOf(sourceText)
			}
			return row
		}
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(100, 40), false)
		view.Start()
		sidecarViewSettle()
		const key = "row-00000009"
		check := func(what string, want string, rowCount int, textByteCount int) {
			t.Helper()
			if got := view.holder.texts[key]; got != want {
				t.Fatalf("%s: the app has %q, want %q", what, got, want)
			}
			if view.holder.addedRowCount != rowCount || view.holder.textByteCount != textByteCount {
				t.Fatalf("%s: %d rows and %d bytes of text crossed, want %d and %d",
					what, view.holder.addedRowCount, view.holder.textByteCount, rowCount, textByteCount)
			}
		}
		check("open", "text", 10, 40)
		view.act(func() { view.list.appendText(key, 4, " more") })
		check("a piece", "text more", 10, 45)
		view.act(func() { view.list.appendText(key, 4, " more") })
		check("the same piece", "text more", 10, 45)
		view.act(func() { view.list.appendText(key, 7, "re and") })
		check("a piece that overlaps", "text more and", 10, 49)
		view.act(func() { view.list.appendText(key, -1, " so") })
		check("a piece at the end", "text more and so", 10, 52)
		view.act(func() { view.list.setText(key, "text more and so on") })
		check("the whole, longer", "text more and so on", 10, 55)
		calls := view.app.calls()
		view.act(func() { view.list.setText(key, "text more and so on") })
		if view.app.calls() != calls {
			t.Fatal("the same text was told")
		}
		view.act(func() { view.list.setText(key, "redacted") })
		check("the whole, another", "redacted", 10, 63)
		source.set(func(*sidecarCountingSource[sidecarTestRow]) { sourceText = "redacted again" })
		view.act(func() { view.list.appendText(key, 11, "ain") })
		check("a missing piece", "redacted again", 10, 69)
		view.act(func() {
			view.list.appendText("no such row", 0, "text")
			view.list.setText("no such row", "text")
		})
		check("a row that is not held", "redacted again", 10, 69)
		view.act(func() { view.list.remove(key) })
		if _, ok := view.holder.texts[key]; ok {
			t.Fatal("the text of a row that is gone is still held")
		}
		view.app.checkGiven()
		view.Close()
	})
}

// The window is bounded by the bytes of its texts as well, and the row being
// written stays.
func TestSidecarListIsBoundedInTextBytes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(1000)
		rowAt := source.rowAt
		source.rowAt = func(i int) *sidecarTestRow {
			row := rowAt(i)
			row.text = sidecarTextOf(strings.Repeat("x", 1000))
			return row
		}
		settings := sidecarTestListSettings(100, 20)
		settings.TextByteLimit = 50 * 1000
		view := newSidecarTestListView(t, ownerCtx, source, settings, false)
		view.Start()
		for range 10 {
			sidecarViewSettle()
			view.do(view.list.loadOlder)
		}
		sidecarViewSettle()
		if _, _, count := view.places(); count != 50 {
			t.Fatalf("%d rows of 1000 bytes", count)
		}
		view.act(view.list.openNewest)
		view.act(func() { view.list.appendText("row-00000999", 1000, strings.Repeat("y", 45*1000)) })
		if first, last, count := view.places(); last != 999 || count != 5 || first != 995 || len(view.holder.texts) != 5 {
			t.Fatalf("%d rows, %d to %d, %d texts", count, first, last, len(view.holder.texts))
		}
		view.act(func() { view.list.appendText("row-00000999", 46*1000, strings.Repeat("y", 45*1000)) })
		if _, last, count := view.places(); last != 999 || count != 1 || len(view.holder.texts["row-00000999"]) != 91*1000 {
			t.Fatalf("%d rows to %d", count, last)
		}
		view.Close()
	})
}

// The splices of any two windows lead from the one to the other, and a row that
// moved is taken out and put in once.
func TestSidecarListEditsLeadToTheRowsNow(t *testing.T) {
	// a fixed seed, so a failure is the same each run
	random := rand.New(rand.NewPCG(1, 2))
	rowOf := func(key int, version int64) *sidecarTestRow {
		return &sidecarTestRow{Key: fmt.Sprint(key), Version: version}
	}
	check := func(held []*sidecarTestRow, now []*sidecarTestRow) (editCount int, addedCount int) {
		t.Helper()
		got := slices.Clone(held)
		sidecarListEdits(held, now, func(edit *SidecarListEdit, rows []*sidecarTestRow) {
			if len(rows) != edit.Added {
				t.Fatalf("%+v with %d rows", *edit, len(rows))
			}
			got = slices.Replace(got, edit.Start, edit.Start+edit.Removed, rows...)
			editCount += 1
			addedCount += edit.Added
		})
		if !slices.EqualFunc(got, now, func(a *sidecarTestRow, b *sidecarTestRow) bool {
			return a.Key == b.Key && a.Version == b.Version
		}) {
			t.Fatalf("from %v to %v came %v", sidecarTestKeys(held), sidecarTestKeys(now), sidecarTestKeys(got))
		}
		return
	}
	for range 5000 {
		rows := func() []*sidecarTestRow {
			rows := []*sidecarTestRow{}
			for _, key := range random.Perm(12)[:random.IntN(12)] {
				rows = append(rows, rowOf(key, int64(random.IntN(2))))
			}
			if random.IntN(2) == 0 {
				slices.SortFunc(rows, func(a *sidecarTestRow, b *sidecarTestRow) int { return strings.Compare(a.Key, b.Key) })
			}
			return rows
		}
		check(rows(), rows())
	}

	held := []*sidecarTestRow{}
	for i := range 200 {
		held = append(held, rowOf(1000+i, 1))
	}
	bumped := append([]*sidecarTestRow{rowOf(1150, 2)}, slices.Delete(slices.Clone(held), 150, 151)...)
	if edits, added := check(held, bumped); edits != 2 || added != 1 {
		t.Errorf("a row to the top is %d splices with %d rows", edits, added)
	}
	if edits, added := check(bumped, held); edits != 2 || added != 1 {
		t.Errorf("a row back from the top is %d splices with %d rows", edits, added)
	}
	changed := slices.Clone(held)
	changed[70] = rowOf(1070, 2)
	if edits, added := check(held, changed); edits != 1 || added != 1 {
		t.Errorf("a changed row is %d splices with %d rows", edits, added)
	}
	if edits, _ := check(held, slices.Clone(held)); edits != 0 {
		t.Errorf("no change is %d splices", edits)
	}
}

// The pages of an answer that came whole are those of a source with a cursor,
// for each row to start from, one that is gone included, and rows of one place
// stay in one order.
func TestSidecarPageOfAWholeAnswer(t *testing.T) {
	compare := func(a *sidecarTestRow, b *sidecarTestRow) int { return a.Place - b.Place }
	rows := []*sidecarTestRow{}
	for i := range 9 {
		// three to a place, and none at places 1, 3 and 5
		rows = append(rows, &sidecarTestRow{Key: fmt.Sprint("k", i), Place: 2 * (i / 3)})
	}
	shuffled := slices.Clone(rows)
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(shuffled), func(i int, j int) {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	})
	from := append([]*sidecarTestRow{nil, {Key: "gone", Place: -1}, {Key: "gone", Place: 1}, {Key: "k1a", Place: 0}, {Key: "gone", Place: 9}}, rows...)
	for _, from := range from {
		for _, older := range []bool{false, true} {
			for _, inclusive := range []bool{false, true} {
				for _, rowCount := range []int{1, 4, 20} {
					request := &sidecarPageRequest[sidecarTestRow]{from: from, older: older, inclusive: inclusive, rowCount: rowCount}
					want := slices.DeleteFunc(slices.Clone(rows), func(row *sidecarTestRow) bool {
						if from == nil {
							return false
						}
						order := sidecarCompareRows(compare, row, from)
						if older {
							order = -order
						}
						return order < 0 || order == 0 && !inclusive
					})
					more := rowCount < len(want)
					if more && older {
						want = want[len(want)-rowCount:]
					} else if more {
						want = want[:rowCount]
					}
					for _, answer := range [][]*sidecarTestRow{rows, shuffled} {
						page := sidecarPageOf(answer, request, compare)
						if !slices.Equal(sidecarTestKeys(page.rows), sidecarTestKeys(want)) || page.more != more || page.totalCount != len(rows) {
							t.Fatalf("from %+v older %t inclusive %t: %v more %t, want %v more %t",
								from, older, inclusive, sidecarTestKeys(page.rows), page.more, sidecarTestKeys(want), more)
						}
						for _, row := range page.rows {
							if slices.Contains(answer, row) {
								t.Fatal("a page has the source's own row, which the list writes to")
							}
						}
					}
				}
			}
		}
	}
}

func sidecarTestKeys(rows []*sidecarTestRow) []string {
	keys := []string{}
	for _, row := range rows {
		keys = append(keys, fmt.Sprintf("%s.%d", row.Key, row.Version))
	}
	return keys
}

// A source that changes while it is read. Its reads take time, and answer with
// what it held as they began or as they ended.
type sidecarTestLiveSource struct {
	random *rand.Rand
	// by place, all on the test's goroutine but for reads, which the bubble's
	// lock-free handoff orders: rows is guarded by lock
	lock chan struct{}
	rows []*sidecarTestRow
	next int
}

func (self *sidecarTestLiveSource) withLock(do func()) {
	self.lock <- struct{}{}
	defer func() { <-self.lock }()
	do()
}

func (self *sidecarTestLiveSource) readPage(ctx context.Context, request *sidecarPageRequest[sidecarTestRow]) (*sidecarPage[sidecarTestRow], error) {
	var page *sidecarPage[sidecarTestRow]
	var before, after time.Duration
	self.withLock(func() {
		before = time.Duration(self.random.IntN(30)) * time.Millisecond
		after = time.Duration(self.random.IntN(30)) * time.Millisecond
	})
	if err := sidecarViewWait(ctx, before); err != nil {
		return nil, err
	}
	self.withLock(func() {
		rows := slices.Clone(self.rows)
		if request.older {
			slices.Reverse(rows)
		}
		if request.from != nil {
			rows = slices.DeleteFunc(rows, func(row *sidecarTestRow) bool {
				order := row.Place - request.from.Place
				if request.older {
					order = -order
				}
				return order < 0 || order == 0 && !request.inclusive
			})
		}
		page = &sidecarPage[sidecarTestRow]{more: request.rowCount < len(rows)}
		for _, row := range rows[:min(request.rowCount, len(rows))] {
			// as if it were read from its file again
			given := *row
			given.Version = 0
			given.text = sidecarTextOf(row.text.from(0))
			page.rows = append(page.rows, &given)
		}
	})
	return page, sidecarViewWait(ctx, after)
}

// Whatever a source does while pages are read, evicted and read again, once it
// is quiet the window is a part of it with no gap and nothing old, its edges say
// what is beyond, and the app holds just that. The source says each change, or
// only that it changed.
func TestSidecarListFollowsALiveSource(t *testing.T) {
	for seed := range uint64(60) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			// a seed for each run, so a failure is the same when it is run again
			random := rand.New(rand.NewPCG(seed, 7))
			saysOnlyChanged := seed%3 == 2
			newestFirst := seed%2 == 1
			source := &sidecarTestLiveSource{random: rand.New(rand.NewPCG(seed, 8)), lock: make(chan struct{}, 1)}
			add := func() *sidecarTestRow {
				row := &sidecarTestRow{Key: fmt.Sprintf("k%d", source.next), Place: source.next, text: sidecarTextOf("t")}
				source.next += 1
				source.rows = append(source.rows, row)
				return row
			}
			for range random.IntN(80) {
				add()
			}
			settings := sidecarTestListSettings(20, 7)
			settings.RefreshInterval = 20 * time.Millisecond
			view := newSidecarTestListView(t, ownerCtx, source, settings, newestFirst)
			// tells the controller of a change, as a copy or as nothing but that
			say := func(tell func()) {
				if saysOnlyChanged {
					view.do(func() { view.list.refresh(false) })
				} else {
					view.do(tell)
				}
			}
			put := func(row *sidecarTestRow) {
				given := *row
				given.text = sidecarTextOf(row.text.from(0))
				say(func() { view.list.put(&given) })
			}
			step := func() {
				source.withLock(func() {
					n := len(source.rows)
					action := random.IntN(12)
					if n == 0 {
						action = 0
					}
					switch action {
					case 0, 1, 2:
						put(add())
					case 3, 4:
						i := random.IntN(n)
						row := *source.rows[i]
						row.Value += 1
						source.rows[i] = &row
						put(&row)
					case 5:
						// to the newest end, as a mail thread with a new message
						i := random.IntN(n)
						row := *source.rows[i]
						row.Place = source.next
						source.next += 1
						source.rows = append(slices.Delete(source.rows, i, i+1), &row)
						put(&row)
					case 6:
						i := random.IntN(n)
						key := source.rows[i].Key
						source.rows = slices.Delete(source.rows, i, i+1)
						say(func() { view.list.remove(key) })
					case 7, 8, 9:
						i := random.IntN(n)
						row := *source.rows[i]
						at := row.text.byteCount
						piece := fmt.Sprintf(" %d", random.IntN(1000))
						row.text = row.text.appended(piece)
						source.rows[i] = &row
						say(func() { view.list.appendText(row.Key, at, piece) })
					case 10:
						i := random.IntN(n)
						row := *source.rows[i]
						text := fmt.Sprintf("whole %d", random.IntN(1000))
						row.text = sidecarTextOf(text)
						source.rows[i] = &row
						say(func() { view.list.setText(row.Key, text) })
					case 11:
						if n < 100 {
							return
						}
						source.rows = nil
						say(func() { view.list.refresh(false) })
					}
				})
			}
			check := func(when int) {
				sidecarViewSettle()
				window := &view.current().window
				rows := slices.Clone(window.rows)
				if newestFirst {
					slices.Reverse(rows)
				}
				describe := func() string {
					keys := []string{}
					for _, row := range source.rows {
						keys = append(keys, row.Key)
					}
					return fmt.Sprintf("seed %d step %d: window %v (older %t newer %t) of %v",
						seed, when, sidecarTestKeys(rows), window.hasOlder, window.hasNewer, keys)
				}
				if settings.RowLimit < len(rows) || window.older != "" || window.newer != "" {
					t.Fatalf("%s: over the limit or still reading", describe())
				}
				first := 0
				if 0 < len(rows) {
					first = slices.IndexFunc(source.rows, func(row *sidecarTestRow) bool { return row.Key == rows[0].Key })
				}
				if first < 0 || len(source.rows) < first+len(rows) {
					t.Fatalf("%s: rows that are gone", describe())
				}
				for i, row := range rows {
					want := source.rows[first+i]
					if row.Key != want.Key || row.Value != want.Value || row.Place != want.Place || row.text.from(0) != want.text.from(0) {
						t.Fatalf("%s: row %d is %+v %q, the source has %+v %q", describe(), i, *row, row.text.from(0), *want, want.text.from(0))
					}
				}
				if 0 < first && !window.hasOlder || first+len(rows) < len(source.rows) && !window.hasNewer {
					t.Fatalf("%s: rows beyond an edge that says there are none", describe())
				}
				if len(rows) == 0 && 0 < len(source.rows) {
					t.Fatalf("%s: nothing is shown", describe())
				}
				if !slices.EqualFunc(view.holder.rows, window.rows, func(a *sidecarTestRow, b *sidecarTestRow) bool {
					return a.Key == b.Key && a.Version == b.Version && a.Value == b.Value && view.holder.texts[a.Key] == b.text.from(0)
				}) || len(view.holder.texts) != len(window.rows) {
					t.Fatalf("%s: the app holds %v and %d texts", describe(), sidecarTestKeys(view.holder.rows), len(view.holder.texts))
				}
			}
			view.Start()
			for i := range 400 {
				switch random.IntN(12) {
				case 0, 1:
					view.do(view.list.loadOlder)
				case 2:
					view.do(view.list.loadNewer)
				case 3:
					atNewest := random.IntN(2) == 0
					view.do(func() { view.list.setAtNewest(atNewest) })
				case 4:
					if random.IntN(8) == 0 {
						view.do(view.list.openNewest)
					}
				case 5:
					if random.IntN(8) == 0 {
						asked := random.IntN(2) == 0
						view.do(func() { view.list.refresh(asked) })
					}
				case 6:
					if random.IntN(20) == 0 {
						view.Stop()
						view.Start()
					}
				default:
					step()
				}
				if random.IntN(3) == 0 {
					time.Sleep(time.Duration(random.IntN(20)) * time.Millisecond)
				}
				if random.IntN(60) == 0 {
					check(i)
				}
			}
			check(400)
			view.app.checkGiven()
			view.Close()
		})
	}
}
