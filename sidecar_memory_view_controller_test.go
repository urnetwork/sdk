//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// A member's memory that a test holds, changes and breaks. Safe for concurrent
// use.
type sidecarTestMemory struct {
	lock     sync.Mutex
	version  int
	disabled bool
	noVault  bool
	// the oldest first, each value never changed in place
	rows      []*SidecarMemoryRow
	readCount int
	editCount int
	readErr   error
	// an edit fails before it is made, or after
	editErr   error
	answerErr error
	delay     time.Duration
	// runs before an edit is made, as another device would
	beforeEdit func()
	// the core asked for the browser's key for each edit
	asks bool
}

func newSidecarTestMemory(rowCount int) *sidecarTestMemory {
	self := &sidecarTestMemory{version: 1}
	kinds := []string{SidecarMemoryPreference, SidecarMemorySuccess, SidecarMemoryRepair}
	for i := range rowCount {
		row := &SidecarMemoryRow{
			Key:        fmt.Sprintf("entry-%06d", i),
			Kind:       kinds[i%len(kinds)],
			Text:       fmt.Sprintf("what is remembered %d", i),
			Why:        "why",
			How:        "how",
			Untrusted:  true,
			RunId:      fmt.Sprintf("run-%06d", i),
			MessageId:  "message",
			TimeMillis: int64(1000 * (i + 1)),
		}
		if row.Kind == SidecarMemoryPreference {
			row.CanChange = true
			row.TextByteLimit = 100
		}
		self.rows = append(self.rows, row)
	}
	return self
}

func (self *sidecarTestMemory) set(change func(memory *sidecarTestMemory)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *sidecarTestMemory) revisionWithLock() string {
	return fmt.Sprintf("vault.%d", self.version)
}

func (self *sidecarTestMemory) answerWithLock() *sidecarMemoryAnswer {
	return &sidecarMemoryAnswer{revision: self.revisionWithLock(), enabled: !self.disabled, noVault: self.noVault, rows: self.rows}
}

func (self *sidecarTestMemory) read(ctx context.Context) (*sidecarMemoryAnswer, error) {
	var answer *sidecarMemoryAnswer
	var delay time.Duration
	var err error
	self.set(func(*sidecarTestMemory) {
		self.readCount += 1
		answer, delay, err = self.answerWithLock(), self.delay, self.readErr
	})
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	if err != nil {
		return nil, err
	}
	return answer, nil
}

// Another device's change.
func (self *sidecarTestMemory) replaceWithLock(key string, row *SidecarMemoryRow) {
	self.version += 1
	i := sidecarRowIndex(self.rows, key)
	switch {
	case i < 0:
		self.rows = append(slices.Clone(self.rows), row)
	case row == nil:
		self.rows = slices.Delete(slices.Clone(self.rows), i, i+1)
	default:
		self.rows = slices.Clone(self.rows)
		self.rows[i] = row
	}
}

func (self *sidecarTestMemory) edit(ctx context.Context, edit *sidecarMemoryEdit) (*sidecarMemoryAnswer, error) {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.editCount += 1
	edit.asked = self.asks
	if self.beforeEdit != nil {
		self.beforeEdit()
		self.beforeEdit = nil
	}
	if self.editErr != nil {
		return nil, self.editErr
	}
	if edit.revision != self.revisionWithLock() {
		return nil, errors.New("not at this revision")
	}
	switch {
	case edit.enabled != nil:
		self.version += 1
		self.disabled = !*edit.enabled
	case edit.eraseAll:
		self.version += 1
		self.rows = nil
	case edit.eraseKey != "":
		self.replaceWithLock(edit.eraseKey, nil)
	default:
		row := *self.rows[sidecarRowIndex(self.rows, edit.changeKey)]
		row.Text = edit.text
		self.replaceWithLock(edit.changeKey, &row)
	}
	if self.answerErr != nil {
		return nil, self.answerErr
	}
	return self.answerWithLock(), nil
}

// The memory page with an app that follows it.
type sidecarTestMemoryPage struct {
	*SidecarMemoryViewController
	t      *testing.T
	member *sidecarTestMember
	memory *sidecarTestMemory
	app    *sidecarTestApp[SidecarMemorySnapshot]
	holder sidecarTestHolder[SidecarMemoryRow]
}

