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

// The old versions as a test says them, noting what is asked. Safe for concurrent use.
type testOldVersionsSource struct {
	stateLock sync.Mutex
	calls     []string
	found     sidecar.OldVersionsPlaces
	listed    sidecar.OldVersionsFiles
	entries   map[string][]*sidecar.OldVersionsEntry
	checked   *sidecar.OldVersionsCheck
	drops     []*sidecar.OldVersionsDrop
	deleted   *sidecar.OldVersionsDeleted
	// what every read, a check, and a delete and a stop answer
	readErr  error
	checkErr error
	actErr   error
	// runs in a delete, before it answers
	acting func()
}

func (self *testOldVersionsSource) set(change func(source *testOldVersionsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testOldVersionsSource) called(format string, args ...any) {
	self.set(func(source *testOldVersionsSource) { source.calls = append(source.calls, fmt.Sprintf(format, args...)) })
}

func (self *testOldVersionsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testOldVersionsSource) places(ctx context.Context) (*sidecar.OldVersionsPlaces, error) {
	self.called("places")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	places := self.found
	return &places, self.readErr
}

func (self *testOldVersionsSource) files(ctx context.Context, placeId sidecar.Id) (*sidecar.OldVersionsFiles, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	files := self.listed
	return &files, self.readErr
}

func (self *testOldVersionsSource) folder(ctx context.Context, placeId sidecar.Id, folder string) ([]*sidecar.OldVersionsEntry, error) {
	self.called("folder %q", folder)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.entries[folder], self.readErr
}

func (self *testOldVersionsSource) check(ctx context.Context, args *sidecar.OldVersionsCheckArgs) (*sidecar.OldVersionsCheck, error) {
	self.called("check %s %v %t", args.Path, args.Files, args.WholeFolder)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.checked, self.checkErr
}

func (self *testOldVersionsSource) delete(ctx context.Context, args *sidecar.OldVersionsDeleteArgs) (*sidecar.OldVersionsDeleted, error) {
	self.called("delete %t %s %q %t %q", args.Confirmed, args.CheckId, args.Confirm, args.Now, args.ConfirmNow)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.acting != nil {
		self.acting()
	}
	return self.deleted, self.actErr
}

func (self *testOldVersionsSource) deletions(ctx context.Context, placeId sidecar.Id) ([]*sidecar.OldVersionsDrop, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.drops, self.readErr
}

func (self *testOldVersionsSource) stop(ctx context.Context, placeId sidecar.Id, dropId sidecar.Id) error {
	self.called("stop %s", dropId)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.actErr
}

type testOldVersionsListener struct {
	changed func()
}

func (self *testOldVersionsListener) OldVersionsChanged() {
	self.changed()
}

type testOldVersionsScreen struct {
	*SidecarOldVersionsViewController
	t       *testing.T
	source  *testOldVersionsSource
	member  *testSessionsMember
	placeId sidecar.Id
	dropId  sidecar.Id
}

// The page of one place with a file at its top and three in folders.
func openTestOldVersions(t *testing.T, ownerCtx context.Context) *testOldVersionsScreen {
	self := &testOldVersionsScreen{t: t, member: &testSessionsMember{}, placeId: sidecar.NewId(), dropId: sidecar.NewId()}
	self.source = &testOldVersionsSource{
		found: sidecar.OldVersionsPlaces{Places: []*sidecar.OldVersionsPlace{{RepoId: self.placeId, Name: "Notes"}}, HasGit: true},
		listed: sidecar.OldVersionsFiles{Counted: true, Files: []*sidecar.EvsOldVersionsFile{
			{Path: "film.mov", VersionCount: 2, ByteCount: 500},
			{Path: "a/one.md", VersionCount: 1, ByteCount: 400, Removed: true},
			{Path: "a/b/two.md", VersionCount: 3, ByteCount: 300, Removed: true, Dropping: true},
			{Path: "c/three.md", VersionCount: 1, ByteCount: 10},
		}},
		checked: &sidecar.OldVersionsCheck{
			CheckId: "c1", Confirm: "a", Files: []*sidecar.OldVersionsCheckedFile{{Path: "a/one.md", VersionCount: 1}, {Path: "a/b/two.md", VersionCount: 3}},
			VersionCount: 4, FreedByteCount: 700, SmallByteCount: 20, PackedByteCount: 3, UnsentCount: 2,
			Stays: []string{sidecar.OldVersionsStaysSmallFiles, sidecar.OldVersionsStaysOffline},
		},
		deleted: &sidecar.OldVersionsDeleted{DropIds: []string{self.dropId.String()}, RunsAtMs: 9, SmallFilesStay: true},
		drops: []*sidecar.OldVersionsDrop{{
			DropId: self.dropId.String(), State: string(sidecar.SidecarDropPending), RunsAtMs: 9, CanStop: true, Paths: []string{"1", "2", "3", "4", "5"},
		}},
	}
	self.SidecarOldVersionsViewController = newSidecarOldVersionsViewController(ownerCtx, self.source, self.member, defaultSidecarOldVersionsSettings())
	self.Start()
	return self
}

// Fails unless the source was asked calls.
func (self *testOldVersionsScreen) shows(calls string) *SidecarOldVersionsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	return self.GetSnapshot()
}

