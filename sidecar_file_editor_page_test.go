//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The file screen of ur.io over the daemon's one file, open.
func openTestPageFile(t *testing.T) (*FileEditorViewController, *testFilesDaemon, *sidecarPageFiles) {
	t.Helper()
	owner, daemon := newTestFilesDaemon(t)
	files := newSidecarPageFiles(defaultSidecarPageFilesSettings())
	view := newFileEditorViewController(owner.ctx)
	t.Cleanup(view.Close)
	if !view.bindPage(owner.Files(), newSidecarViewMember(owner, daemon.api), files.ofView()) {
		t.Fatal("the page's view did not open")
	}
	view.AddListener(daemon)
	view.Start()
	view.ShowLine("notes/one.md", "helper", 1)
	daemon.wait(t, view, func(now *FileEditorView) bool { return now.File != nil && now.CanExport })
	return view, daemon, files
}

// Waits until the copy that the page is about to download is recorded, or is there no more.
func awaitTestPageCopyEnd(t *testing.T, view *FileEditorViewController, daemon *testFilesDaemon) {
	t.Helper()
	daemon.wait(t, view, func(now *FileEditorView) bool {
		copy := view.pageSnapshotSince(0).Copy
		return copy == nil || copy.Recorded
	})
}

// The page is given the text once, and again only when it isn't what the person typed.
func TestFileEditorPageHasTheTextOnce(t *testing.T) {
	view, daemon, _ := openTestPageFile(t)
	first := view.pageSnapshotSince(0)
	if first.KeepText || first.Text != "what is saved" || first.View.File == nil || first.Copy != nil || first.View.Version != first.Version {
		t.Fatalf("the first snapshot is %s", sidecarTestJson(t, first))
	}
	view.EditRange(first.View.TextRevision, 0, 4, "This", 4)
	typed := view.pageSnapshotSince(first.Version)
	if typed.Version <= first.Version || !typed.KeepText || typed.Text != "" || !typed.View.Dirty || typed.View.TextRevision != first.View.TextRevision {
		t.Fatalf("after typing it is %s", sidecarTestJson(t, typed))
	}
	// a page that opens the view again has nothing
	if whole := view.pageSnapshotSince(0); whole.KeepText || whole.Text != "This is saved" {
		t.Fatalf("the whole snapshot is %s", sidecarTestJson(t, whole))
	}
	daemon.wait(t, view, func(now *FileEditorView) bool { return now.CanUndo })
	view.History(false)
	undone := view.pageSnapshotSince(typed.Version)
	if undone.KeepText || undone.Text != "what is saved" || undone.View.TextRevision <= first.View.TextRevision {
		t.Fatalf("after undo it is %s", sidecarTestJson(t, undone))
	}
	if again := view.pageSnapshotSince(undone.Version); !again.KeepText || again.Text != "" {
		t.Fatalf("the same again is %s", sidecarTestJson(t, again))
	}
	view.Close()
	if over := view.pageSnapshotSince(0); !over.View.Closed || over.Text != "" || over.View.File != nil {
		t.Fatalf("a closed view says %s", sidecarTestJson(t, over))
	}
}

// The record says of a copy what the page did with it, and nothing before it did. It has a download before the page starts it.
func TestFileEditorPageSaysWhatBecameOfACopy(t *testing.T) {
	for _, one := range []struct {
		share bool
		kind  string
		// what the record has
		told   string
		failed string
	}{
		{kind: "download", told: "download"},
		{kind: "", failed: FileEditorActExport},
		// the page couldn't take the copy
		{kind: "failed", failed: FileEditorActExport},
		{share: true, kind: "failed", failed: FileEditorActExport},
		{share: true, kind: "share", told: "share"},
		// a browser without a sheet
		{share: true, kind: "download", told: "download"},
		// the person closed the sheet
		{share: true, kind: ""},
	} {
		view, daemon, files := openTestPageFile(t)
		if one.share {
			daemon.choice = "share"
		}
		view.Export(one.share)
		daemon.wait(t, view, func(now *FileEditorView) bool { return view.pageSnapshotSince(0).Copy != nil })
		snapshot := view.pageSnapshotSince(0)
		if !snapshot.View.Busy || snapshot.Copy.Name != "one.md" || snapshot.Copy.Share != one.share || len(daemon.disclosed()) != 0 {
			t.Fatalf("while it waits it is %s, disclosed %s", sidecarTestJson(t, snapshot), sidecarTestJson(t, daemon.disclosed()))
		}
		if data, err := files.take(snapshot.Copy.File); err != nil || string(data) != "what is saved" {
			t.Fatalf("the page took %q, %v", data, err)
		}
		// neither another file nor another word ends the wait
		view.pageCopied("page-file-0", one.kind)
		view.pageCopied(snapshot.Copy.File, "folder")
		view.pageCopied(snapshot.Copy.File, "started")
		if now := view.pageSnapshotSince(0); now.Copy == nil || now.Copy.Recorded || !now.View.Busy {
			t.Fatalf("a wrong answer was taken: %s", sidecarTestJson(t, now))
		}
		view.pageCopied(snapshot.Copy.File, one.kind)
		view.pageCopied(snapshot.Copy.File, "download")
		if one.kind == "download" {
			awaitTestPageCopyEnd(t, view, daemon)
			recorded := view.pageSnapshotSince(0)
			if recorded.Copy == nil || recorded.Copy.File != snapshot.Copy.File || !recorded.View.Busy || len(daemon.disclosed()) != 1 {
				t.Fatalf("as the page may start the download it is %s, disclosed %s", sidecarTestJson(t, recorded), sidecarTestJson(t, daemon.disclosed()))
			}
			view.pageCopied(snapshot.Copy.File, "started")
		}
		now := daemon.wait(t, view, func(now *FileEditorView) bool { return !now.Busy })
		if now.Failed != one.failed || view.pageSnapshotSince(0).Copy != nil {
			t.Fatalf("after %q with share %t it is %s", one.kind, one.share, sidecarTestJson(t, now))
		}
		kinds := []string{}
		for _, destination := range daemon.disclosed() {
			if destination == nil {
				destination = &sidecar.FileDestination{}
			}
			kinds = append(kinds, destination.Kind)
		}
		if !slices.Equal(kinds, []string{one.told}) {
			t.Fatalf("the record has %q for %q", kinds, one.kind)
		}
		view.Close()
	}
}

