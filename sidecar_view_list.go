//go:build !ios_extension

package sdk

// sidecar_view_list.go -- a window over a list that can grow without end: a
// mailbox, a history, a session. It holds a bounded number of rows, asks its
// source for the older and the newer ones as the app comes near an edge, and
// drops those at the other edge, which are read from the source again when they
// are needed.
//
//   - A row has a key, which is its own for good, and a version, which rises
//     when what the row draws changes. A row that did not change is the same
//     pointer in every window that holds it.
//   - The person is at the newest end, or not (setAtNewest). At it, a new row
//     goes in and the oldest go out. Away from it, a new row never takes one the
//     person reads: once the window is full the new rows stay out, hasNewer says
//     so, and loadNewer reads them from the source.
//   - What the source says while a page is being read is applied again over the
//     page, which may be older.
//
// An app holds the rows by version, and takes the splices that lead from the
// version it holds to the one now (sidecarListWindowOf), so one changed row
// crosses a binding as one row.

import (
	"context"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

// The state of reading more rows at one edge (SidecarListWindow.Older, Newer).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarListIdle    = "idle"
	SidecarListLoading = "loading"
	// the last read failed: offer Retry, and do not ask again by itself
	SidecarListFailed = "failed"
)

// The tunables of a windowed list.
type sidecarListSettings struct {
	// The most rows held. 200 is about ten phone screens, enough that a fling
	// does not outrun a page's read. Must be more than PageRowCount.
	RowLimit int
	// The most bytes of streamed text the rows hold together, since a few rows
	// of tool output can outweigh thousands of others. Whichever limit is met
	// first counts, and one row always stays. 4 MiB is small beside what a phone
	// gives an app. Non-positive: no limit.
	TextByteLimit int
	// The rows read at once at an edge.
	PageRowCount int
	// The least time between two quiet refreshes, for a source that says it
	// changed many times a second. Non-positive: none.
	RefreshInterval time.Duration
}

func defaultSidecarListSettings() *sidecarListSettings {
	return &sidecarListSettings{
		RowLimit:        200,
		TextByteLimit:   4 * 1024 * 1024,
		PageRowCount:    50,
		RefreshInterval: 250 * time.Millisecond,
	}
}

// What a row of a windowed list has, on its pointer.
type sidecarListRow interface {
	// its own for good, and no other row's
	rowKey() string
	// where its Version is, which the list sets
	rowVersion() *int64
}

// What a row with streamed text has as well.
type sidecarTextRow interface {
	sidecarListRow
	// where its text is, which crosses as SidecarTextEdits, never in the row
	rowText() *sidecarText
}

func sidecarRowKey[R any](row *R) string {
	return any(row).(sidecarListRow).rowKey()
}

func sidecarRowVersion[R any](row *R) *int64 {
	return any(row).(sidecarListRow).rowVersion()
}

// The text of a row, nil when its kind has none.
func sidecarRowText[R any](row *R) *sidecarText {
	if textRow, ok := any(row).(sidecarTextRow); ok {
		return textRow.rowText()
	}
	return nil
}

// The place of the row with key, -1 for none.
func sidecarRowIndex[R any](rows []*R, key string) int {
	for i, row := range rows {
		if sidecarRowKey(row) == key {
			return i
		}
	}
	return -1
}

// What a list asks of its source.
type sidecarPageRequest[R any] struct {
	// the row to read from; nil for the newest one, or the oldest one when
	// reading newer. It may have gone from the source since: its place counts
	from *R
	// from itself is wanted too
	inclusive bool
	// toward older rows, else toward newer
	older bool
	// the most rows wanted
	rowCount int
}

// A source's answer.
type sidecarPage[R any] struct {
	// in any order. The list takes them over: each is a new value
	rows []*R
	// there are rows beyond these, in the direction asked
	more bool
	// how many the whole list has, for "of 1,240"; 0 when not known
	totalCount int
	// what the source says beside the rows, such as counts or a switch, for the
	// config's setFacts; nil for nothing
	facts any
}

// Where the rows come from. A read runs off the view's goroutine and ends when
// ctx does. One that can answer from this device does not wait for the network.
type sidecarListSource[R any] interface {
	readPage(ctx context.Context, request *sidecarPageRequest[R]) (*sidecarPage[R], error)
}