func testOldVersionsRows(folder *SidecarOldVersionsFolder) string {
	rows := []string{}
	for _, row := range folder.Rows.getAll() {
		text := fmt.Sprintf("%s %d %d", row.Path, row.VersionCount, row.ByteCount)
		if row.IsFolder {
			text += fmt.Sprintf(" folder %d", row.FileCount)
		}
		if row.Removed {
			text += " removed"
		}
		if row.Dropping {
			text += " dropping"
		}
		rows = append(rows, text)
	}
	return strings.Join(rows, ", ")
}

// The places, then the files by the room they take, a folder with what is below it.
func TestSidecarOldVersionsFolders(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestOldVersions(t, ownerCtx)
		snapshot := screen.shows("places")
		if snapshot.Read.State != SidecarReadContent || snapshot.Places.Len() != 1 || !snapshot.HasGit || snapshot.Folder != nil {
			t.Fatalf("it is %+v", snapshot)
		}
		place := snapshot.Places.Get(0)
		if place.Name != "Notes" || !strings.HasPrefix(place.Key, place.ShortId) || len(place.ShortId) != 8 {
			t.Fatalf("the place is %+v", place)
		}
		screen.OpenPlace("no such")
		if snapshot := screen.shows(""); snapshot.Folder != nil {
			t.Fatal("a place that isn't there opened")
		}
		screen.OpenPlace(place.Key)
		snapshot = screen.shows("")
		if !snapshot.Folder.Counted || snapshot.Folder.ByteCount != 1210 || snapshot.Folder.Path != "" {
			t.Fatalf("the top is %+v", snapshot.Folder)
		}
		connect.AssertEqual(t, testOldVersionsRows(snapshot.Folder), "a 4 700 folder 2 removed dropping, film.mov 2 500, c 1 10 folder 1")
		deletion := snapshot.Deletions.Get(0)
		if snapshot.Deletions.Len() != 1 || deletion.StateId != SidecarOldVersionsStatePending || deletion.Paths.Len() != 3 || deletion.MorePathCount != 2 {
			t.Fatalf("the deletion is %+v", deletion)
		}
		screen.OpenFolder("a/b")
		snapshot = screen.shows("")
		connect.AssertEqual(t, testOldVersionsRows(snapshot.Folder), "a/b/two.md 3 300 removed dropping")
		connect.AssertEqual(t, snapshot.Folder.ParentPath, "a")
		screen.ClosePlace()
		if snapshot := screen.shows(""); snapshot.Folder != nil || snapshot.Deletions.Len() != 0 {
			t.Fatal("the place is still open")
		}
	})
}

