//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A daemon that has one file, notes/one.md, and the app that shows it.
type testFilesDaemon struct {
	testRecordingDaemon
	api *Api

	lock         sync.Mutex
	content      string
	destinations []*sidecar.FileDestination
	// what the person is to have pressed, Export where it is empty
	choice string
	// before an export's bytes are answered
	exporting func()
	// why the record takes no disclosure, nil where it does
	recordFailure error
	changed       chan struct{}
}

func newTestFilesDaemon(t *testing.T) (*Sidecar, *testFilesDaemon) {
	t.Helper()
	daemon := &testFilesDaemon{api: newTestViewMember(t).api, content: "what is saved", changed: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &Sidecar{ctx: ctx, cancel: cancel, remote: daemon}, daemon
}

func (self *testFilesDaemon) network() string { return credentialTestNetworkId }

func (self *testFilesDaemon) OnFileEditorChanged() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

func (self *testFilesDaemon) call(ctx context.Context, name string, params any, confirm bool, result any) error {
	_ = self.testRecordingDaemon.call(ctx, name, params, confirm, result)
	asked := params.(*sidecar.FileEditorCall)
	answer := result.(*sidecar.FileEditorAnswer)
	switch name {
	case "files.card":
		if asked.Path != "notes/one.md" || asked.AgentId != "helper" {
			return errors.New("no such file")
		}
		answer.Card = &sidecar.FileCardResult{Cards: []*sidecar.FileCard{{Path: asked.Path, Name: "one.md", Preview: "what"}}}
	case "files.open":
		answer.Editor = &sidecar.FileEditorResult{SessionId: "one", Path: asked.Path, Text: self.content, Version: "1", State: "opened", EditByteCount: 1024}
	case "files.export":
		if asked.Choice != cmp.Or(self.choice, "export") {
			return errors.New("not what was asked for")
		}
		if self.exporting != nil {
			self.exporting()
		}
		answer.Export = &sidecar.FileExportData{Name: "one.md", Ticket: "single-use", Content: []byte(self.content), Warning: sidecar.FileExportWarning}
	case "files.disclose":
		self.lock.Lock()
		defer self.lock.Unlock()
		if self.recordFailure != nil {
			return self.recordFailure
		}
		self.destinations = append(self.destinations, asked.Destination)
		if asked.Destination == nil {
			return sidecar.ErrFileExportCanceled
		}
		answer.Destination = asked.Destination
	}
	return nil
}

func (self *testFilesDaemon) disclosed() []*sidecar.FileDestination {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.destinations)
}

func (self *testFilesDaemon) wait(t *testing.T, view *FileEditorViewController, done func(now *FileEditorView) bool) *FileEditorView {
	t.Helper()
	for {
		now := view.GetView()
		if done(now) {
			return now
		}
		select {
		case <-self.changed:
		case <-time.After(20 * time.Second):
			t.Fatalf("the view stays %s", sidecarTestJson(t, now))
		}
	}
}

// The view of a member who opened the daemon's file.
func (self *testFilesDaemon) open(t *testing.T, owner *Sidecar) *FileEditorViewController {
	t.Helper()
	view := owner.OpenFileEditorViewController(self.api)
	if view == nil {
		t.Fatal("no file view for the member who is signed in")
	}
	t.Cleanup(view.Close)
	view.AddListener(self)
	view.Start()
	view.Show("notes/one.md", "helper", true)
	self.wait(t, view, func(now *FileEditorView) bool { return now.Cards != nil && !now.Busy })
	view.Choose("notes/one.md", "")
	self.wait(t, view, func(now *FileEditorView) bool { return now.File != nil && now.CanExport })
	return view
}

func requireTestFolder(t *testing.T, folder string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	// nil for an empty folder, as names is when none is given
	var found []string
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	connect.AssertEqual(t, found, names)
}

// The view is of one member and one Sidecar, and there is none without both.
func TestSidecarFileEditorIsTheMembers(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	connect.AssertEqual(t, owner.OpenFileEditorViewController(nil) == nil, true)
	connect.AssertEqual(t, (&Sidecar{ctx: t.Context()}).OpenFileEditorViewController(daemon.api) == nil, true)

	view := daemon.open(t, owner)
	connect.AssertEqual(t, view.GetText().Text, "what is saved")
	daemon.api.SetByJwt("")
	view.Save("")
	view.Find("saved", false)
	view.ExportTo(filepath.Join(t.TempDir(), "one.md"))
	daemon.wait(t, view, func(now *FileEditorView) bool { return now.Closed })
	connect.AssertEqual(t, view.GetText().Text, "")
	connect.AssertEqual(t, slices.Contains(daemon.calls(), "files.export"), false)
	connect.AssertEqual(t, owner.OpenFileEditorViewController(daemon.api) == nil, true)
}

