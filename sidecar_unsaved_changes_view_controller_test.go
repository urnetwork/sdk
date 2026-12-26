//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The changes that weren't saved, over a source a test answers for: what a row says and offers, one act at a time on a
// row that has it, and what is said once after.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Safe for concurrent use.
type testUnsavedChangesSource struct {
	stateLock sync.Mutex
	reading   sidecarUnsavedChangesReading
	readErr   error
	end       *sidecarUnsavedChangeEnd
	actErr    error
	// the acts that reached it
	acts    []string
	changed func()
	closed  bool
}

func (self *testUnsavedChangesSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testUnsavedChangesSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
}

func (self *testUnsavedChangesSource) tell() {
	self.stateLock.Lock()
	changed := self.changed
	self.stateLock.Unlock()
	changed()
}

func (self *testUnsavedChangesSource) close() {
	self.set(func() { self.closed = true })
}

func (self *testUnsavedChangesSource) read(ctx context.Context) (*sidecarUnsavedChangesReading, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	reading := self.reading
	reading.rows = slices.Clone(reading.rows)
	return &reading, self.readErr
}

func (self *testUnsavedChangesSource) act(ctx context.Context, act string, changeId string, decides bool) (*sidecarUnsavedChangeEnd, error) {
	if err := sidecarViewWait(ctx, 10*time.Second); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acts = append(self.acts, act)
	if self.actErr != nil {
		return nil, self.actErr
	}
	if decides {
		self.reading.rows = slices.DeleteFunc(self.reading.rows, func(row *SidecarUnsavedChangeRow) bool { return row.ChangeId == changeId })
	}
	return self.end, nil
}

func (self *testUnsavedChangesSource) save(ctx context.Context, changeId string, directory string) (*sidecarUnsavedChangeEnd, error) {
	return self.act(ctx, "save "+changeId+" "+directory, changeId, false)
}

func (self *testUnsavedChangesSource) retry(ctx context.Context, changeId string) (*sidecarUnsavedChangeEnd, error) {
	return self.act(ctx, "retry "+changeId, changeId, true)
}

func (self *testUnsavedChangesSource) discard(ctx context.Context, changeId string) error {
	_, err := self.act(ctx, "discard "+changeId, changeId, true)
	return err
}

func testUnsavedRows(view *SidecarUnsavedChangesViewController) []SidecarUnsavedChangeRow {
	rows := []SidecarUnsavedChangeRow{}
	for _, row := range view.GetSnapshot().Rows.getAll() {
		rows = append(rows, *row)
	}
	return rows
}

// What the core says of each change, as a row says it.
func TestSidecarUnsavedChangesRows(t *testing.T) {
	made := time.UnixMilli(1766750000000)
	agentId := sidecar.NewId()
	kept := []*sidecar.EvsQueueKept{
		{
			QueueId: sidecar.NewId(), Kind: sidecar.EvsQueueKeptFile, Reason: sidecar.EvsQueueReasonNewer, Path: "docs/Not\u202ees.md", ByteCount: 100,
			AgentId: &agentId, MadeTime: made, CanSave: true, CanRetry: true, RetryBeside: true,
		},
		{QueueId: sidecar.NewId(), Kind: sidecar.EvsQueueKeptFile, Reason: sidecar.EvsQueueReasonAccess, Path: "cases/7.md", ByteCount: 5, MadeTime: made, SaveRecorded: true, CanRetry: true},
		{QueueId: sidecar.NewId(), Kind: sidecar.EvsQueueKeptDeposit, Reason: sidecar.EvsQueueReasonUncertain, ByteCount: 5, MadeTime: made, CanSave: true, CanRetry: true},
		{QueueId: sidecar.NewId(), Kind: sidecar.EvsQueueKeptFile, Reason: sidecar.EvsQueueReasonContent, Path: "a", MadeTime: made},
	}
	status := &SidecarStorageStatus{Mode: SidecarStorageStoreNetwork, Holder: "nas", QueuedCount: 2, QueueWaitsId: SidecarStorageWaitsFull, HolderReachable: true}
	reading := sidecarUnsavedReadingOf(kept, status, 50)
	if reading.waitingCount != 2 || reading.holderName != "nas" || reading.waitsId != SidecarStorageWaitsFull {
		t.Errorf("what waits: %+v", reading)
	}
	for index, want := range []SidecarUnsavedChangeRow{
		{
			KindId: SidecarUnsavedFile, Name: sidecarShownText("Not\u202ees.md"), Path: sidecarShownText("docs/Not\u202ees.md"), ByteCount: 100, ByAgent: true,
			ReasonId: SidecarUnsavedNewerVersion, NoCopyId: SidecarUnsavedNoCopyTooLarge, CanRetry: true, RetryBeside: true,
		},
		{KindId: SidecarUnsavedFile, Name: "7.md", Path: "cases/7.md", ByteCount: 5, ReasonId: SidecarUnsavedNoAccess, NoCopyId: SidecarUnsavedNoCopyRecorded, CanRetry: true},
		{KindId: SidecarUnsavedDeposit, ByteCount: 5, ReasonId: SidecarUnsavedUncertain, CanSave: true, CanRetry: true, MayArriveTwice: true},
		{KindId: SidecarUnsavedFile, Name: "a", Path: "a", ReasonId: SidecarUnsavedContentLost},
	} {
		want.ChangeId, want.WrittenAtMillis = kept[index].QueueId.String(), made.UnixMilli()
		if row := *reading.rows[index]; row != want {
			t.Errorf("row %d: %+v, want %+v", index, row, want)
		}
	}
	if row := sidecarUnsavedReadingOf(kept[:1], nil, 0).rows[0]; !row.CanSave || row.NoCopyId != "" {
		t.Errorf("a copy where any size can be handed over: %+v", row)
	}
}

