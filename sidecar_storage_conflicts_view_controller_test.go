//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The changes that aren't in the storage as a test says them, noting what is asked. Safe for concurrent use.
type testStorageConflictsSource struct {
	stateLock sync.Mutex
	calls     []string
	changed   func()
	found     []*sidecarStorageConflictFound
	readErr   error
	// by side
	contents   map[string]string
	contentErr error
	taken      *sidecarStorageConflictTaken
	savedPaths []string
	actErr     error
	closed     bool
	// runs in a choice, before it answers
	acting func()
	// holds a save open until it closes, nil for none
	savesOpen chan struct{}
}

func (self *testStorageConflictsSource) set(change func(source *testStorageConflictsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testStorageConflictsSource) called(format string, args ...any) {
	self.set(func(source *testStorageConflictsSource) {
		source.calls = append(source.calls, fmt.Sprintf(format, args...))
	})
}

func (self *testStorageConflictsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testStorageConflictsSource) follow(ctx context.Context, changed func()) {
	self.set(func(source *testStorageConflictsSource) { source.changed = changed })
	changed()
}

func (self *testStorageConflictsSource) count() (int64, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return int64(len(self.found)), true
}

func (self *testStorageConflictsSource) conflicts(ctx context.Context) ([]*sidecarStorageConflictFound, error) {
	self.called("list")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.found, self.readErr
}

func (self *testStorageConflictsSource) content(ctx context.Context, queueId sidecar.Id, side string, version uint64, maxByteCount int64) ([]byte, error) {
	self.called("%s %d", side, version)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return []byte(self.contents[side]), self.contentErr
}

func (self *testStorageConflictsSource) settle(ctx context.Context, queueId sidecar.Id, take string, version *uint64) (*sidecarStorageConflictTaken, error) {
	seen := "unseen"
	if version != nil {
		seen = fmt.Sprintf("%d", *version)
	}
	self.called("take %s %s", take, seen)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.acting != nil {
		self.acting()
	}
	return self.taken, self.actErr
}

func (self *testStorageConflictsSource) save(ctx context.Context, queueId sidecar.Id, directory string) ([]*sidecarStorageConflictFile, error) {
	self.called("save %s", directory)
	self.stateLock.Lock()
	open := self.savesOpen
	self.stateLock.Unlock()
	if open != nil {
		<-open
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.actErr != nil {
		return nil, self.actErr
	}
	return sidecarStorageConflictFilesOf(self.savedPaths), nil
}

func (self *testStorageConflictsSource) close() {
	self.set(func(source *testStorageConflictsSource) { source.closed = true })
}

type testStorageConflictsScreen struct {
	*SidecarStorageConflictsViewController
	t      *testing.T
	source *testStorageConflictsSource
	member *testSessionsMember
	key    string
}

func openTestStorageConflicts(t *testing.T, ownerCtx context.Context) *testStorageConflictsScreen {
	queueId := sidecar.NewId()
	self := &testStorageConflictsScreen{t: t, member: &testSessionsMember{}, key: queueId.String()}
	self.source = &testStorageConflictsSource{
		found: []*sidecarStorageConflictFound{{
			queueId: queueId, path: "docs/plan.md", reason: SidecarStorageConflictReasonChanged, takes: []string{"mine", "theirs", "both"},
			madeMs: 5, byteCount: 12, byAgent: true, readable: true,
			theirs: &sidecarStorageConflictTheirs{version: 7, atMs: 9, deviceName: "nas"},
		}},
		contents: map[string]string{"mine": "here", "theirs": "there"},
		taken:    &sidecarStorageConflictTaken{path: "docs/plan (copy).md"},
	}
	self.SidecarStorageConflictsViewController = newSidecarStorageConflictsViewController(ownerCtx, self.source, self.member, defaultSidecarStorageConflictsSettings())
	self.Start()
	return self
}

// Fails unless the source was asked calls.
func (self *testStorageConflictsScreen) shows(calls string) *SidecarStorageConflictsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	return self.GetSnapshot()
}

// Both versions with who made them, their text once asked for, and the list again when it has another length alone.
func TestSidecarStorageConflictsShow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStorageConflicts(t, ownerCtx)
		snapshot := screen.shows("list")
		if snapshot.Read.State != SidecarReadContent || snapshot.Rows.Len() != 1 || snapshot.Done != nil {
			t.Fatalf("it is %+v", snapshot)
		}
		row := snapshot.Rows.Get(0)
		if row.Name != "plan.md" || row.FolderPath != "docs" || !row.CanTakeMine || !row.CanTakeTheirs || !row.CanTakeBoth ||
			row.CanDelete || !row.CanSave || row.ReasonId != SidecarStorageConflictReasonChanged || row.TheirsOffline || row.KeepsNoOldVersions {
			t.Fatalf("the row is %+v", row)
		}
		connect.AssertEqual(t, *row.Mine, SidecarStorageConflictVersion{Here: true, AtMillis: 5, ByteCount: 12, ByAgent: true})
		connect.AssertEqual(t, *row.Theirs, SidecarStorageConflictVersion{DeviceName: "nas", AtMillis: 9})

		screen.CompareConflict(row.Key)
		row = screen.shows("mine 0, theirs 7").Rows.Get(0)
		connect.AssertEqual(t, row.Mine.TextStateId+" "+row.Mine.Text+", "+row.Theirs.TextStateId+" "+row.Theirs.Text, "shown here, shown there")
		screen.source.set(func(source *testStorageConflictsSource) {
			source.contents["mine"], source.contents["theirs"] = "a\x00b", "\xff"
		})
		screen.CompareConflict(row.Key)
		row = screen.shows("mine 0, theirs 7").Rows.Get(0)
		connect.AssertEqual(t, row.Mine.TextStateId+" "+row.Theirs.TextStateId+row.Mine.Text+row.Theirs.Text, "other other")
		for err, want := range map[error]string{
			errSidecarStorageConflictLong: SidecarStorageConflictTextOther, errSidecarViewUnavailable: SidecarStorageConflictTextOther,
			errors.New("no answer"): SidecarStorageConflictTextFailed,
		} {
			screen.source.set(func(source *testStorageConflictsSource) { source.contentErr = err })
			screen.CompareConflict(row.Key)
			connect.AssertEqual(t, screen.shows("mine 0, theirs 7").Rows.Get(0).Mine.TextStateId, want)
		}

		// the storage tells of much: the same number of files isn't read again
		screen.source.changed()
		screen.shows("")
		screen.source.set(func(source *testStorageConflictsSource) { source.found = nil })
		screen.source.changed()
		if snapshot := screen.shows("list"); snapshot.Read.State != SidecarReadEmpty || snapshot.Rows.Len() != 0 {
			t.Fatalf("it is %+v", snapshot)
		}
	})
}

