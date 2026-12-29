//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"slices"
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

// The record says of a copy what the page did with it, and nothing before it did.
func TestFileEditorPageSaysWhatBecameOfACopy(t *testing.T) {
	for _, one := range []struct {
		share  bool
		kind   string
		failed string
	}{
		{kind: "download"},
		{kind: "", failed: FileEditorActExport},
		{share: true, kind: "share"},
		// a browser without a sheet
		{share: true, kind: "download"},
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
		if now := view.pageSnapshotSince(0); now.Copy == nil || !now.View.Busy {
			t.Fatalf("a wrong answer was taken: %s", sidecarTestJson(t, now))
		}
		view.pageCopied(snapshot.Copy.File, one.kind)
		view.pageCopied(snapshot.Copy.File, "download")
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
		if !slices.Equal(kinds, []string{one.kind}) {
			t.Fatalf("the record has %q for %q", kinds, one.kind)
		}
		view.Close()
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