func TestSidecarUnsavedChangesActs(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		note := SidecarUnsavedChangeRow{ChangeId: "note", KindId: SidecarUnsavedFile, Name: "Notes.md", Path: "docs/Notes.md", ReasonId: SidecarUnsavedNewerVersion, CanSave: true, CanRetry: true, RetryBeside: true}
		lost := SidecarUnsavedChangeRow{ChangeId: "lost", KindId: SidecarUnsavedMail, ReasonId: SidecarUnsavedContentLost}
		source := &testUnsavedChangesSource{reading: sidecarUnsavedChangesReading{waitingCount: 1, rows: []*SidecarUnsavedChangeRow{&note, &lost}}}
		view := newSidecarUnsavedChangesViewController(ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		connect.AssertEqual(t, view.GetSnapshot().Read.State, SidecarReadLoading)
		view.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().Read.State, SidecarReadContent)
		connect.AssertEqual(t, view.GetSnapshot().WaitingCount, int64(1))
		connect.AssertEqual(t, testUnsavedRows(view), []SidecarUnsavedChangeRow{note, lost})

		// an act that a row doesn't have, or on none, is not made; one at a time on a row
		source.set(func() { source.end = &sidecarUnsavedChangeEnd{path: "/copies/Notes.md"} })
		view.SaveCopy("lost", "/copies")
		view.TryAgain("lost")
		view.TryAgain("another")
		view.SaveCopy("note", "/copies")
		view.Discard("note")
		time.Sleep(time.Second)
		saving := note
		saving.ActId = SidecarUnsavedActSave
		connect.AssertEqual(t, testUnsavedRows(view), []SidecarUnsavedChangeRow{saving, lost})
		sidecarViewSettle()
		connect.AssertEqual(t, source.acts, []string{"save note /copies"})
		// a copy decides nothing
		connect.AssertEqual(t, testUnsavedRows(view), []SidecarUnsavedChangeRow{note, lost})
		connect.AssertEqual(t, *view.GetSnapshot().Notice, SidecarUnsavedChangesNotice{ActId: SidecarUnsavedActSave, SavedPath: "/copies/Notes.md", FileName: "Notes.md"})

		// a failure is said at its row, and the next act takes that and the last notice away
		source.set(func() { source.actErr = errors.New("no room") })
		view.TryAgain("note")
		sidecarViewSettle()
		failed := note
		failed.ErrorActId = SidecarUnsavedActRetry
		connect.AssertEqual(t, testUnsavedRows(view), []SidecarUnsavedChangeRow{failed, lost})
		connect.AssertEqual(t, view.GetSnapshot().Notice == nil, true)
		source.set(func() {
			source.actErr, source.end = nil, &sidecarUnsavedChangeEnd{path: "docs/Notes (2026-12-26 14.05, desk).md", beside: true, waits: true}
		})
		view.TryAgain("note")
		sidecarViewSettle()
		connect.AssertEqual(t, testUnsavedRows(view), []SidecarUnsavedChangeRow{lost})
		connect.AssertEqual(t, *view.GetSnapshot().Notice, SidecarUnsavedChangesNotice{
			ActId: SidecarUnsavedActRetry, Beside: true, BesideName: "Notes (2026-12-26 14.05, desk).md", Waits: true,
		})
		view.DismissNotice()

		// somebody decided about it elsewhere: nothing is said, and the list is read again
		source.set(func() { source.actErr = errSidecarUnsavedAbsent; source.reading.rows = nil })
		view.Discard("lost")
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, view.GetSnapshot().Notice == nil, true)

		// one more comes while the page is open
		source.set(func() { source.reading.rows = []*SidecarUnsavedChangeRow{&note} })
		source.tell()
		sidecarViewSettle()
		connect.AssertEqual(t, testUnsavedRows(view), []SidecarUnsavedChangeRow{note})
		// a read that fails hides nothing
		source.set(func() { source.readErr = errors.New("no answer") })
		view.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, testUnsavedRows(view), []SidecarUnsavedChangeRow{note})
		connect.AssertEqual(t, view.GetSnapshot().Read.Stale, SidecarStaleRefreshFailed)
		view.Close()
		sidecarViewSettle()
		source.set(func() { connect.AssertEqual(t, source.closed, true) })
	})
}

// Once the person isn't signed in any more, the page shows none of their files and does nothing.
func TestSidecarUnsavedChangesOfAnotherPerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		member := &testShownMember{}
		source := &testUnsavedChangesSource{reading: sidecarUnsavedChangesReading{rows: []*SidecarUnsavedChangeRow{{ChangeId: "note", CanSave: true}}}}
		view := newSidecarUnsavedChangesViewController(ownerCtx, member, source, defaultSidecarViewSettings())
		view.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, len(testUnsavedRows(view)), 1)
		member.left.Store(true)
		view.Discard("note")
		sidecarViewSettle()
		connect.AssertEqual(t, len(testUnsavedRows(view)), 0)
		connect.AssertEqual(t, view.GetSnapshot().Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, len(source.acts), 0)
		view.Close()
	})
}