func newSidecarTestMemoryPage(t *testing.T, ownerCtx context.Context, memory *sidecarTestMemory) *sidecarTestMemoryPage {
	member := &sidecarTestMember{}
	self := &sidecarTestMemoryPage{
		SidecarMemoryViewController: newSidecarMemoryViewController(ownerCtx, member, memory, defaultSidecarViewSettings(), defaultSidecarListSettings()),
		t:                           t,
		member:                      member,
		memory:                      memory,
	}
	self.app = &sidecarTestApp[SidecarMemorySnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarMemorySnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarMemorySnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(self)
	return self
}

func (self *sidecarTestMemoryPage) MemoryChanged() {
	self.app.changed()
}

// The page as the app has it once all is quiet.
func (self *sidecarTestMemoryPage) settle() *SidecarMemorySnapshot {
	self.t.Helper()
	sidecarViewSettle()
	last, _ := self.app.lastSnapshot()
	return last
}

func (self *sidecarTestMemoryPage) keys() []string {
	keys := []string{}
	for _, row := range self.holder.rows {
		keys = append(keys, row.Key)
	}
	return keys
}

// Fails unless the last act came out as given: "" for done.
func (self *sidecarTestMemoryPage) checkOutcome(act string, reason string) {
	self.t.Helper()
	snapshot := self.settle()
	if reason == "" {
		act = ""
	}
	if snapshot.Act != "" || !snapshot.CanAct || snapshot.FailedAct != act || snapshot.FailedReason != reason {
		self.t.Fatalf("act %q failed %q for %q, want %q for %q",
			snapshot.Act, snapshot.FailedAct, snapshot.FailedReason, act, reason)
	}
}

func TestSidecarMemoryShowsTheNewestFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestMemoryPage(t, ownerCtx, newSidecarTestMemory(120))
		if snapshot := page.GetSnapshot(); snapshot.Read.State != SidecarReadLoading || snapshot.CanAct || snapshot.NoMatch {
			t.Fatalf("before the first read: %+v", *snapshot)
		}
		page.Start()
		snapshot := page.settle()
		if snapshot.Read.State != SidecarReadContent || !snapshot.Enabled || !snapshot.CanAct ||
			snapshot.PreferenceCount != 40 || snapshot.SuccessCount != 40 || snapshot.RepairCount != 40 {
			t.Fatalf("%+v", *snapshot)
		}
		if keys := page.keys(); len(keys) != 50 || keys[0] != "entry-000119" || keys[49] != "entry-000070" ||
			snapshot.List.TotalCount != 120 || !snapshot.List.HasOlder {
			t.Fatalf("%d rows from %s, %+v", len(keys), keys[0], *snapshot.List)
		}
		page.LoadOlder()
		page.settle()
		page.LoadOlder()
		snapshot = page.settle()
		if keys := page.keys(); len(keys) != 120 || keys[119] != "entry-000000" || snapshot.List.HasOlder {
			t.Fatalf("%d rows, %+v", len(keys), *snapshot.List)
		}
		if page.memory.readCount != 1 {
			t.Fatalf("%d reads of the memory for three pages", page.memory.readCount)
		}
		page.app.checkGiven()
		page.Close()
	})
}

// Rows are limited to a kind and a text, whatever its case, and only the last
// text typed counts.
func TestSidecarMemorySearches(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(90)
		memory.rows[7].Why = "It Builds Faster"
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		page.settle()
		for _, text := range []string{"b", "bu", "buil", "builds F"} {
			page.Search("", text)
		}
		if snapshot := page.settle(); !slices.Equal(page.keys(), []string{"entry-000007"}) || snapshot.Query != "builds F" ||
			snapshot.PreferenceCount != 30 || snapshot.List.TotalCount != 1 {
			t.Fatalf("%v, %+v", page.keys(), *snapshot)
		}
		page.Search(SidecarMemoryRepair, "")
		page.settle()
		if rows := page.holder.rows; len(rows) != 30 || slices.ContainsFunc(rows, func(row *SidecarMemoryRow) bool {
			return row.Kind != SidecarMemoryRepair
		}) {
			t.Fatalf("%v", page.keys())
		}
		page.Search("", "no such words")
		if snapshot := page.settle(); !snapshot.NoMatch || snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("%+v %+v", *snapshot, *snapshot.Read)
		}
		page.Search("", "")
		if snapshot := page.settle(); snapshot.NoMatch || len(page.keys()) != 50 {
			t.Fatalf("%d rows, %+v", len(page.keys()), *snapshot)
		}
		if memory.readCount != 1 {
			t.Fatalf("%d reads of the memory to search it", memory.readCount)
		}
		page.Close()
	})
}