// The rows a list holds, in a controller's state: immutable, as the state is.
type sidecarWindow[R any] struct {
	// in the order shown, nil for none
	rows     []*R
	hasOlder bool
	hasNewer bool
	// "" idle, else SidecarListLoading or SidecarListFailed
	older string
	newer string
	// of the whole list, 0 when not known
	totalCount int
}

// Nothing in the list: not in the window, and not beyond it.
func (self *sidecarWindow[R]) empty() bool {
	return len(self.rows) == 0 && !self.hasOlder && !self.hasNewer
}

// Which read of a list is out.
type sidecarListLoad int

const (
	sidecarListLoadNone sidecarListLoad = iota
	// the newest page, in place of the rows held
	sidecarListLoadOpen
	// the rows held, again
	sidecarListLoadRefresh
	sidecarListLoadOlder
	sidecarListLoadNewer
)

// What a list is made of. Every field is needed but newestFirst and setFacts.
type sidecarListConfig[S any, R any] struct {
	source   sidecarListSource[R]
	settings *sidecarListSettings
	// where the window and its read's state are in the controller's state
	windowOf func(state *S) *sidecarWindow[R]
	readOf   func(state *S) *sidecarRead
	// the older row first; two that compare equal go by their keys
	compare func(a *R, b *R) int
	// the newest row is shown first, as in a mailbox, not last, as in a
	// conversation
	newestFirst bool
	// sets a page's facts in the state, in the one change that sets its rows;
	// nil when no page has any
	setFacts func(state *S, facts any)
}

// A windowed list of a controller. For the view's goroutine alone, as its
// methods are.
type sidecarList[S any, R any] struct {
	sidecarListConfig[S, R]
	view *sidecarView[S]

	// one read at a time, and which it is
	asks sidecarViewAsks
	load sidecarListLoad
	// refresh after the read that is out
	refreshNext bool
	// what the source said while a page was being read, by key: the row, or nil
	// for one that is gone
	saidRows map[string]*R
	// how far the text of a row that is not held had come while a page was being
	// read, which may bring the row with less
	saidTextEnds map[string]int
	// how often rows were dropped at the oldest and at the newest edge: a page
	// read from an edge that has since moved does not join on
	oldestDrops int
	newestDrops int

	opened bool
	// the person is at the newest end, so the oldest rows make room
	atNewest    bool
	rowVersion  int64
	answeredAt  time.Time
	refreshedAt time.Time
}

// A list over a window of the view's state. Nothing is read until open.
func newSidecarList[S any, R any, P interface {
	*R
	sidecarListRow
}](view *sidecarView[S], config sidecarListConfig[S, R]) *sidecarList[S, R] {
	return &sidecarList[S, R]{
		sidecarListConfig: config,
		view:              view,
		saidRows:          map[string]*R{},
		saidTextEnds:      map[string]int{},
		atNewest:          true,
	}
}

// The read that is out. A Stop ends it.
func (self *sidecarList[S, R]) loading() sidecarListLoad {
	if !self.asks.asking() {
		return sidecarListLoadNone
	}
	return self.load
}

func (self *sidecarList[S, R]) window() *sidecarWindow[R] {
	return self.windowOf(self.view.current())
}

// Shows the list, at each start: the newest page the first time, and what is
// shown read again after.
func (self *sidecarList[S, R]) open() {
	if self.opened {
		self.refresh(false)
	} else {
		self.openNewest()
	}
}

// Goes to the newest page, from wherever the window is. The rows shown stay
// until it is read.
func (self *sidecarList[S, R]) openNewest() {
	self.opened = true
	self.atNewest = true
	self.start(sidecarListLoadOpen, true)
}

// Whether the person is at the newest end, as the app's scrolling says. Loading
// at an edge says it as well.
func (self *sidecarList[S, R]) setAtNewest(atNewest bool) {
	self.atNewest = atNewest
}

// Reads the next older rows. Nothing while they are being read, or with none.
func (self *sidecarList[S, R]) loadOlder() {
	loading := self.loading()
	if !self.window().hasOlder || loading == sidecarListLoadOlder || loading == sidecarListLoadOpen {
		return
	}
	self.atNewest = false
	self.start(sidecarListLoadOlder, true)
}

// Reads the next newer rows. Nothing while they are being read, or with none.
func (self *sidecarList[S, R]) loadNewer() {
	loading := self.loading()
	if !self.window().hasNewer || loading == sidecarListLoadNewer || loading == sidecarListLoadOpen {
		return
	}
	self.atNewest = true
	self.start(sidecarListLoadNewer, true)
}