// A choice goes with the versions that the person saw, once, and only one that the row offers.
func TestSidecarStorageConflictsAreSettledAsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStorageConflicts(t, ownerCtx)
		seen := screen.shows("list").Rows.Get(0)
		screen.SettleConflict(seen.Key, "changed v6", SidecarStorageConflictTakeMine)
		screen.SettleConflict(seen.Key, seen.VersionKey, "newest")
		screen.SettleConflict(seen.Key, seen.VersionKey, SidecarStorageConflictTakeDelete)
		screen.SettleConflict("no such", seen.VersionKey, SidecarStorageConflictTakeMine)
		screen.shows("")

		// it changed again there: the choice about the older version does nothing
		found := *screen.source.found[0]
		newer := found
		newer.theirs = &sidecarStorageConflictTheirs{version: 8, versionless: true}
		screen.source.set(func(source *testStorageConflictsSource) {
			source.found, source.actErr = []*sidecarStorageConflictFound{&newer}, &sidecarStorageConflictRefusal{id: SidecarStorageConflictErrorMoved}
		})
		screen.CompareConflict(seen.Key)
		screen.shows("mine 0, theirs 7")
		screen.SettleConflict(seen.Key, seen.VersionKey, SidecarStorageConflictTakeMine)
		snapshot := screen.shows("take mine 7, list")
		row := snapshot.Rows.Get(0)
		if row.ErrorId != SidecarStorageConflictErrorMoved || row.TakingId != "" || row.VersionKey == seen.VersionKey || !row.KeepsNoOldVersions || snapshot.Done != nil {
			t.Fatalf("the row is %+v, done %+v", row, snapshot.Done)
		}
		if row.Mine.Text != "" || row.Theirs.TextStateId != SidecarStorageConflictTextNone {
			t.Fatalf("the text of the older version stands: %+v %+v", row.Mine, row.Theirs)
		}
		screen.SettleConflict(seen.Key, seen.VersionKey, SidecarStorageConflictTakeMine)
		screen.shows("")

		// an answer that was lost is not a no
		screen.source.set(func(source *testStorageConflictsSource) { source.actErr = errors.New("no answer") })
		screen.SettleConflict(row.Key, row.VersionKey, SidecarStorageConflictTakeTheirs)
		connect.AssertEqual(t, screen.shows("take theirs 8, list").Rows.Get(0).ErrorId, SidecarStorageConflictErrorUnsure)

		screen.source.set(func(source *testStorageConflictsSource) {
			source.actErr = nil
			source.acting = func() { source.found = nil }
		})
		screen.SettleConflict(row.Key, row.VersionKey, SidecarStorageConflictTakeBoth)
		screen.SettleConflict(row.Key, row.VersionKey, SidecarStorageConflictTakeTheirs)
		snapshot = screen.shows("take both 8, list")
		if snapshot.Rows.Len() != 0 || snapshot.Done == nil {
			t.Fatalf("it is %+v", snapshot)
		}
		connect.AssertEqual(t, *snapshot.Done, SidecarStorageConflictDone{Name: "plan.md", TakenId: SidecarStorageConflictTakeBoth, CopyName: "plan (copy).md"})
		screen.ClearConflictDone()
		connect.AssertEqual(t, screen.shows("").Done == nil, true)
	})
}

