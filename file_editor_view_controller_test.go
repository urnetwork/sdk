//go:build !ios_extension && (!js || sidecar_page)

// Drive the same public actions as the device screen. The blocking
// channels force stale replies without sleeps or timing assumptions.
package sdk

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A fresh editor with a native cursor in a multibyte line.
func testFileViewEditor(text string) *fileViewEditor {
	file := &fileViewRevision{SessionId: "held", Text: text, Path: "a.md", EditByteCount: 128}
	return &fileViewEditor{fileViewState: fileViewState{Revision: file}, buffer: newFileViewBuffer(text)}
}

// A pair of Unicode values that share leading UTF-8 bytes cannot
// leave a partial rune in history. The search wraps in UTF-16 units.
func TestFileEditorViewHistoryAndFind(t *testing.T) {
	file := testFileViewEditor("😀 é é")
	if !file.edit("😄 ê é", 6) || !file.history(false) || file.buffer.text() != "😀 é é" || !file.history(true) || file.buffer.text() != "😄 ê é" {
		t.Fatal("history")
	}
	file.find("É", false)
	if file.Matches != 1 || file.Cursor != 5 {
		t.Fatalf("selection %d %d", file.Matches, file.Cursor)
	}
	file.find("É", true)
	if file.Cursor != 5 {
		t.Fatal("wrap")
	}
	file.Revision.ReadOnly = "binary"
	if file.edit("replacement", 0) || file.history(false) {
		t.Fatal("read-only edit")
	}
}

// A proposed resolution remains separate from the original personal text.
func TestFileEditorViewConflict(t *testing.T) {
	file := testFileViewEditor("base")
	file.edit("mine", 4)
	if file.saved(&fileViewRevision{SessionId: "other", State: "saved"}) {
		t.Fatal("wrong session")
	}
	if !file.saved(&fileViewRevision{SessionId: "held", State: "conflict", Text: "merge"}) || file.buffer.text() != "mine" || file.editable() {
		t.Fatal("lost conflict")
	}
	if !file.saved(&fileViewRevision{SessionId: "held", State: "waiting", Text: "mine"}) || !file.Dirty || file.pending {
		t.Fatal("waiting")
	}
	file.edit("newer", 5)
	if file.Revision.State != "draft" || !file.pending {
		t.Fatal("stale waiting save")
	}
}

// The slash command cannot change the selected host or agent via text.
func TestFileEditorViewSelection(t *testing.T) {
	words := fileViewSelect("some words", "local", false)
	link := fileViewSelect("ur://test.example/docs/a", "local", true)
	file := fileViewSelect("a.md", "local", false)
	if words.Query != "some words" || words.AgentId != "local" || link.AgentId != "local" || link.Host != "" || file.Path != "a.md" || file.AgentId != "local" {
		t.Fatal("scope")
	}
}

// All interactions that can change externally held state go through these barriers.
type testFileView struct {
	revoked    atomic.Bool
	failLeave  atomic.Bool
	opening    chan struct{}
	allowOpen  chan struct{}
	drafts     chan string
	allowDraft chan struct{}
	leaves     chan string
	exports    atomic.Int32
	changed    chan struct{}
	// the answer of Card in place of a.md, for a case of its own
	cards atomic.Pointer[string]
	// the text of a.md, "base" while none is set
	text atomic.Value
}

// Start with no queued user operations.
func newTestFileView(t *testing.T) (*FileEditorViewController, *testFileView) {
	source := &testFileView{opening: make(chan struct{}, 1), allowOpen: make(chan struct{}), drafts: make(chan string, 2), allowDraft: make(chan struct{}), leaves: make(chan string, 2), changed: make(chan struct{}, 1)}
	view := newFileEditorViewController(t.Context())
	t.Cleanup(view.Close)
	if !view.bind(source) || view.bind(source) {
		t.Fatal("view rebound")
	}
	view.AddListener(source)
	view.Start()
	view.Show("a.md", "agent", true)
	source.wait(t, view, func(state *fileViewState) bool { return len(state.Cards) > 0 })
	return view, source
}

// Read the authoritative snapshot on every notification, including coalesced changes.
func (self *testFileView) wait(t *testing.T, view *FileEditorViewController, done func(*fileViewState) bool) *fileViewState {
	t.Helper()
	for {
		var state fileViewState
		snapshot := view.GetSnapshot()
		if err := json.Unmarshal([]byte(snapshot.Json), &state); err != nil {
			t.Fatal(err)
		}
		if done(&state) {
			return &state
		}
		select {
		case <-self.changed:
		case <-t.Context().Done():
			t.Fatal("view canceled")
		}
	}
}

// Test observations deliberately use a single-slot notification.
func (self *testFileView) OnFileEditorChanged() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// Current sign-in for both halves of a call.
func (self *testFileView) valid() bool { return !self.revoked.Load() }

// Only a.md is an authorized preview.
func (self *testFileView) Card(string) (string, error) {
	if cards := self.cards.Load(); cards != nil {
		return *cards, nil
	}
	return `{"cards":[{"path":"a.md"}]}`, nil
}