// Reads the rows held again: asked, for the person's Retry or pull, or quietly,
// for a source that says only that it changed. Rows that did not change keep
// their values. Many calls while one runs are one more read.
func (self *sidecarList[S, R]) refresh(asked bool) {
	if self.loading() == sidecarListLoadNone {
		self.start(sidecarListLoadRefresh, asked)
		return
	}
	self.refreshNext = true
	self.view.change(func(state *S) {
		self.readOf(state).begin(asked)
	})
}

// Begins a read. One already out is replaced; a refresh that was is made after.
func (self *sidecarList[S, R]) start(load sidecarListLoad, asked bool) {
	whole := load == sidecarListLoadOpen || load == sidecarListLoadRefresh
	self.refreshNext = !whole && (self.refreshNext || self.loading() == sidecarListLoadRefresh)
	self.load = load
	clear(self.saidRows)
	clear(self.saidTextEnds)

	request := self.requestOf(load)
	self.view.change(func(state *S) {
		window := self.windowOf(state)
		window.older = sidecarListEdgeAfter(window.older, load == sidecarListLoadOlder)
		window.newer = sidecarListEdgeAfter(window.newer, load == sidecarListLoadNewer)
		if whole {
			self.readOf(state).begin(asked)
		}
	})
	wait := time.Duration(0)
	if load == sidecarListLoadRefresh {
		if !asked {
			wait = max(self.settings.RefreshInterval-time.Since(self.refreshedAt), 0)
		}
		self.refreshedAt = time.Now().Add(wait)
	}
	oldestDrops := self.oldestDrops
	newestDrops := self.newestDrops
	sidecarViewAsk(self.view, &self.asks, func(ctx context.Context) (*sidecarPage[R], error) {
		if 0 < wait {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return nil, err
			}
		}
		return self.source.readPage(ctx, request)
	}, func(page *sidecarPage[R], err error) {
		if err == nil && page == nil {
			err = &sidecarReadError{}
		}
		moved := load == sidecarListLoadOlder && oldestDrops != self.oldestDrops ||
			load == sidecarListLoadNewer && newestDrops != self.newestDrops
		self.answered(load, request, page, err, moved)
	})
}

// An edge's state as a read begins or ends: loading when the read is its own,
// and a failure kept until then.
func sidecarListEdgeAfter(edge string, loading bool) string {
	switch {
	case loading:
		return SidecarListLoading
	case edge == SidecarListLoading:
		return ""
	}
	return edge
}

// What to ask for a load: the rows after an edge, the newest page, or the rows
// held, from the end the person is at so that those are the ones that stay.
func (self *sidecarList[S, R]) requestOf(load sidecarListLoad) *sidecarPageRequest[R] {
	window := self.window()
	var oldest *R
	var newest *R
	if n := len(window.rows); 0 < n {
		oldest, newest = window.rows[0], window.rows[n-1]
		if self.newestFirst {
			oldest, newest = newest, oldest
		}
	}
	request := &sidecarPageRequest[R]{
		older:    load != sidecarListLoadNewer,
		rowCount: self.settings.PageRowCount,
	}
	switch load {
	case sidecarListLoadOlder:
		request.from = oldest
	case sidecarListLoadNewer:
		request.from = newest
	case sidecarListLoadRefresh:
		request.rowCount = min(len(window.rows)+self.settings.PageRowCount, self.settings.RowLimit)
		request.inclusive = true
		request.older = self.atNewest
		if self.atNewest && window.hasNewer {
			request.from = newest
		} else if !self.atNewest && window.hasOlder {
			request.from = oldest
		}
	}
	return request
}