// Erase erases the row that was shown, whatever else changed, and no other
// content of it.
func TestSidecarMemoryErasesWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(10)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		page.settle()
		shown := page.holder.rows[0]

		page.Erase(shown.Key, shown.Version+1)
		page.checkOutcome(SidecarMemoryActErase, SidecarMemoryChanged)
		page.Erase("no such row", 1)
		page.checkOutcome(SidecarMemoryActErase, SidecarMemoryChanged)
		if memory.editCount != 0 {
			t.Fatal("a row that was not shown was sent to be erased")
		}

		// a run remembered something else in between
		memory.beforeEdit = func() {
			memory.replaceWithLock("entry-000010", &SidecarMemoryRow{Key: "entry-000010", Kind: SidecarMemorySuccess, Text: "new", TimeMillis: 20000})
		}
		page.Erase(shown.Key, shown.Version)
		page.checkOutcome(SidecarMemoryActErase, "")
		if keys := page.keys(); len(keys) != 10 || keys[0] != "entry-000010" || slices.Contains(keys, shown.Key) {
			t.Fatalf("%v", keys)
		}

		// another device changed the row itself
		shown = page.holder.rows[1]
		memory.beforeEdit = func() {
			row := *shown
			row.Text = "other words"
			memory.replaceWithLock(shown.Key, &row)
		}
		page.Erase(shown.Key, shown.Version)
		page.checkOutcome(SidecarMemoryActErase, SidecarMemoryChanged)
		if row := page.holder.rows[1]; row.Key != shown.Key || row.Text != "other words" {
			t.Fatalf("%+v", *row)
		}

		// it was erased and the answer lost
		memory.set(func(memory *sidecarTestMemory) { memory.answerErr = errors.New("lost") })
		shown = page.holder.rows[1]
		page.Erase(shown.Key, shown.Version)
		page.checkOutcome(SidecarMemoryActErase, "")
		if keys := page.keys(); slices.Contains(keys, shown.Key) {
			t.Fatalf("%v", keys)
		}
		page.app.checkGiven()
		page.Close()
	})
}

// Erase all stops at what the person has not seen.
func TestSidecarMemoryErasesAllThatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(300)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		revision := page.settle().Revision
		memory.beforeEdit = func() {
			memory.replaceWithLock("entry-000300", &SidecarMemoryRow{Key: "entry-000300", Kind: SidecarMemorySuccess, Text: "new", TimeMillis: 400000})
		}
		page.EraseAll(revision)
		page.checkOutcome(SidecarMemoryActEraseAll, SidecarMemoryChanged)
		if keys := page.keys(); keys[0] != "entry-000300" {
			t.Fatalf("what stopped it is not shown: %v", keys[0])
		}
		page.EraseAll(revision)
		page.checkOutcome(SidecarMemoryActEraseAll, SidecarMemoryChanged)
		if memory.editCount != 1 || len(memory.rows) != 301 {
			t.Fatalf("%d edits, %d rows", memory.editCount, len(memory.rows))
		}
		page.EraseAll(page.settle().Revision)
		page.checkOutcome(SidecarMemoryActEraseAll, "")
		if snapshot := page.settle(); len(page.keys()) != 0 || snapshot.Read.State != SidecarReadEmpty || snapshot.NoMatch || snapshot.SuccessCount != 0 {
			t.Fatalf("%d rows, %+v", len(page.keys()), *snapshot)
		}
		page.Close()
	})
}

func TestSidecarMemoryChangesAPreference(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(3)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		page.settle()
		repair, success, preference := page.holder.rows[0], page.holder.rows[1], page.holder.rows[2]
		for _, text := range []string{"  ", strings.Repeat("x", 101)} {
			page.ChangePreference(preference.Key, preference.Version, text)
			page.checkOutcome(SidecarMemoryActChange, SidecarMemoryTextInvalid)
		}
		for _, row := range []*SidecarMemoryRow{repair, success} {
			page.ChangePreference(row.Key, row.Version, "text")
			page.checkOutcome(SidecarMemoryActChange, SidecarMemoryChanged)
		}
		if memory.editCount != 0 {
			t.Fatal("a change that is not allowed was sent")
		}
		crossed := page.holder.addedRowCount
		page.ChangePreference(preference.Key, preference.Version, " Short\u202e answers\x00 ")
		page.checkOutcome(SidecarMemoryActChange, "")
		if row := page.holder.rows[2]; row.Text != "Short answers" || row.Version <= preference.Version || page.holder.addedRowCount != crossed+1 {
			t.Fatalf("%+v, %d rows crossed", *row, page.holder.addedRowCount-crossed)
		}
		page.Close()
	})
}