// Opens the file that is asked for. The guest can answer after sign-out.
func (self *testFileView) Open(request string) (string, error) {
	asked := fileViewSelection{}
	if err := json.Unmarshal([]byte(request), &asked); err != nil {
		return "", err
	}
	self.opening <- struct{}{}
	<-self.allowOpen
	text, ok := self.text.Load().(string)
	if !ok {
		text = "base"
	}
	path, _ := json.Marshal(asked.Path)
	quoted, _ := json.Marshal(text)
	return `{"session_id":"opened","path":` + string(path) + `,"text":` + string(quoted) + `,"edit_byte_count":256,"version":"1","state":"opened"}`, nil
}

// The newer status must not replace a pending change.
func (self *testFileView) Status(string) (string, error) {
	return `{"session_id":"opened","state":"changed","version":"2","waiter":"writer"}`, nil
}

// The test controls when the write becomes durable.
func (self *testFileView) Draft(id, text string) error {
	self.drafts <- text
	<-self.allowDraft
	return nil
}

// A save that races another writer.
func (self *testFileView) Save(id, text, choice string) (string, error) {
	if choice == "resolve" {
		return `{"session_id":"opened","state":"saved","version":"2","path":"a.md","text":"final"}`, nil
	}
	return `{"session_id":"opened","state":"conflict","version":"2","path":"a.md","text":"merge"}`, nil
}

// Discard ends this handle.
func (self *testFileView) Discard(string) error { return nil }

// A failed release is retriable.
func (self *testFileView) Leave(id string) error {
	self.leaves <- id
	if self.failLeave.Load() {
		return errors.New("unavailable")
	}
	return nil
}

// Count actual deliveries to the picker.
func (self *testFileView) Export(string, string) (string, error) { self.exports.Add(1); return "", nil }

func (self *testFileView) ExportTo(string, string) (string, error) {
	self.exports.Add(1)
	return "", nil
}

// Open the authorized card and reach the same ready state as the app.
func (self *testFileView) open(t *testing.T, view *FileEditorViewController) {
	close(self.allowOpen)
	view.Choose("a.md", "")
	<-self.opening
	self.wait(t, view, func(state *fileViewState) bool { return state.Revision != nil })
}

// A checkpoint for an earlier edit cannot clear a newer one, or expose it through Share.
func TestFileEditorViewCheckpointAndLeave(t *testing.T) {
	view, source := newTestFileView(t)
	source.open(t, view)
	view.Edit("first", 5)
	if <-source.drafts != "first" {
		t.Fatal("first edit")
	}
	view.Edit("second", 6)
	view.Export(true)
	close(source.allowDraft)
	state := source.wait(t, view, func(state *fileViewState) bool { return state.Waiter == "writer" })
	if state.Text != "second" || !state.Dirty || state.CanExport || source.exports.Load() != 0 {
		t.Fatal("stale draft reply")
	}
	source.failLeave.Store(true)
	view.Back(false)
	if <-source.drafts != "second" || <-source.leaves != "opened" {
		t.Fatal("unsaved last edit")
	}
	state = source.wait(t, view, func(state *fileViewState) bool { return state.Failed })
	if state.Text != "second" {
		t.Fatal("failed leave hid text")
	}
	source.failLeave.Store(false)
	view.Back(false)
	source.wait(t, view, func(state *fileViewState) bool { return state.Selection == nil })
}

// A checkpoint that is asked for while one is on its way comes after it, with the edits since. An app asks as it goes to
// the background, and may not run again before the next one.
func TestFileEditorViewCheckpointWhileOneIsOnItsWay(t *testing.T) {
	view, source := newTestFileView(t)
	source.open(t, view)
	view.Edit("first", 5)
	if <-source.drafts != "first" {
		t.Fatal("first edit")
	}
	view.Edit("second", 6)
	view.Checkpoint()
	close(source.allowDraft)
	select {
	case text := <-source.drafts:
		if text != "second" {
			t.Fatalf("the draft is %q", text)
		}
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the last edit isn't in the draft")
	}
}

// Resolve is an editable choice, never an immediate save of merge markers.
func TestFileEditorViewResolve(t *testing.T) {
	view, source := newTestFileView(t)
	source.open(t, view)
	close(source.allowDraft)
	view.Edit("mine", 4)
	view.Save("")
	state := source.wait(t, view, func(state *fileViewState) bool { return state.Conflict != nil })
	if state.Text != "mine" || state.Editable || state.CanExport {
		t.Fatal("conflict state")
	}
	view.Save("resolve")
	view.Edit("final", 5)
	view.Save("")
	state = source.wait(t, view, func(state *fileViewState) bool { return state.CanExport })
	if state.Dirty || state.Text != "final" {
		t.Fatal("resolved")
	}
}

// Revoke after a request was sent but before its bytes returned.
func TestFileEditorViewMemberChanged(t *testing.T) {
	view, source := newTestFileView(t)
	view.Choose("unlisted.md", "")
	if view.GetSnapshot().Json == "{}" {
		t.Fatal("unexpected close")
	}
	view.Choose("a.md", "")
	<-source.opening
	source.revoked.Store(true)
	close(source.allowOpen)
	if <-source.leaves != "opened" || view.GetSnapshot().Json != "{}" {
		t.Fatal("stale editor visible")
	}
}