// Applies the answer of a read, then what the source said while it ran.
func (self *sidecarList[S, R]) answered(
	load sidecarListLoad,
	request *sidecarPageRequest[R],
	page *sidecarPage[R],
	err error,
	moved bool,
) {
	saidRows := self.saidRows
	self.saidRows = map[string]*R{}
	hidden := false
	if err == nil {
		self.answeredAt = time.Now()
	}
	setFacts := func(state *S) {
		if page.facts != nil && self.setFacts != nil {
			self.setFacts(state, page.facts)
		}
	}
	self.view.change(func(state *S) {
		window := self.windowOf(state)
		window.older = sidecarListEdgeAfter(window.older, false)
		window.newer = sidecarListEdgeAfter(window.newer, false)
		switch {
		case err != nil && load == sidecarListLoadOlder:
			window.older = SidecarListFailed
		case err != nil && load == sidecarListLoadNewer:
			window.newer = SidecarListFailed
		case err != nil:
			if hidden = self.readOf(state).fail(err, self.answeredAt); hidden {
				*window = sidecarWindow[R]{}
			}
		case load == sidecarListLoadOpen || load == sidecarListLoadRefresh:
			sidecarReadAnswered(state, self.readOf, self.answeredAt, func() bool {
				setFacts(state)
				self.replaceRows(window, request, page)
				self.applySaid(window, saidRows)
				return window.empty()
			})
		case !moved:
			setFacts(state)
			self.joinRows(window, request, page)
			self.applySaid(window, saidRows)
			self.readOf(state).empty = window.empty()
		}
	})
	for _, row := range self.window().rows {
		if end, ok := self.saidTextEnds[sidecarRowKey(row)]; ok && sidecarRowText(row).byteCount < end {
			self.refreshNext = true
		}
	}
	clear(self.saidTextEnds)
	if hidden {
		self.refreshNext = false
		self.view.forgetState()
	} else if self.refreshNext {
		self.refresh(false)
	}
}

// The rows of a page in place of those held. A row held that did not change
// stays the same value.
func (self *sidecarList[S, R]) replaceRows(window *sidecarWindow[R], request *sidecarPageRequest[R], page *sidecarPage[R]) {
	rows := make([]*R, 0, len(page.rows))
	for _, row := range page.rows {
		rows = append(rows, self.accepted(window.rows, row))
	}
	window.rows = self.inOrder(rows)
	window.totalCount = page.totalCount
	if request.older {
		window.hasOlder = page.more
		window.hasNewer = window.hasNewer && request.from != nil
	} else {
		window.hasNewer = page.more
		window.hasOlder = window.hasOlder && request.from != nil
	}
	self.evict(window, request.older)
}

// The rows of a page beside those held.
func (self *sidecarList[S, R]) joinRows(window *sidecarWindow[R], request *sidecarPageRequest[R], page *sidecarPage[R]) {
	rows := slices.Clone(window.rows)
	for _, row := range page.rows {
		accepted := self.accepted(window.rows, row)
		if i := sidecarRowIndex(window.rows, sidecarRowKey(row)); 0 <= i {
			rows[i] = accepted
		} else {
			rows = append(rows, accepted)
		}
	}
	window.rows = self.inOrder(rows)
	if 0 < page.totalCount {
		window.totalCount = page.totalCount
	}
	if request.older {
		window.hasOlder = page.more
	} else {
		window.hasNewer = page.more
	}
	self.evict(window, !request.older)
}

// The row to hold for one the source gave: the one of rows with its key when
// the two draw the same, else the new one with its version.
func (self *sidecarList[S, R]) accepted(rows []*R, row *R) *R {
	if i := sidecarRowIndex(rows, sidecarRowKey(row)); 0 <= i {
		held := rows[i]
		*sidecarRowVersion(row) = *sidecarRowVersion(held)
		// the text is compared apart: a row whose text alone changed is not drawn
		// again, so its version stays
		sameText := true
		text := sidecarRowText(row)
		var given sidecarText
		if text != nil {
			heldText := sidecarRowText(held)
			given = text.following(heldText)
			sameText = given.byteCount == heldText.byteCount && given.extends(heldText) && given.partial == heldText.partial
			*text = *heldText
		}
		same := reflect.DeepEqual(row, held)
		if text != nil {
			*text = given
		}
		if same && sameText {
			return held
		}
		if same {
			return row
		}
	}
	// one count for the whole list, so a row that comes back changed after it
	// was dropped never has a version it had before
	self.rowVersion += 1
	*sidecarRowVersion(row) = self.rowVersion
	return row
}

// The order shown: the older row first by what the source says, and by key when
// that is equal, or the other way around.
func (self *sidecarList[S, R]) compareShown(a *R, b *R) int {
	if self.newestFirst {
		a, b = b, a
	}
	return sidecarCompareRows(self.compare, a, b)
}

// The older row first, and by key where compare calls them equal, so that the
// order is the same in every page and window.
func sidecarCompareRows[R any](compare func(a *R, b *R) int, a *R, b *R) int {
	if order := compare(a, b); order != 0 {
		return order
	}
	return strings.Compare(sidecarRowKey(a), sidecarRowKey(b))
}