// Nothing is chosen ahead, and nothing is deleted but by the check that is shown, at a time the person chose, with the
// name typed, and the word for now.
func TestSidecarOldVersionsDeleteNeedsEachYes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestOldVersions(t, ownerCtx)
		screen.shows("places")
		screen.OpenPlace(screen.placeId.String())
		if snapshot := screen.shows(""); snapshot.Choice != nil {
			t.Fatalf("something is chosen: %+v", snapshot.Choice)
		}
		screen.Choose("a", true)
		choice := screen.shows("check a [a/one.md a/b/two.md] false").Choice
		if choice == nil || choice.CheckKey != "c1" || choice.WhenId != SidecarOldVersionsWhenNone || choice.FileCount != 2 || choice.VersionCount != 4 ||
			choice.FreedByteCount != 700 || choice.KeptByteCount != 23 || choice.UnsentCount != 2 || choice.StayIds.Len() != 2 || choice.ConfirmName != "a" || choice.ConfirmWord != "" {
			t.Fatalf("the choice is %+v", choice)
		}
		no := func(what string, checkKey string, name string, word string) {
			t.Helper()
			if screen.CanDelete(checkKey, name, word) {
				t.Errorf("%s: it may be deleted", what)
			}
			screen.Delete(checkKey, name, word)
			screen.shows("")
		}
		no("no time", "c1", "a", "")
		screen.SetWhen("tomorrow")
		no("a time that isn't one", "c1", "a", "")
		screen.SetWhen(SidecarOldVersionsWhenNow)
		connect.AssertEqual(t, screen.shows("").Choice.ConfirmWord, sidecarOldVersionsNowWord)
		no("now without its word", "c1", "a", "")
		screen.SetWhen(SidecarOldVersionsWhenWeek)
		screen.shows("")
		no("another name", "c1", "b", "")
		no("no name", "c1", "", "")
		no("another check", "c0", "a", "")
		no("no check", "", "a", "")
		if !screen.CanDelete("c1", "a", "") {
			t.Fatal("it can't be deleted")
		}
		screen.Delete("c1", "a", "")
		screen.Delete("c1", "a", "")
		snapshot := screen.shows(`delete true c1 "a" false ""`)
		if snapshot.Choice != nil || snapshot.Done == nil || snapshot.Done.Now || snapshot.Done.RunsAtMillis != 9 || !snapshot.Done.SmallFilesStay {
			t.Fatalf("it is %+v, done %+v", snapshot, snapshot.Done)
		}
		screen.ClearDone()
		if snapshot := screen.shows(""); snapshot.Done != nil {
			t.Fatal("the result is still there")
		}
		screen.Choose("film.mov", false)
		screen.shows("check film.mov [] false")
		screen.SetWhen(SidecarOldVersionsWhenNow)
		screen.Delete("c1", "a", sidecarOldVersionsNowWord)
		if snapshot := screen.shows(`delete true c1 "a" true "now"`); snapshot.Done == nil || !snapshot.Done.Now {
			t.Fatalf("done %+v", snapshot.Done)
		}
	})
}

// What a refused or a lost deletion leaves on the page: never a second send of the same check, but where nothing was sent.
func TestSidecarOldVersionsDeleteRefused(t *testing.T) {
	for _, test := range []struct {
		err       error
		deleted   *sidecar.OldVersionsDeleted
		errorId   string
		keepsKey  bool
		saysParts bool
	}{
		{err: &sidecarOldVersionsRefusal{id: SidecarOldVersionsErrorUnlock}, errorId: SidecarOldVersionsErrorUnlock, keepsKey: true},
		{err: &sidecarOldVersionsRefusal{id: SidecarOldVersionsErrorChanged}, errorId: SidecarOldVersionsErrorChanged},
		{err: &sidecarOldVersionsRefusal{id: SidecarOldVersionsErrorStorageFull}, errorId: SidecarOldVersionsErrorStorageFull},
		{err: errors.New("no answer"), errorId: SidecarOldVersionsErrorUnsure},
		{
			err: &sidecarOldVersionsRefusal{id: SidecarOldVersionsErrorHolderOffline}, deleted: &sidecar.OldVersionsDeleted{DropIds: []string{"d"}},
			errorId: SidecarOldVersionsErrorHolderOffline, saysParts: true,
		},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			screen := openTestOldVersions(t, ownerCtx)
			screen.shows("places")
			screen.OpenPlace(screen.placeId.String())
			screen.shows("")
			screen.Choose("a", true)
			screen.shows("check a [a/one.md a/b/two.md] false")
			screen.SetWhen(SidecarOldVersionsWhenWeek)
			screen.source.set(func(source *testOldVersionsSource) { source.actErr, source.deleted = test.err, test.deleted })
			screen.Delete("c1", "a", "")
			snapshot := screen.shows(`delete true c1 "a" false ""`)
			choice := snapshot.Choice
			if snapshot.Done != nil || choice == nil || choice.Deleting || choice.ErrorId != test.errorId || choice.Partly != test.saysParts ||
				(choice.CheckKey != "") != test.keepsKey {
				t.Fatalf("%v: the choice is %+v, done %+v", test.err, choice, snapshot.Done)
			}
			if screen.CanDelete("c1", "a", "") != test.keepsKey {
				t.Errorf("%v: another delete", test.err)
			}
		})
	}
}

