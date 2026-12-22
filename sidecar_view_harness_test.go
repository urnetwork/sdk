//go:build !ios_extension

package sdk

// sidecar_view_harness_test.go -- what the tests of the sidecar view
// controllers share: a source that counts, an app that follows, and the
// measures of a controller's cost. Counts are asserted, since they do not
// depend on the machine's load. Time is only reported, by benchmarks.
//
// A test runs in a bubble (sidecarViewTest): its clock is not the machine's, so
// a source's delay and the listener's pace cost nothing and are exact, and a
// goroutine left behind fails it.

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"weak"
)

// Runs a test in a bubble with a ctx that is the owner's, a Sidecar's, and ends
// as the test does. What the test opened must have ended by then: a goroutine
// that is still there fails the test.
func sidecarViewTest(t *testing.T, test func(t *testing.T, ownerCtx context.Context)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ownerCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		test(t, ownerCtx)
	})
}

// Waits until the view has nothing left to do or to tell, with every delay and
// pace of up to a minute run out.
func sidecarViewSettle() {
	time.Sleep(time.Minute)
	synctest.Wait()
}

// A list source that is as large as a test says, holds none of its rows, and
// counts what is asked of it. Safe for concurrent use.
type sidecarCountingSource[R any] struct {
	// the row at a place, 0 the oldest, as a new value each time
	rowAt func(i int) *R
	// the place of a row
	placeOf func(row *R) int
	// what a row weighs, as it would come over a wire or from a disk; nil for a
	// test that does not count bytes
	byteCountOf func(row *R) int

	lock     sync.Mutex
	rowCount int
	delay    time.Duration
	err      error
	// what was asked
	readCount     int
	readRowCount  int
	readByteCount int
	givenRows     []weak.Pointer[R]
}

func (self *sidecarCountingSource[R]) set(change func(source *sidecarCountingSource[R])) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

// The reads, rows and bytes asked for so far.
func (self *sidecarCountingSource[R]) counts() (readCount int, rowCount int, byteCount int) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.readCount, self.readRowCount, self.readByteCount
}

// How many of the rows given are still held by something.
func (self *sidecarCountingSource[R]) heldRowCount() int {
	runtime.GC()
	runtime.GC()
	self.lock.Lock()
	defer self.lock.Unlock()
	held := 0
	for _, row := range self.givenRows {
		if row.Value() != nil {
			held += 1
		}
	}
	return held
}

func (self *sidecarCountingSource[R]) readPage(ctx context.Context, request *sidecarPageRequest[R]) (*sidecarPage[R], error) {
	delay, err := func() (time.Duration, error) {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.readCount += 1
		return self.delay, self.err
	}()
	if 0 < delay {
		if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
			return nil, waitErr
		}
	}
	if err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	step := 1
	place := 0
	if request.older {
		step = -1
		place = self.rowCount - 1
	}
	if request.from != nil {
		place = self.placeOf(request.from)
		if !request.inclusive {
			place += step
		}
	}
	page := &sidecarPage[R]{totalCount: self.rowCount}
	for 0 <= place && place < self.rowCount && len(page.rows) < request.rowCount {
		row := self.rowAt(place)
		page.rows = append(page.rows, row)
		self.readRowCount += 1
		if self.byteCountOf != nil {
			self.readByteCount += self.byteCountOf(row)
		}
		self.givenRows = append(self.givenRows, weak.Make(row))
		place += step
	}
	page.more = 0 <= place && place < self.rowCount
	return page, nil
}

// The rows and texts an app holds for a windowed list, kept as VC-BASE.md says
// a holder does: this is the whole of it, on every platform.
type sidecarTestHolder[R any] struct {
	rows  []*R
	texts map[string]string
	// what crossed
	resetCount    int
	addedRowCount int
	textByteCount int
}

func (self *sidecarTestHolder[R]) apply(t *testing.T, window *SidecarListWindow, rows []*R, texts *SidecarTextEditList) {
	t.Helper()
	if window.Reset {
		self.rows = nil
		self.texts = nil
		self.resetCount += 1
	}
	next := 0
	for _, edit := range window.Edits.getAll() {
		if edit.Start < 0 || len(self.rows) < edit.Start+edit.Removed || len(rows) < next+edit.Added {
			t.Fatalf("the splice %+v does not fit %d rows held and %d added", *edit, len(self.rows), len(rows)-next)
		}
		self.rows = slices.Replace(self.rows, edit.Start, edit.Start+edit.Removed, rows[next:next+edit.Added]...)
		next += edit.Added
	}
	if next != len(rows) {
		t.Fatalf("the splices took %d of %d rows", next, len(rows))
	}
	self.addedRowCount += len(rows)
	if len(self.rows) != window.Count {
		t.Fatalf("the app holds %d rows and the window has %d", len(self.rows), window.Count)
	}
	if texts == nil {
		return
	}
	if self.texts == nil {
		self.texts = map[string]string{}
	}
	for _, edit := range texts.getAll() {
		switch {
		case edit.Drop:
			delete(self.texts, edit.Key)
		case edit.Append:
			self.texts[edit.Key] += edit.Text
		default:
			self.texts[edit.Key] = edit.Text
		}
		self.textByteCount += len(edit.Text)
	}
}