// What nobody could see isn't written over, a version that deletes the file has no copy, and one that another screen
// settled goes without a word.
func TestSidecarStorageConflictsOfferWhatIsSafe(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStorageConflicts(t, ownerCtx)
		screen.shows("list")
		screen.source.set(func(source *testStorageConflictsSource) {
			away := *source.found[0]
			away.theirs, away.holderOffline, away.path, away.takes = nil, true, "plan.md", []string{"mine", "theirs", "both"}
			deletes := *source.found[0]
			deletes.queueId, deletes.removed, deletes.readable, deletes.takes = sidecar.NewId(), true, false, []string{"mine", "theirs"}
			gone := *source.found[0]
			gone.queueId, gone.theirs = sidecar.NewId(), &sidecarStorageConflictTheirs{}
			source.found = []*sidecarStorageConflictFound{&away, &deletes, &gone}
		})
		screen.Refresh()
		rows := screen.shows("list").Rows
		away, deletes, gone := rows.Get(0), rows.Get(1), rows.Get(2)
		if away.Theirs != nil || !away.TheirsOffline || away.CanTakeMine || !away.CanTakeBoth || away.FolderPath != "" {
			t.Fatalf("the one that is away is %+v", away)
		}
		if !deletes.Mine.Removed || deletes.CanTakeBoth || !deletes.CanTakeMine {
			t.Fatalf("the one that deletes is %+v", deletes)
		}
		if gone.Theirs == nil || !gone.Theirs.Removed || !gone.CanTakeMine {
			t.Fatalf("the one that is gone there is %+v", gone)
		}
		if !away.CanSave || !deletes.CanSave {
			t.Fatal("there is a version to save")
		}
		screen.SettleConflict(away.Key, away.VersionKey, SidecarStorageConflictTakeMine)
		screen.SettleConflict(deletes.Key, deletes.VersionKey, SidecarStorageConflictTakeBoth)
		screen.shows("")
		screen.CompareConflict(deletes.Key)
		screen.shows("theirs 7")
		screen.CompareConflict(gone.Key)
		screen.shows("mine 0")

		screen.source.set(func(source *testStorageConflictsSource) {
			source.actErr = &sidecarStorageConflictRefusal{id: sidecarStorageConflictSettled}
			source.acting = func() { source.found = source.found[1:] }
		})
		screen.SettleConflict(away.Key, away.VersionKey, SidecarStorageConflictTakeTheirs)
		snapshot := screen.shows("take theirs unseen, list")
		if snapshot.Rows.Len() != 2 || snapshot.Done != nil {
			t.Fatalf("it is %+v", snapshot)
		}
	})
}