// A check that fails says so and leaves no button. A place that an admin locked takes none.
func TestSidecarOldVersionsNoCheck(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestOldVersions(t, ownerCtx)
		screen.source.set(func(source *testOldVersionsSource) { source.checkErr = errors.New("no answer") })
		screen.shows("places")
		screen.OpenPlace(screen.placeId.String())
		screen.shows("")
		screen.Choose("film.mov", false)
		if choice := screen.shows("check film.mov [] false").Choice; choice.ErrorId != SidecarOldVersionsErrorFailed || choice.CheckKey != "" || choice.Checking {
			t.Fatalf("the choice is %+v", choice)
		}
		screen.ClearChoice()
		screen.source.set(func(source *testOldVersionsSource) {
			source.found.Places = []*sidecar.OldVersionsPlace{{RepoId: screen.placeId, Name: "Notes", Locked: true}}
		})
		screen.Refresh()
		if snapshot := screen.shows("places"); !snapshot.Folder.Place.Locked || snapshot.Choice != nil {
			t.Fatalf("the folder is %+v", snapshot.Folder)
		}
		screen.Choose("film.mov", false)
		if snapshot := screen.shows(""); snapshot.Choice != nil {
			t.Fatal("a locked place was checked")
		}
	})
}

// A history that is too long is browsed as it is now, a folder at a time, and says that it wasn't counted.
func TestSidecarOldVersionsNotCounted(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestOldVersions(t, ownerCtx)
		screen.source.set(func(source *testOldVersionsSource) {
			source.listed = sidecar.OldVersionsFiles{}
			source.entries = map[string][]*sidecar.OldVersionsEntry{
				"":  {{Path: "a", Folder: true}, {Path: "film.mov"}},
				"a": {{Path: "a/one.md"}},
			}
		})
		screen.shows("places")
		screen.OpenPlace(screen.placeId.String())
		snapshot := screen.shows(`folder ""`)
		connect.AssertEqual(t, testOldVersionsRows(snapshot.Folder), "a 0 0 folder 0, film.mov 0 0")
		if snapshot.Folder.Counted {
			t.Fatal("it says it was counted")
		}
		screen.OpenFolder("a")
		connect.AssertEqual(t, testOldVersionsRows(screen.shows(`folder "a"`).Folder), "a/one.md 0 0")
		screen.Choose("a", true)
		screen.shows("check a [] true")
	})
}

// A deletion that waits is stopped once, and says why where it wasn't.
func TestSidecarOldVersionsStop(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestOldVersions(t, ownerCtx)
		screen.shows("places")
		screen.OpenPlace(screen.placeId.String())
		screen.shows("")
		key := screen.dropId.String()
		screen.source.set(func(source *testOldVersionsSource) {
			source.actErr = &sidecarOldVersionsRefusal{id: SidecarOldVersionsErrorTooLate}
		})
		screen.StopDeletion("no such")
		screen.StopDeletion(key)
		screen.StopDeletion(key)
		if deletion := screen.shows("stop " + key).Deletions.Get(0); deletion.Stopping || deletion.ErrorId != SidecarOldVersionsErrorTooLate {
			t.Fatalf("the deletion is %+v", deletion)
		}
		screen.source.set(func(source *testOldVersionsSource) {
			source.actErr = nil
			source.drops = []*sidecar.OldVersionsDrop{{DropId: key, State: string(sidecar.SidecarDropCancelled)}}
		})
		screen.StopDeletion(key)
		if deletion := screen.shows("stop " + key).Deletions.Get(0); deletion.StateId != SidecarOldVersionsStateStopped || deletion.ErrorId != "" || deletion.CanStop {
			t.Fatalf("the deletion is %+v", deletion)
		}
		screen.StopDeletion(key)
		screen.shows("")
	})
}

// A choice doesn't outlive the screen, a deletion under way does, and nothing of a member who left is shown.
func TestSidecarOldVersionsStopAndLeave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestOldVersions(t, ownerCtx)
		screen.shows("places")
		screen.OpenPlace(screen.placeId.String())
		screen.shows("")
		screen.Choose("a", true)
		screen.shows("check a [a/one.md a/b/two.md] false")
		screen.SetWhen(SidecarOldVersionsWhenWeek)
		screen.source.set(func(source *testOldVersionsSource) { source.acting = screen.Stop })
		screen.Delete("c1", "a", "")
		if snapshot := screen.shows(`delete true c1 "a" false ""`); snapshot.Choice != nil || snapshot.Done == nil {
			t.Fatalf("the choice is %+v, done %+v", snapshot.Choice, snapshot.Done)
		}
		screen.Start()
		if snapshot := screen.shows("places"); snapshot.Folder == nil || snapshot.Choice != nil {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.member.leave()
		screen.Choose("a", true)
		snapshot := screen.shows("")
		if snapshot.Read.State != SidecarReadNotAllowed || snapshot.Places.Len() != 0 || snapshot.Folder != nil || snapshot.Done != nil || snapshot.Deletions.Len() != 0 {
			t.Fatalf("it is %+v", snapshot)
		}
	})
}