// The Worker's heap has a budget (DESIGN.md §18.4), so a large file goes to the page without a copy on the way: what an
// export allocates beside the core's answer is less than the file once more.
func TestFileEditorPageHandsALargeFileOverWithoutACopy(t *testing.T) {
	view, daemon, files := openTestPageFile(t)
	defer view.Close()
	daemon.content = strings.Repeat("a line of the log\n", 8<<20/18)
	size := uint64(len(daemon.content))
	allocated := func() uint64 {
		stats := runtime.MemStats{}
		runtime.ReadMemStats(&stats)
		return stats.TotalAlloc
	}
	before := allocated()
	view.Export(false)
	daemon.wait(t, view, func(now *FileEditorView) bool { return view.pageSnapshotSince(0).Copy != nil })
	// the core's answer is one
	if used := allocated() - before; 2*size < used {
		t.Fatalf("handing over %d bytes allocated %d", size, used)
	}
	copy := view.pageSnapshotSince(0).Copy
	if data, err := files.take(copy.File); err != nil || string(data) != daemon.content {
		t.Fatalf("the page took %d bytes, %v", len(data), err)
	}
	view.pageCopied(copy.File, "download")
	awaitTestPageCopyEnd(t, view, daemon)
	view.pageCopied(copy.File, "started")
	if now := daemon.wait(t, view, func(now *FileEditorView) bool { return !now.Busy }); now.Failed != "" || len(daemon.disclosed()) != 1 {
		t.Fatalf("after the download it is %s, disclosed %s", sidecarTestJson(t, now), sidecarTestJson(t, daemon.disclosed()))
	}
}

// A browser says nothing of a download, so one that the record can't take doesn't start (DESIGN-COMPUTE §39.19): the
// page is never told to start it, and the screen says that no copy was made. The next one is asked for as ever.
func TestFileEditorPageStartsNoDownloadThatWasNotRecorded(t *testing.T) {
	view, daemon, files := openTestPageFile(t)
	defer view.Close()
	for _, hand := range []struct {
		choice string
		out    func()
	}{
		{choice: "export", out: func() { view.Export(false) }},
		// a browser without a sheet
		{choice: "share", out: func() { view.Export(true) }},
	} {
		for _, failure := range []error{errors.New("the record is full"), nil} {
			daemon.lock.Lock()
			daemon.choice, daemon.recordFailure = hand.choice, failure
			daemon.lock.Unlock()
			before := len(daemon.disclosed())
			hand.out()
			daemon.wait(t, view, func(now *FileEditorView) bool { return view.pageSnapshotSince(0).Copy != nil })
			file := view.pageSnapshotSince(0).Copy.File
			if _, err := files.take(file); err != nil {
				t.Fatal(err)
			}
			view.pageCopied(file, "download")
			awaitTestPageCopyEnd(t, view, daemon)
			copy, recorded := view.pageSnapshotSince(0).Copy, len(daemon.disclosed())-before
			if failure != nil {
				if copy != nil || recorded != 0 {
					t.Fatalf("%s: a copy that wasn't recorded is %s", hand.choice, sidecarTestJson(t, copy))
				}
			} else if copy == nil || recorded != 1 {
				t.Fatalf("%s: a recorded copy is %s, recorded %d times", hand.choice, sidecarTestJson(t, copy), recorded)
			}
			view.pageCopied(file, "started")
			now := daemon.wait(t, view, func(now *FileEditorView) bool { return !now.Busy })
			if failed := now.Failed == FileEditorActExport; failed != (failure != nil) || view.pageSnapshotSince(0).Copy != nil {
				t.Fatalf("%s: after %v it is %s", hand.choice, failure, sidecarTestJson(t, now))
			}
		}
	}
}

// A view that ends takes back the copy that nobody took.
func TestFileEditorPageEndsWithItsCopy(t *testing.T) {
	view, daemon, files := openTestPageFile(t)
	view.Export(false)
	daemon.wait(t, view, func(now *FileEditorView) bool { return view.pageSnapshotSince(0).Copy != nil })
	file := view.pageSnapshotSince(0).Copy.File
	source := view.source.(*fileViewPage)
	view.Close()
	for end := time.Now().Add(20 * time.Second); source.host.current() != nil; time.Sleep(time.Millisecond) {
		if end.Before(time.Now()) {
			t.Fatal("the copy still waits")
		}
	}
	if _, err := files.take(file); err == nil {
		t.Fatal("a copy outlived its view")
	}
	if destinations := daemon.disclosed(); slices.ContainsFunc(destinations, func(one *sidecar.FileDestination) bool { return one != nil }) {
		t.Fatalf("the record has %s", sidecarTestJson(t, destinations))
	}
	if _, err := (&fileViewPage{}).ExportTo("one", "/a"); err == nil {
		t.Fatal("a page wrote to a folder")
	}
}