// A change that the storage refused for good says why. It is sent again, saved as a file or deleted, and taking a version is
// no choice.
func TestSidecarStorageConflictsThatWereRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStorageConflicts(t, ownerCtx)
		screen.shows("list")
		screen.source.set(func(source *testStorageConflictsSource) {
			refused := *source.found[0]
			refused.reason, refused.takes, refused.theirs = SidecarStorageConflictReasonNoRoom, []string{"again", "delete"}, nil
			refused.readable = true
			forgotten := refused
			forgotten.readable, forgotten.takes = false, []string{"delete"}
			forgotten.queueId, forgotten.reason, forgotten.removed = sidecar.NewId(), "newer", true
			source.found = []*sidecarStorageConflictFound{&refused, &forgotten}
			source.savedPaths, source.taken = []string{"/tmp/x/plan.md"}, &sidecarStorageConflictTaken{}
		})
		screen.source.changed()
		rows := screen.shows("list").Rows
		refused, forgotten := rows.Get(0), rows.Get(1)
		if refused.ReasonId != SidecarStorageConflictReasonNoRoom || !refused.CanDelete || !refused.CanTakeAgain || !refused.CanSave || refused.TheirsOffline ||
			refused.CanTakeMine || refused.CanTakeTheirs || refused.CanTakeBoth {
			t.Fatalf("the refused one is %+v", refused)
		}
		if forgotten.ReasonId != SidecarStorageConflictReasonRefused || !forgotten.CanDelete || forgotten.CanTakeAgain || forgotten.CanSave {
			t.Fatalf("the refused deletion is %+v", forgotten)
		}
		for _, takeId := range []string{SidecarStorageConflictTakeMine, SidecarStorageConflictTakeTheirs, SidecarStorageConflictTakeBoth} {
			screen.SettleConflict(refused.Key, refused.VersionKey, takeId)
		}
		screen.SaveVersions(forgotten.Key, "/tmp/x")
		screen.shows("")
		screen.CompareConflict(refused.Key)
		connect.AssertEqual(t, screen.shows("mine 0").Rows.Get(0).Mine.Text, "here")
		screen.SaveVersions(refused.Key, "/tmp/x")
		connect.AssertEqual(t, screen.shows("save /tmp/x").Rows.Get(0).SavedPaths.Len(), 1)

		screen.source.set(func(source *testStorageConflictsSource) { source.acting = func() { source.found = source.found[1:] } })
		screen.SettleConflict(refused.Key, refused.VersionKey, SidecarStorageConflictTakeDelete)
		snapshot := screen.shows("take delete unseen, list")
		if snapshot.Rows.Len() != 1 || snapshot.Done == nil || snapshot.Done.TakenId != SidecarStorageConflictTakeDelete {
			t.Fatalf("it is %+v", snapshot)
		}
	})
}