// The switch moves at once and goes back when it failed. One act runs at a time.
func TestSidecarMemorySwitch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(3)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		page.settle()
		memory.set(func(memory *sidecarTestMemory) { memory.delay = time.Second })
		page.SetEnabled(false)
		page.Erase(page.holder.rows[0].Key, page.holder.rows[0].Version)
		synctest.Wait()
		if snapshot := page.GetSnapshot(); snapshot.Enabled || snapshot.Act != SidecarMemoryActSetEnabled || snapshot.CanAct {
			t.Fatalf("while it is written: %+v", *snapshot)
		}
		page.checkOutcome(SidecarMemoryActSetEnabled, "")
		if snapshot := page.settle(); snapshot.Enabled || memory.editCount != 1 || len(page.keys()) != 3 {
			t.Fatalf("%d edits, %+v", memory.editCount, *snapshot)
		}
		memory.set(func(memory *sidecarTestMemory) { memory.editErr = errors.New("no") })
		page.SetEnabled(true)
		synctest.Wait()
		if snapshot := page.GetSnapshot(); !snapshot.Enabled {
			t.Fatal("the switch did not move at once")
		}
		page.checkOutcome(SidecarMemoryActSetEnabled, SidecarMemoryFailed)
		if snapshot := page.settle(); snapshot.Enabled {
			t.Fatal("the switch did not go back")
		}
		// a write the person asked for is made though they leave
		memory.set(func(memory *sidecarTestMemory) { memory.editErr = nil })
		page.SetEnabled(true)
		page.Close()
		sidecarViewSettle()
		if memory.disabled {
			t.Fatal("the switch was not written")
		}
	})
}

// An act that failed ends and says so in one step, so that no app sees it end as one
// that was made.
func TestSidecarMemoryEndsAFailedActInOneStep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestMemoryPage(t, ownerCtx, newSidecarTestMemory(3))
		page.Start()
		page.settle()
		// how many states an act's end makes
		ends := func(err error) int64 {
			t.Helper()
			act := &sidecarMemoryAct{id: SidecarMemoryActChange, key: "entry-000000"}
			stateCount := int64(0)
			page.do(func() {
				page.change(func(state *sidecarMemoryState) {
					state.act, state.actKey = act.id, act.key
					state.failedAct, state.failedKey, state.failedReason = "", "", ""
				})
				before := page.GetSnapshot().Version
				page.made(act, nil, err)
				stateCount = page.GetSnapshot().Version - before
			})
			page.settle()
			return stateCount
		}
		made := ends(nil)
		page.checkOutcome(SidecarMemoryActChange, "")
		failed := ends(errors.New("no"))
		page.checkOutcome(SidecarMemoryActChange, SidecarMemoryFailed)
		if snapshot := page.settle(); made != failed || snapshot.FailedKey != "entry-000000" {
			t.Fatalf("a failed act ends in %d states and one that was made in %d, %+v", failed, made, *snapshot)
		}
	})
}

// One press asks for the browser's key at most once: an act that lost to another
// device's change after it, or that the person didn't confirm, isn't made again.
func TestSidecarMemoryAsksForTheKeyOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(3)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		page.settle()
		meanwhile := func(memory *sidecarTestMemory) {
			memory.asks = true
			memory.beforeEdit = func() { memory.replaceWithLock("entry-000002", nil) }
		}
		memory.set(meanwhile)
		shown := page.holder.rows[2]
		page.ChangePreference(shown.Key, shown.Version, "another")
		page.checkOutcome(SidecarMemoryActChange, SidecarMemoryChanged)
		page.ChangePreference(shown.Key, page.holder.rows[1].Version, "another")
		page.checkOutcome(SidecarMemoryActChange, "")
		if memory.editCount != 2 {
			t.Fatalf("%d edits", memory.editCount)
		}
		for err, reason := range map[error]string{
			fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner): SidecarSaveNoKey,
			fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, context.Canceled):           SidecarSaveNotConfirmed,
		} {
			editCount := memory.editCount
			memory.set(func(memory *sidecarTestMemory) {
				memory.editErr = err
				memory.beforeEdit = func() { memory.version += 1 }
			})
			page.SetEnabled(false)
			page.checkOutcome(SidecarMemoryActSetEnabled, reason)
			if snapshot := page.settle(); !snapshot.Enabled || memory.editCount != editCount+1 {
				t.Fatalf("%d edits, %+v", memory.editCount-editCount, *snapshot)
			}
		}
	})
}

