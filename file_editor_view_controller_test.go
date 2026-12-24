//go:build !ios_extension

// Drive the same public actions as the device screen. The blocking
// channels force stale replies without sleeps or timing assumptions.
package sdk

import (
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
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
	if words.Query != "some words" || words.AgentId != "local" || link.AgentId != "" || link.Host != "" || file.Path != "a.md" || file.AgentId != "local" {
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

// The guest can answer after sign-out.
func (self *testFileView) Open(string) (string, error) {
	self.opening <- struct{}{}
	<-self.allowOpen
	if text, ok := self.text.Load().(string); ok {
		quoted, _ := json.Marshal(text)
		return `{"session_id":"opened","path":"a.md","text":` + string(quoted) + `,"edit_byte_count":256,"version":"1","state":"opened"}`, nil
	}
	return `{"session_id":"opened","path":"a.md","text":"base","edit_byte_count":256,"version":"1","state":"opened"}`, nil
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