// While a change is being saved as a file nothing else is done to it, and where that fails a yes from before it does
// nothing: what was written here may be nowhere else.
func TestSidecarStorageConflictsStayWhileTheyAreSaved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStorageConflicts(t, ownerCtx)
		screen.shows("list")
		open := make(chan struct{})
		screen.source.set(func(source *testStorageConflictsSource) {
			refused := *source.found[0]
			refused.reason, refused.takes, refused.theirs = SidecarStorageConflictReasonNoRoom, []string{"again", "delete"}, nil
			source.found = []*sidecarStorageConflictFound{&refused}
			source.savesOpen, source.taken = open, &sidecarStorageConflictTaken{}
			source.actErr = &sidecarStorageConflictRefusal{id: SidecarStorageConflictErrorFolder}
		})
		screen.Refresh()
		asked := screen.shows("list").Rows.Get(0)
		screen.SaveVersions(asked.Key, "/tmp/full")
		row := screen.shows("save /tmp/full").Rows.Get(0)
		if !row.Saving || row.VersionKey != asked.VersionKey {
			t.Fatalf("the row while it is saved: %+v", row)
		}
		for _, takeId := range []string{SidecarStorageConflictTakeDelete, SidecarStorageConflictTakeAgain} {
			screen.SettleConflict(asked.Key, asked.VersionKey, takeId)
		}
		screen.shows("")

		close(open)
		row = screen.shows("list").Rows.Get(0)
		if row.Saving || row.ErrorId != SidecarStorageConflictErrorFolder || row.VersionKey == asked.VersionKey || !row.CanDelete {
			t.Fatalf("the row after the failed save: %+v", row)
		}
		screen.SettleConflict(asked.Key, asked.VersionKey, SidecarStorageConflictTakeDelete)
		screen.shows("")

		// asked anew, after a save that worked
		screen.source.set(func(source *testStorageConflictsSource) {
			source.savesOpen, source.actErr, source.savedPaths = nil, nil, []string{"/tmp/x/plan.md"}
		})
		screen.SaveVersions(row.Key, "/tmp/x")
		saved := screen.shows("save /tmp/x").Rows.Get(0)
		if saved.VersionKey != row.VersionKey || saved.SavedPaths.Len() != 1 {
			t.Fatalf("the row after the save: %+v", saved)
		}
		screen.source.set(func(source *testStorageConflictsSource) { source.acting = func() { source.found = nil } })
		screen.SettleConflict(row.Key, saved.VersionKey, SidecarStorageConflictTakeDelete)
		if snapshot := screen.shows("take delete unseen, list"); snapshot.Rows.Len() != 0 || snapshot.Done == nil {
			t.Fatalf("after the deletion: %+v", snapshot)
		}
	})
}