// The page tells apart a memory that is not here, one out of reach, and one with
// nothing in it.
func TestSidecarMemoryShowsWhyThereIsNone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(0)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		check := func(err error, state string, stale string) {
			t.Helper()
			memory.set(func(memory *sidecarTestMemory) { memory.readErr = err })
			page.Refresh()
			if snapshot := page.settle(); snapshot.Read.State != state || snapshot.Read.Stale != stale ||
				snapshot.CanAct != (state == SidecarReadEmpty && stale != SidecarStaleOffline) {
				t.Fatalf("%v: %+v, can act %t", err, *snapshot.Read, snapshot.CanAct)
			}
		}
		page.Start()
		check(errSidecarRemoteOffline, SidecarReadFailed, SidecarStaleOffline)
		check(errors.New("no"), SidecarReadFailed, SidecarStaleNone)
		check(nil, SidecarReadEmpty, SidecarStaleNone)
		check(errSidecarRemoteOffline, SidecarReadEmpty, SidecarStaleOffline)
		check(&sidecarReadError{state: SidecarReadUnavailable}, SidecarReadUnavailable, SidecarStaleNone)
		// a new person's vault isn't made yet: nothing to see, and nothing to change
		memory.set(func(memory *sidecarTestMemory) { memory.noVault, memory.readErr = true, nil })
		page.Refresh()
		if snapshot := page.settle(); snapshot.Read.State != SidecarReadEmpty || !snapshot.Enabled || snapshot.CanAct || !snapshot.NoVault {
			t.Fatalf("before the vault: %+v, can act %t", *snapshot.Read, snapshot.CanAct)
		}
		page.SetEnabled(false)
		if snapshot := page.settle(); snapshot.Act != "" || memory.editCount != 0 {
			t.Fatalf("%q was sent before the vault", snapshot.Act)
		}
		page.Close()
	})
}

// A read that began before an edit and ends after it does not bring back what the
// edit took away.
func TestSidecarMemoryEditOutlastsAnOlderRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(3)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		row := page.settle().Rows.Get(0)
		memory.set(func(memory *sidecarTestMemory) { memory.delay = 2 * time.Second })
		page.Refresh()
		synctest.Wait()
		memory.set(func(memory *sidecarTestMemory) { memory.delay = time.Second })
		page.Erase(row.Key, row.Version)
		page.settle()
		if memory.editCount != 1 || len(page.holder.rows) != 2 || slices.Contains(page.keys(), row.Key) {
			t.Fatalf("%d edits, shown %v", memory.editCount, page.keys())
		}
		page.Close()
	})
}

// An edit that ends once the page is hidden is shown at the next Start. Until
// then nothing more is read, and the memory is not held.
func TestSidecarMemoryEditEndsWhileHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(300)
		memory.delay = time.Second
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		shown := page.settle()
		reads := memory.readCount
		row := shown.Rows.Get(0)
		page.Erase(row.Key, row.Version)
		page.Stop()
		page.settle()
		if memory.editCount != 1 || memory.readCount != reads || page.pages.answer != nil {
			t.Fatalf("%d edits, %d reads and %v held while hidden", memory.editCount, memory.readCount-reads, page.pages.answer != nil)
		}
		if act := page.GetSnapshot().Act; act != "" {
			t.Fatalf("%s goes on", act)
		}
		page.Start()
		now := page.settle()
		if memory.readCount != reads+1 || now.SuccessCount+now.PreferenceCount+now.RepairCount != 299 || page.pages.answer == nil {
			t.Fatalf("%d reads after the next start, %+v", memory.readCount-reads, *now)
		}
		page.Close()
	})
}

// Once another member is signed in, the page shows none of it and changes none
// of it, and the memory that was read is let go of.
func TestSidecarMemoryEndsWithItsMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		memory := newSidecarTestMemory(300)
		page := newSidecarTestMemoryPage(t, ownerCtx, memory)
		page.Start()
		shown := page.settle()
		reads := memory.readCount
		page.member.gone.Store(true)
		snapshot := page.GetSnapshotSince(shown.Version)
		if snapshot.Read.State != SidecarReadNotAllowed || snapshot.List.Count != 0 || snapshot.Rows.Len() != 0 ||
			snapshot.Revision != "" || snapshot.PreferenceCount != 0 || snapshot.CanAct {
			t.Fatalf("%+v %+v", *snapshot, *snapshot.List)
		}
		page.Erase("entry-000299", 1)
		page.EraseAll(shown.Revision)
		page.SetEnabled(false)
		page.Refresh()
		page.settle()
		if memory.editCount != 0 || memory.readCount != reads || page.pages.answer != nil {
			t.Fatalf("%d edits and %d reads for a member who left", memory.editCount, memory.readCount-reads)
		}
		page.Close()
	})
}