// The page asked for out of an answer that came whole, for a source with no
// cursor. compare is the list's. The rows given are copies, so the source keeps
// its answer for the next page: what it holds is that one answer, which it lets
// go at Stop.
func sidecarPageOf[R any](rows []*R, request *sidecarPageRequest[R], compare func(a *R, b *R) int) *sidecarPage[R] {
	if !slices.IsSortedFunc(rows, func(a *R, b *R) int { return sidecarCompareRows(compare, a, b) }) {
		rows = slices.Clone(rows)
		slices.SortFunc(rows, func(a *R, b *R) int { return sidecarCompareRows(compare, a, b) })
	}
	page := &sidecarPage[R]{totalCount: len(rows)}
	if request.from != nil {
		at, found := slices.BinarySearchFunc(rows, request.from, func(row *R, from *R) int {
			return sidecarCompareRows(compare, row, from)
		})
		if found && request.inclusive == request.older {
			at += 1
		}
		if request.older {
			rows = rows[:at]
		} else {
			rows = rows[at:]
		}
	}
	page.more = request.rowCount < len(rows)
	if page.more {
		if request.older {
			rows = rows[len(rows)-request.rowCount:]
		} else {
			rows = rows[:request.rowCount]
		}
	}
	for _, row := range rows {
		given := *row
		page.rows = append(page.rows, &given)
	}
	return page
}

// The rows as they are shown, one for each key; nil for none.
func (self *sidecarList[S, R]) inOrder(rows []*R) []*R {
	if len(rows) == 0 {
		return nil
	}
	slices.SortStableFunc(rows, self.compareShown)
	return slices.CompactFunc(rows, func(a *R, b *R) bool {
		return sidecarRowKey(a) == sidecarRowKey(b)
	})
}

// Drops the oldest or the newest rows until the window is within its limits.
func (self *sidecarList[S, R]) evict(window *sidecarWindow[R], oldest bool) {
	rows := window.rows
	textByteCount := 0
	if 0 < self.settings.TextByteLimit {
		for _, row := range rows {
			if text := sidecarRowText(row); text != nil {
				textByteCount += text.byteCount
			}
		}
	}
	for 1 < len(rows) && (self.settings.RowLimit < len(rows) ||
		0 < self.settings.TextByteLimit && self.settings.TextByteLimit < textByteCount) {
		row := rows[0]
		if oldest == self.newestFirst {
			row = rows[len(rows)-1]
			rows = rows[:len(rows)-1]
		} else {
			rows = rows[1:]
		}
		if text := sidecarRowText(row); text != nil {
			textByteCount -= text.byteCount
		}
	}
	if len(rows) == len(window.rows) {
		return
	}
	// in an array of their own, which does not hold the rows dropped
	window.rows = slices.Clone(rows)
	if oldest {
		window.hasOlder = true
		self.oldestDrops += 1
	} else {
		window.hasNewer = true
		self.newestDrops += 1
	}
}

// Rows the source says are new or changed. Each is a new value, which the list
// takes over. One whose place is outside the window is left to the source.
func (self *sidecarList[S, R]) put(rows ...*R) {
	self.say(func(window *sidecarWindow[R]) {
		for _, row := range rows {
			self.putRow(window, row)
		}
	}, func() {
		for _, row := range rows {
			self.saidRows[sidecarRowKey(row)] = row
		}
	})
}

// Rows the source says are gone.
func (self *sidecarList[S, R]) remove(keys ...string) {
	self.say(func(window *sidecarWindow[R]) {
		for _, key := range keys {
			self.removeRow(window, key)
		}
	}, func() {
		for _, key := range keys {
			self.saidRows[key] = nil
		}
	})
	window := self.window()
	if len(window.rows) == 0 && !window.empty() && self.loading() == sidecarListLoadNone {
		// all that was shown is gone and there is more, with no row at an edge to
		// read it from
		self.atNewest = true
		self.start(sidecarListLoadOpen, false)
	}
}

// Applies what the source said to the window, and keeps it for the page that is
// being read, if one is. The window's rows are apply's own to change.
func (self *sidecarList[S, R]) say(apply func(window *sidecarWindow[R]), keep func()) {
	if self.loading() != sidecarListLoadNone && !self.refreshNext {
		keep()
		if self.settings.RowLimit < len(self.saidRows) {
			// more than a window can use: read the window again after the page
			clear(self.saidRows)
			self.refreshNext = true
		}
	}
	self.view.change(func(state *S) {
		window := self.windowOf(state)
		window.rows = slices.Clone(window.rows)
		apply(window)
		if len(window.rows) == 0 {
			window.rows = nil
		}
		self.readOf(state).empty = window.empty()
	})
}