// Sent again, a refused change leaves the list and waits, and one that met a newer version stays, with both versions to
// choose from. What is no file has no name, and says what it is.
func TestSidecarStorageConflictsAreSentAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStorageConflicts(t, ownerCtx)
		screen.shows("list")
		changed := screen.source.found[0]
		of := func(kind string, path string, reason string) *sidecarStorageConflictFound {
			return &sidecarStorageConflictFound{
				queueId: sidecar.NewId(), kind: kind, path: path, reason: reason, takes: []string{"again", "delete"}, madeMs: 1, byteCount: 4, readable: true,
			}
		}
		file, mail := of("file", "docs/plan.md", SidecarStorageConflictReasonNotAllowed), of("mail", "", SidecarStorageConflictReasonContentLost)
		deposit, later := of("deposit", "", SidecarStorageConflictReasonUncertain), of("a later kind", "", "a later reason")
		screen.source.set(func(source *testStorageConflictsSource) {
			source.found = []*sidecarStorageConflictFound{file, mail, deposit, later}
			source.taken = &sidecarStorageConflictTaken{waits: true}
		})
		screen.source.changed()
		rows := screen.shows("list").Rows
		for index, want := range []SidecarStorageConflict{
			{KindId: SidecarStorageConflictKindFile, Name: "plan.md", FolderPath: "docs", ReasonId: SidecarStorageConflictReasonNotAllowed},
			{KindId: SidecarStorageConflictKindMail, ReasonId: SidecarStorageConflictReasonContentLost},
			{KindId: SidecarStorageConflictKindDeposit, ReasonId: SidecarStorageConflictReasonUncertain},
			{KindId: SidecarStorageConflictKindMail, ReasonId: SidecarStorageConflictReasonRefused},
		} {
			if row := rows.Get(index); row.KindId != want.KindId || row.Name != want.Name || row.FolderPath != want.FolderPath ||
				row.ReasonId != want.ReasonId || !row.CanTakeAgain || !row.CanDelete || !row.CanSave || row.CanTakeMine {
				t.Fatalf("row %d is %+v", index, row)
			}
		}

		screen.source.set(func(source *testStorageConflictsSource) {
			source.acting = func() { source.found = []*sidecarStorageConflictFound{file, deposit, later} }
		})
		screen.SettleConflict(mail.queueId.String(), rows.Get(1).VersionKey, SidecarStorageConflictTakeAgain)
		snapshot := screen.shows("take again unseen, list")
		if snapshot.Rows.Len() != 3 || snapshot.Done == nil || snapshot.Done.Name != "" || !snapshot.Done.Waits ||
			snapshot.Done.TakenId != SidecarStorageConflictTakeAgain {
			t.Fatalf("a message sent again: %+v, %+v", snapshot, snapshot.Done)
		}

		screen.source.set(func(source *testStorageConflictsSource) {
			source.actErr = &sidecarStorageConflictRefusal{id: SidecarStorageConflictErrorMoved}
			source.acting = func() {
				met := *changed
				met.queueId = file.queueId
				source.found = []*sidecarStorageConflictFound{&met, deposit, later}
			}
		})
		screen.SettleConflict(file.queueId.String(), rows.Get(0).VersionKey, SidecarStorageConflictTakeAgain)
		row := screen.shows("take again unseen, list").Rows.Get(0)
		if row.Key != file.queueId.String() || row.ReasonId != SidecarStorageConflictReasonChanged || row.Theirs == nil || row.CanTakeAgain || !row.CanTakeMine {
			t.Fatalf("a file that met a newer version: %+v", row)
		}
	})
}

// Both versions as files change nothing. Their paths, and what the files say, are gone with the screen.
func TestSidecarStorageConflictsAreSaved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestStorageConflicts(t, ownerCtx)
		screen.shows("list")
		screen.source.set(func(source *testStorageConflictsSource) { source.savedPaths = []string{"/tmp/x/a", "/tmp/x/b"} })
		screen.SaveVersions(screen.key, "/tmp/x")
		screen.SaveVersions(screen.key, "/tmp/y")
		row := screen.shows("save /tmp/x").Rows.Get(0)
		if row.Saving || row.SavedPaths.Len() != 2 || row.SavedNames.Len() != 2 || row.SavedNames.Get(1) != "b" || row.ErrorId != "" {
			t.Fatalf("the row is %+v", row)
		}
		screen.source.set(func(source *testStorageConflictsSource) {
			source.actErr = &sidecarStorageConflictRefusal{id: SidecarStorageConflictErrorFolder}
		})
		screen.SaveVersions(screen.key, "/tmp/y")
		row = screen.shows("save /tmp/y, list").Rows.Get(0)
		if row.SavedPaths.Len() != 0 || row.ErrorId != SidecarStorageConflictErrorFolder {
			t.Fatalf("the row is %+v", row)
		}
		screen.CompareConflict(screen.key)
		screen.shows("mine 0, theirs 7")
		screen.Stop()
		sidecarViewSettle()
		screen.Start()
		row = screen.shows("list").Rows.Get(0)
		if row.Mine.Text != "" || row.ErrorId != "" {
			t.Fatalf("a screen that was away shows %+v", row)
		}
		screen.member.leave()
		screen.SettleConflict(row.Key, row.VersionKey, SidecarStorageConflictTakeTheirs)
		if snapshot := screen.shows(""); snapshot.Rows.Len() != 0 || snapshot.Read.State != SidecarReadNotAllowed {
			t.Fatalf("somebody else sees %+v", snapshot)
		}
		screen.Close()
		sidecarViewSettle()
		screen.source.set(func(source *testStorageConflictsSource) { connect.AssertEqual(t, source.closed, true) })
	})
}