func TestSidecarFileEditorEndsWithTheSidecar(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	view := daemon.open(t, owner)
	owner.cancel()
	connect.AssertEqual(t, view.GetView().Closed, true)
	connect.AssertEqual(t, view.NamedFiles("notes/one.md", "helper").Len(), 0)
	connect.AssertEqual(t, owner.OpenFileEditorViewController(daemon.api) == nil, true)
}

// A copy takes the place of the file that the person agreed to replace, whole,
// and its disclosure names no path.
func TestSidecarFileExportToAPath(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	view := daemon.open(t, owner)
	folder := t.TempDir()
	path := filepath.Join(folder, "copy.md")
	if err := os.WriteFile(path, []byte("an older and longer copy of it"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		view.ExportTo(path)
		now := daemon.wait(t, view, func(now *FileEditorView) bool { return !now.Busy })
		connect.AssertEqual(t, now.Failed, "")
		connect.AssertEqual(t, len(daemon.disclosed()), i+1)
	}
	connect.AssertEqual(t, daemon.disclosed()[0], &sidecar.FileDestination{Kind: "folder"})
	content, err := os.ReadFile(path)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, string(content), "what is saved")
	requireTestFolder(t, folder, "copy.md")
}

// Whatever stops a copy leaves what was there, and no disclosure of a copy that
// is not.
func TestSidecarFileExportThatFails(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	view := daemon.open(t, owner)
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "a folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a folder", "not there/copy.md"} {
		view.ExportTo(filepath.Join(folder, name))
		now := daemon.wait(t, view, func(now *FileEditorView) bool { return !now.Busy })
		connect.AssertEqual(t, now.Failed, FileEditorActExport)
	}
	// without a path nothing is asked for
	view.ExportTo("")
	connect.AssertEqual(t, view.GetView().Busy, false)
	connect.AssertEqual(t, daemon.disclosed(), []*sidecar.FileDestination{nil, nil})
	requireTestFolder(t, folder, "a folder")
}

// The member left while the file was on its way: its bytes go nowhere.
func TestSidecarFileExportAfterTheMemberLeft(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	view := daemon.open(t, owner)
	daemon.exporting = func() { daemon.api.SetByJwt("") }
	folder := t.TempDir()
	view.ExportTo(filepath.Join(folder, "copy.md"))
	daemon.wait(t, view, func(now *FileEditorView) bool { return now.Closed })
	requireTestFolder(t, folder)
	connect.AssertEqual(t, daemon.disclosed(), []*sidecar.FileDestination{nil})
}

// The app asks for the files of a message before it opens any.
func TestSidecarFileEditorNamesFilesUnstarted(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	view := owner.OpenFileEditorViewController(daemon.api)
	t.Cleanup(view.Close)
	named := view.NamedFiles("Done:\nnotes/one.md\nnotes/two.md\n", "helper")
	connect.AssertEqual(t, named.Len(), 1)
	connect.AssertEqual(t, named.Get(0).Card.Preview, "what")
	daemon.api.SetByJwt("")
	connect.AssertEqual(t, view.NamedFiles("notes/one.md", "helper").Len(), 0)
	connect.AssertEqual(t, len(daemon.calls()), 2)
}

// A long answer costs no more questions than the files it may name.
func TestSidecarNamedFilesOfALongMessage(t *testing.T) {
	owner, daemon := newTestFilesDaemon(t)
	view := owner.OpenFileEditorViewController(daemon.api)
	t.Cleanup(view.Close)
	var text strings.Builder
	for i := range 20000 {
		text.WriteString("notes/")
		text.WriteString(strings.Repeat("a", 1+i%40))
		text.WriteString(".md\n")
	}
	connect.AssertEqual(t, view.NamedFiles(text.String(), "helper").Len(), 0)
	connect.AssertEqual(t, len(daemon.calls()), fileNamedCount)
}