func (self *sidecarList[S, R]) applySaid(window *sidecarWindow[R], saidRows map[string]*R) {
	if len(saidRows) == 0 {
		return
	}
	window.rows = slices.Clone(window.rows)
	for key, row := range saidRows {
		if row == nil {
			self.removeRow(window, key)
		} else {
			// the value itself is in a window already
			said := *row
			self.putRow(window, &said)
		}
	}
	if len(window.rows) == 0 {
		window.rows = nil
	}
}

func (self *sidecarList[S, R]) putRow(window *sidecarWindow[R], row *R) {
	accepted := self.accepted(window.rows, row)
	if i := sidecarRowIndex(window.rows, sidecarRowKey(row)); 0 <= i {
		inPlace := (i == 0 || self.compareShown(window.rows[i-1], accepted) < 0) &&
			(i == len(window.rows)-1 || self.compareShown(accepted, window.rows[i+1]) < 0)
		if inPlace {
			window.rows[i] = accepted
			return
		}
		window.rows = slices.Delete(window.rows, i, i+1)
	}
	at := sort.Search(len(window.rows), func(i int) bool {
		return 0 < self.compareShown(window.rows[i], accepted)
	})
	oldest := at == 0
	newest := at == len(window.rows)
	if self.newestFirst {
		oldest, newest = newest, oldest
	}
	if oldest && window.hasOlder || newest && window.hasNewer {
		// between it and the window there are rows that are not held
		return
	}
	window.rows = slices.Insert(window.rows, at, accepted)
	self.evict(window, self.atNewest)
}

func (self *sidecarList[S, R]) removeRow(window *sidecarWindow[R], key string) {
	if i := sidecarRowIndex(window.rows, key); 0 <= i {
		window.rows = slices.Delete(window.rows, i, i+1)
	}
}

// The row of key as it is held, only to be read; nil for none.
func (self *sidecarList[S, R]) row(key string) *R {
	window := self.window()
	if i := sidecarRowIndex(window.rows, key); 0 <= i {
		return window.rows[i]
	}
	return nil
}

// Adds text to a row's streamed text, where at is the byte of it the text
// begins at, or -1 for its end. What is held already is not added twice, and
// after a missing piece the rows are read again. For a row outside the window
// it does nothing.
func (self *sidecarList[S, R]) appendText(key string, at int, text string) {
	end := math.MaxInt
	if 0 <= at {
		end = at + len(text)
	}
	gap := false
	self.changeText(key, end, func(held sidecarText) sidecarText {
		heldByteCount := held.byteCount + len(held.partial)
		switch {
		case at < 0:
			return held.appended(text)
		case heldByteCount < at:
			gap = true
			return held
		case at+len(text) <= heldByteCount:
			return held
		}
		return held.appended(text[heldByteCount-at:])
	})
	if gap {
		self.refresh(false)
	}
}

// Sets a row's streamed text whole, as when it is done. The same text is no
// change, and one that begins with what is held adds the rest. For a row
// outside the window it does nothing.
func (self *sidecarList[S, R]) setText(key string, text string) {
	self.changeText(key, math.MaxInt, func(held sidecarText) sidecarText {
		return sidecarTextOf(text).following(&held)
	})
}

// Changes a row's text, which then ends at byte end, or at math.MaxInt when that
// is not known.
func (self *sidecarList[S, R]) changeText(key string, end int, change func(held sidecarText) sidecarText) {
	held := self.row(key)
	if held == nil {
		if self.loading() != sidecarListLoadNone {
			self.saidTextEnds[key] = max(self.saidTextEnds[key], end)
		}
		return
	}
	row := *held
	text := sidecarRowText(&row)
	*text = change(*text)
	self.say(func(window *sidecarWindow[R]) {
		if i := sidecarRowIndex(window.rows, key); 0 <= i {
			window.rows[i] = &row
		}
		if self.atNewest {
			// away from it, the row that grows is at the end that would go
			self.evict(window, true)
		}
	}, func() {
		self.saidRows[key] = &row
	})
}