// The app cannot begin a new export with an old member handle.
func TestFileEditorViewMemberBeforeExport(t *testing.T) {
	view, source := newTestFileView(t)
	source.open(t, view)
	source.revoked.Store(true)
	view.Export(false)
	if <-source.leaves != "opened" || source.exports.Load() != 0 || view.GetSnapshot().Json != "{}" {
		t.Fatal("stale export")
	}
}

// A listed picture that no editor takes beside a note that one does. It notes what the screen asks of the core.
type testFileHandOver struct {
	*testFileView
	stateLock sync.Mutex
	asked     []string
	exportErr error
	leaveErr  error
	other     bool
}

func (self *testFileHandOver) ask(what string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asked = append(self.asked, what)
}

// What was asked since the last look.
func (self *testFileHandOver) take() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	asked := self.asked
	self.asked = nil
	return asked
}

func (self *testFileHandOver) Card(string) (string, error) {
	return `{"cards":[{"path":"map.png","hand_over":true,"open_in":"vim","open_on":"laptop"},{"path":"a.md"}]}`, nil
}

func (self *testFileHandOver) Open(request string) (string, error) {
	self.ask("open " + request)
	path := "map.png"
	if self.other {
		path = "other.png"
	}
	return `{"session_id":"handed","path":"` + path + `","read_only":"Can't be edited here yet","version":"1","state":"opened"}`, nil
}

func (self *testFileHandOver) Export(id, action string) (string, error) {
	self.ask(action + " " + id)
	return "", self.exportErr
}

func (self *testFileHandOver) Leave(id string) error {
	self.ask("leave " + id)
	return self.leaveErr
}

// Share and Export on the card of a file the editor can't take open it for that alone and leave it, with no editor on
// screen. Any other card, and a name in a list, offers neither (DESIGN-COMPUTE 39.14).
func TestFileEditorViewHandsOverFromTheCard(t *testing.T) {
	source := &testFileHandOver{testFileView: &testFileView{changed: make(chan struct{}, 1)}}
	view := newFileEditorViewController(t.Context())
	t.Cleanup(view.Close)
	if !view.bind(source) {
		t.Fatal("the screen took no source")
	}
	view.AddListener(source)
	view.Start()
	view.Show("map.png", "agent", true)
	source.wait(t, view, func(state *fileViewState) bool { return len(state.Cards) > 0 })
	idle := func(state *fileViewState) bool { return !state.Busy }
	const open = `open {"path":"map.png","agent_id":"agent","hand_over":true}`
	refused, lost := errors.New("the copy could not be made"), errors.New("the record is away")
	for _, c := range []struct {
		share               bool
		exportErr, leaveErr error
		other               bool
		asked               []string
		fails               bool
	}{
		{share: true, asked: []string{open, "share handed", "leave handed"}},
		{asked: []string{open, "export handed", "leave handed"}},
		{share: true, exportErr: refused, asked: []string{open, "share handed", "leave handed"}, fails: true},
		{leaveErr: lost, asked: []string{open, "export handed", "leave handed"}, fails: true},
		{other: true, asked: []string{open, "leave handed"}, fails: true},
	} {
		source.exportErr, source.leaveErr, source.other = c.exportErr, c.leaveErr, c.other
		view.HandOver("map.png", c.share)
		state := source.wait(t, view, idle)
		if asked := source.take(); !slices.Equal(asked, c.asked) || state.Failed != c.fails {
			t.Errorf("a hand-over asked for %q and shows a failure %t, want %q and %t", asked, state.Failed, c.asked, c.fails)
		}
		if state.Revision != nil || state.Selection == nil || state.Selection.HandOver || len(state.Cards) == 0 {
			t.Errorf("a hand-over left the screen at %+v", state)
		}
	}
	view.HandOver("a.md", true)
	view.HandOver("unlisted.png", true)
	view.Search("", true)
	source.wait(t, view, func(state *fileViewState) bool { return !state.Busy && len(state.Cards) > 0 })
	view.HandOver("map.png", true)
	if asked := source.take(); len(asked) != 0 {
		t.Errorf("a card that offers no hand-over asked for %q", asked)
	}
}

// Leave no editor or worker reachable from the device after a screen
// closes, even if the native host reports its disposal twice.
func TestCloseConcreteFileEditorViewControllerReleasesOwnership(t *testing.T) {
	manager := newViewControllerManager(t.Context(), nil)
	defer manager.Close()
	view := manager.OpenFileEditorViewController()
	if !manager.openedViewControllers[view] {
		t.Fatal("editor never registered")
	}
	manager.CloseFileEditorViewController(view)
	manager.CloseFileEditorViewController(view)
	manager.CloseFileEditorViewController(nil)
	if len(manager.openedViewControllers) != 0 || view.ctx.Err() == nil {
		t.Fatal("closed editor remained owned")
	}
}