// An app that follows a controller as VC-BASE.md says: its listener is changed,
// and at each call it reads the snapshot since the version it holds. P is the
// controller's snapshot type. Safe for concurrent use.
type sidecarTestApp[P any] struct {
	t *testing.T
	// the controller's GetSnapshotSince
	since     func(version int64) *P
	versionOf func(snapshot *P) int64
	// takes each snapshot, in order; nil for nothing
	apply func(snapshot *P)
	// remember no snapshot, for a measure of the controller alone
	keepNone bool

	lock          sync.Mutex
	callCount     int
	version       int64
	last          *P
	lastByteCount int
	// each snapshot with what it was as it came, to see that none is written to
	given []sidecarTestGiven[P]
}

type sidecarTestGiven[P any] struct {
	snapshot *P
	content  string
}

// The listener's one method.
func (self *sidecarTestApp[P]) changed() {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.callCount += 1
	self.readWithLock()
}

// Reads the snapshot without being told, as an app does when it opens.
func (self *sidecarTestApp[P]) read() *P {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.readWithLock()
}

func (self *sidecarTestApp[P]) readWithLock() *P {
	snapshot := self.since(self.version)
	version := self.versionOf(snapshot)
	if version < self.version || version <= 0 {
		self.t.Errorf("version %d came after %d", version, self.version)
	}
	self.version = version
	if self.apply != nil {
		self.apply(snapshot)
	}
	if !self.keepNone {
		content := sidecarTestJson(self.t, snapshot)
		self.last = snapshot
		self.lastByteCount = len(content)
		self.given = append(self.given, sidecarTestGiven[P]{snapshot: snapshot, content: content})
	}
	return snapshot
}

// The calls of the listener so far.
func (self *sidecarTestApp[P]) calls() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.callCount
}

// The last snapshot read, and its size as json, which is how it crosses the C
// ABI and to a page.
func (self *sidecarTestApp[P]) lastSnapshot() (*P, int) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.last, self.lastByteCount
}

// Fails if a snapshot has changed since it was given.
func (self *sidecarTestApp[P]) checkGiven() {
	self.t.Helper()
	self.lock.Lock()
	defer self.lock.Unlock()
	for _, given := range self.given {
		if content := sidecarTestJson(self.t, given.snapshot); content != given.content {
			self.t.Fatalf("a snapshot was written to after it was given:\nwas %s\nis  %s", given.content, content)
		}
	}
}

func sidecarTestJson(t *testing.T, value any) string {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// What one update costs in allocations and in bytes allocated, from the
// source's call to the snapshot the app has read.
type sidecarUpdateCost struct {
	allocCount float64
	byteCount  float64
}

// Measures update, which makes the i-th change and returns once the app has it.
// The least of a few rounds counts, so another test's goroutines do not.
func measureSidecarUpdate(t *testing.T, update func(i int)) sidecarUpdateCost {
	t.Helper()
	const roundCount = 5
	const updateCount = 40
	i := 0
	round := func() sidecarUpdateCost {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range updateCount {
			update(i)
			i += 1
		}
		runtime.ReadMemStats(&after)
		return sidecarUpdateCost{
			allocCount: float64(after.Mallocs-before.Mallocs) / updateCount,
			byteCount:  float64(after.TotalAlloc-before.TotalAlloc) / updateCount,
		}
	}
	// the first round grows what is kept
	round()
	least := round()
	for range roundCount - 1 {
		cost := round()
		least.allocCount = min(least.allocCount, cost.allocCount)
		least.byteCount = min(least.byteCount, cost.byteCount)
	}
	return least
}

// Fails when an update costs more with much behind it than with little: small
// and large are the same update at two sizes. A tenth and a little more is let
// through, for the runtime's own maps and stacks.
func checkSidecarUpdateCost(t *testing.T, what string, small sidecarUpdateCost, large sidecarUpdateCost) {
	t.Helper()
	t.Logf("%s: %.1f allocations and %.0f B at the small size, %.1f and %.0f B at the large one",
		what, small.allocCount, small.byteCount, large.allocCount, large.byteCount)
	if small.allocCount*1.1+2 < large.allocCount {
		t.Errorf("%s: %.1f allocations grew to %.1f with the size", what, small.allocCount, large.allocCount)
	}
	if small.byteCount*1.1+256 < large.byteCount {
		t.Errorf("%s: %.0f bytes grew to %.0f with the size", what, small.byteCount, large.byteCount)
	}
}