// One splice of a list: at Start, Removed rows go and the next Added of the
// snapshot's rows come. Applied in order, each to the list the one before left.
type SidecarListEdit struct {
	Start   int `json:"start"`
	Removed int `json:"removed"`
	Added   int `json:"added"`
}

type SidecarListEditList struct {
	exportedList[*SidecarListEdit]
}

func NewSidecarListEditList() *SidecarListEditList {
	return &SidecarListEditList{
		exportedList: *newExportedList[*SidecarListEdit](),
	}
}

// A windowed list in a snapshot, beside the field with its rows: what leads
// from the rows of the version the app asked from to the ones now.
type SidecarListWindow struct {
	// the rows in the window
	Count int `json:"count"`
	// the rows of the whole list; -1 when that is not known
	TotalCount int `json:"total_count"`
	// there are rows beyond the window: LoadOlder and LoadNewer read them
	HasOlder bool `json:"has_older"`
	HasNewer bool `json:"has_newer"`
	// each edge's read, a SidecarList* value
	Older string `json:"older"`
	Newer string `json:"newer"`
	// forget the rows and texts held: the edits make the list from none
	Reset bool                 `json:"reset"`
	Edits *SidecarListEditList `json:"edits"`
}

// The window now as what changed since held, the window the app has, nil for
// none. add takes each row the edits add, in order, for the snapshot's rows.
func sidecarListWindowOf[R any](now *sidecarWindow[R], held *sidecarWindow[R], add func(row *R)) *SidecarListWindow {
	window := &SidecarListWindow{
		Count:      len(now.rows),
		TotalCount: now.totalCount,
		HasOlder:   now.hasOlder,
		HasNewer:   now.hasNewer,
		Older:      now.older,
		Newer:      now.newer,
		Reset:      held == nil,
		Edits:      NewSidecarListEditList(),
	}
	if window.Older == "" {
		window.Older = SidecarListIdle
	}
	if window.Newer == "" {
		window.Newer = SidecarListIdle
	}
	if !now.hasOlder && !now.hasNewer {
		window.TotalCount = len(now.rows)
	} else if now.totalCount <= 0 {
		window.TotalCount = -1
	}
	var heldRows []*R
	if held != nil {
		heldRows = held.rows
	}
	sidecarListEdits(heldRows, now.rows, func(edit *SidecarListEdit, rows []*R) {
		window.Edits.Add(edit)
		for _, row := range rows {
			add(row)
		}
	})
	return window
}

// The splices that lead from the rows held to the ones now, each with the rows
// it adds. A row with its version unchanged is the row held, whatever its text.
// A row that moved is taken out and put in once.
func sidecarListEdits[R any](held []*R, now []*R, tell func(edit *SidecarListEdit, rows []*R)) {
	same := func(a *R, b *R) bool {
		return a == b || *sidecarRowVersion(a) == *sidecarRowVersion(b) && sidecarRowKey(a) == sidecarRowKey(b)
	}
	heldEnd := len(held)
	nowEnd := len(now)
	for 0 < heldEnd && 0 < nowEnd && same(held[heldEnd-1], now[nowEnd-1]) {
		heldEnd -= 1
		nowEnd -= 1
	}
	i := 0
	j := 0
	// the splice being made: now[start:j] in place of removed rows
	start := 0
	removed := 0
	flush := func() {
		if 0 < removed || start < j {
			tell(&SidecarListEdit{Start: start, Removed: removed, Added: j - start}, now[start:j])
		}
		removed = 0
	}
	for i < heldEnd || j < nowEnd {
		switch {
		case i == heldEnd:
			j += 1
		case j == nowEnd:
			i += 1
			removed += 1
		case same(held[i], now[j]):
			flush()
			i += 1
			j += 1
			start = j
		default:
			heldKey := sidecarRowKey(held[i])
			nowKey := sidecarRowKey(now[j])
			// how far on each is in the other: the nearer one is where the two go on
			// in step
			nowAhead := sidecarRowIndex(now[j:nowEnd], heldKey)
			heldAhead := sidecarRowIndex(held[i:heldEnd], nowKey)
			switch {
			case heldKey == nowKey || nowAhead < 0 && heldAhead < 0:
				i += 1
				removed += 1
				j += 1
			case heldAhead < 0 || 0 <= nowAhead && nowAhead < heldAhead:
				j += 1
			default:
				i += 1
				removed += 1
			}
		}
	}
	flush()
}
