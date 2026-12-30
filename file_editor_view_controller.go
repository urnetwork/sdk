//go:build !ios_extension && (!js || sidecar_page)

// One controller owns one screen and one enrollment. A single worker
// orders open, draft, save and leave. Fast local edits never wait on I/O.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"
)

// The app reads one fresh snapshot on a notification. No contents travel on the callback.
type FileEditorListener interface {
	OnFileEditorChanged()
}

// Methods provided by one verified SidecarFiles handle.
type fileViewAccess interface {
	valid() bool
	Card(string) (string, error)
	Open(string) (string, error)
	Status(string) (string, error)
	Draft(string, string) error
	Save(string, string, string) (string, error)
	Leave(string) error
	Discard(string) error
	Export(string, string) (string, error)
	ExportTo(string, string) (string, error)
}

// The same for files that aren't text, whose bytes and steps cross in the place of a text.
type fileViewDocuments interface {
	openDocument(requestJson string) (string, error)
	draftDocument(id string, change *fileViewChange) error
	saveDocument(id string, change *fileViewChange, choice string) (string, error)
}

var errFileNoDocuments = errors.New("only text can be changed here")

func fileViewDraft(source fileViewAccess, id string, unsaved *fileViewUnsaved) error {
	change, err := unsaved.draft()
	if err != nil {
		return err
	}
	if !change.isDocument {
		return source.Draft(id, change.text)
	}
	if documents, ok := source.(fileViewDocuments); ok {
		return documents.draftDocument(id, change)
	}
	return errFileNoDocuments
}

func fileViewSave(source fileViewAccess, id string, unsaved *fileViewUnsaved, choice string) (string, error) {
	change, choice, err := unsaved.save(choice)
	if err != nil {
		return "", err
	}
	if !change.isDocument {
		return source.Save(id, change.text, choice)
	}
	if documents, ok := source.(fileViewDocuments); ok {
		return documents.saveDocument(id, change, choice)
	}
	return "", errFileNoDocuments
}

// All inputs are captured before releasing the lock. Only the result touches live editor state.
type fileViewWork struct {
	check bool
	run   func(fileViewAccess) func(*fileViewEditor)
}

// A listener can subscribe more than once and close each subscription separately.
type fileViewSubscription struct{ listener FileEditorListener }

// The screen's state and actions. Close is terminal. The worker releases
// the exact opened session even when its answer arrived during Close.
type FileEditorViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	work   chan struct{}
	change chan struct{}
	// something else is looked for (file_editor_look.go)
	nameLook  chan struct{}
	wholeLook chan struct{}
	stateLock sync.Mutex
	started   bool
	closed    bool
	source    fileViewAccess
	editor    fileViewEditor
	queue     []fileViewWork
	version   int64
	// the version that the text of textOf came with
	textVersion int64
	textOf      int64
	listeners   []*fileViewSubscription
	// where copies for other apps are made, and the one that is out (file_document_elsewhere.go)
	elsewhereFolder string
	elsewhere       *fileViewCopy
}

// Bound to the owner lifetime. The native host attaches before Start.
func newFileEditorViewController(parent context.Context) *FileEditorViewController {
	ctx, cancel := context.WithCancel(parent)
	return &FileEditorViewController{ctx: ctx, cancel: cancel, work: make(chan struct{}, 1), change: make(chan struct{}, 1), nameLook: make(chan struct{}, 1), wholeLook: make(chan struct{}, 1)}
}

// Bind only once. Never substitute a new identity under a running editor.
func (self *FileEditorViewController) bind(source fileViewAccess) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if source == nil || self.source != nil || self.closed || self.ctx.Err() != nil {
		return false
	}
	self.source = source
	go self.run(source)
	go self.runLooks(source, self.nameLook, true)
	go self.runLooks(source, self.wholeLook, false)
	go self.notify()
	return true
}

// Resume publication and allow new actions.
func (self *FileEditorViewController) Start() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.started {
		return
	}
	self.started = true
	select {
	case self.work <- struct{}{}:
	default:
	}
	self.wakeLooks()
	self.publish()
}

// Pause publication while preserving the checkpoint and the editor for Start.
func (self *FileEditorViewController) Stop() {
	self.Checkpoint()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.started = false
}

// Release the worker and its native handles. No caller thread waits for a host.
func (self *FileEditorViewController) Close() {
	self.stateLock.Lock()
	if self.closed {
		self.stateLock.Unlock()
		return
	}
	self.closed = true
	self.listeners = nil
	self.queue = nil
	self.stateLock.Unlock()
	self.cancel()
}

// One coalesced change stream. All callbacks run outside controller locks.
func (self *FileEditorViewController) AddListener(listener FileEditorListener) Sub {
	row := &fileViewSubscription{listener: listener}
	self.stateLock.Lock()
	if !self.closed && listener != nil {
		self.listeners = append(self.listeners, row)
	}
	self.stateLock.Unlock()
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.listeners = slices.DeleteFunc(self.listeners, func(item *fileViewSubscription) bool { return item == row })
	})
}

// Read the complete view in a single call. A revoked handle never exposes cached contents.
func (self *FileEditorViewController) GetSnapshot() *FileEditorSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.started || self.ctx.Err() != nil {
		return &FileEditorSnapshot{Version: self.version, Json: "{}"}
	}
	return self.editor.snapshot(self.version)
}

// Called with the lock held. All listeners share the same current version.
func (self *FileEditorViewController) publish() {
	self.version++
	if self.textOf != self.editor.textRevision {
		self.textOf, self.textVersion = self.editor.textRevision, self.version
	}
	select {
	case self.change <- struct{}{}:
	default:
	}
}

// Serialize even reentrant callbacks and coalesce redundant changes.
func (self *FileEditorViewController) notify() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.change:
			self.stateLock.Lock()
			listeners := slices.Clone(self.listeners)
			live := self.started && !self.closed
			self.stateLock.Unlock()
			if live {
				for _, item := range listeners {
					item.listener.OnFileEditorChanged()
				}
			}
		}
	}
}

// A single foreground action may follow a single background checkpoint.
func (self *FileEditorViewController) queueWork(work fileViewWork) {
	if work.check {
		self.editor.checking = true
	} else {
		self.editor.Busy = true
		self.editor.Failed = false
		self.publish()
	}
	self.queue = append(self.queue, work)
	select {
	case self.work <- struct{}{}:
	default:
	}
}

// Validate both sides of a blocking operation. A stale Open is retained
// only long enough to release that particular orphaned session.
func (self *FileEditorViewController) run(source fileViewAccess) {
	defer self.release(source)
	for {
		self.stateLock.Lock()
		if self.closed || self.ctx.Err() != nil {
			self.stateLock.Unlock()
			return
		}
		if len(self.queue) > 0 {
			op := self.queue[0]
			self.queue[0] = fileViewWork{}
			self.queue = self.queue[1:]
			self.stateLock.Unlock()
			if !source.valid() {
				self.revoke()
				return
			}
			apply := op.run(source)
			live := source.valid()
			self.stateLock.Lock()
			if op.check {
				self.editor.checking = false
			} else {
				self.editor.Busy = false
			}
			apply(&self.editor)
			if held := self.elsewhere; held != nil && (self.editor.Revision == nil || self.editor.Revision.Path != held.of) {
				self.dropElsewhere()
			}
			if op.check && self.editor.checkAgain {
				self.editor.checkAgain = false
				// also after Stop, which counts on it. A save that began meanwhile takes the edits itself
				if live && !self.closed && self.editor.pending && !self.editor.Busy {
					self.checkpoint()
				}
			}
			if !live {
				self.editor.pending = false
				self.started = false
				self.stateLock.Unlock()
				self.revoke()
				return
			}
			if !self.closed {
				self.publish()
			}
			self.stateLock.Unlock()
			continue
		}
		var interval time.Duration
		if file := self.editor.Revision; file != nil && file.DraftIntervalMillis > 0 && self.started {
			interval = time.Duration(file.DraftIntervalMillis) * time.Millisecond
		}
		self.stateLock.Unlock()
		var timer <-chan time.Time
		if interval > 0 {
			timer = time.After(interval)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.work:
		case <-timer:
			self.Checkpoint()
		}
	}
}

// Clear stale contents before telling the UI to dismiss. Never checkpoint after losing authority.
func (self *FileEditorViewController) revoke() {
	self.stateLock.Lock()
	self.version++
	self.started = false
	listeners := slices.Clone(self.listeners)
	self.stateLock.Unlock()
	self.Close()
	for _, item := range listeners {
		item.listener.OnFileEditorChanged()
	}
}

// Pending work is preserved only on the exact original enrollment.
func (self *FileEditorViewController) release(source fileViewAccess) {
	self.Close()
	self.stateLock.Lock()
	editor := self.editor
	self.editor = fileViewEditor{}
	self.source = nil
	self.dropElsewhere()
	self.stateLock.Unlock()
	if file := editor.Revision; file != nil {
		if editor.pending && source.valid() {
			_ = fileViewDraft(source, file.SessionId, editor.change())
		}
		_ = source.Leave(file.SessionId)
	}
}

// With the lock held, admit only actions on the current visible screen.
func (self *FileEditorViewController) ready() bool {
	return self.started && !self.closed && self.ctx.Err() == nil && self.source != nil && !self.editor.Busy
}

// The core answered for another file than the card's.
var errFileViewMismatch = errors.New("the file changed since its card")

// A failed observation preserves the previous authorized state. It says what
// failed, a FileEditorAct* value.
func fileViewFailed(act string, err error) func(*fileViewEditor) {
	return func(editor *fileViewEditor) {
		editor.fail(act, err)
	}
}

// Select from a person's slash command or a verified file link.
func (self *FileEditorViewController) Show(words, agent string, exact bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ready() && self.editor.Revision == nil {
		self.cards(fileViewSelect(words, agent, exact))
	}
}

// Opens a file at one of its lines, from 1, from a place that names both: an
// error of a build. It opens only when the path names one file that has no draft;
// otherwise the card is shown as it is now, for the person to choose, and what
// they choose opens at that line.
func (self *FileEditorViewController) ShowLine(path string, agent string, line int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.ready() || self.editor.Revision != nil || path == "" {
		return
	}
	target := fileViewSelect(path, agent, true)
	self.editor = fileViewEditor{fileViewState: fileViewState{Selection: &target}, textRevision: self.editor.textRevision, line: line}
	data, _ := json.Marshal(target)
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		raw, err := source.Card(string(data))
		cards := newFileViewCards([]byte(raw), "")
		if err != nil || cards == nil {
			return fileViewFailed(FileEditorActFind, err)
		}
		if cards.cards.Len() == 1 {
			if card := cards.cards.Get(0); card.Key == target.Path && card.DraftIds.Len() == 0 {
				return fileViewOpen(source, target, "")
			}
		}
		return func(editor *fileViewEditor) {
			editor.Cards = json.RawMessage(raw)
			editor.cards = cards
		}
	}})
}

// Opens the person's draft of a file, from a place that names both. It opens only
// when the path still names one file with that one draft; otherwise the card is
// shown as it is now, for the person to choose.
func (self *FileEditorViewController) ShowDraft(path string, agent string, draftId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.ready() || self.editor.Selection != nil || path == "" || draftId == "" {
		return
	}
	target := fileViewSelect(path, agent, true)
	self.editor = fileViewEditor{fileViewState: fileViewState{Selection: &target}, textRevision: self.editor.textRevision}
	data, _ := json.Marshal(target)
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		raw, err := source.Card(string(data))
		cards := newFileViewCards([]byte(raw), "")
		if err != nil || cards == nil {
			return fileViewFailed(FileEditorActFind, err)
		}
		if cards.cards.Len() == 1 {
			card, drafts := cards.cards.Get(0), 0
			for i := range card.DraftIds.Len() {
				if card.DraftIds.Get(i) == draftId {
					drafts += 1
				}
			}
			if card.Key == target.Path && drafts == 1 {
				draft := target
				draft.DraftId = draftId
				return fileViewOpen(source, draft, "")
			}
		}
		return func(editor *fileViewEditor) {
			editor.Cards = json.RawMessage(raw)
			editor.cards = cards
		}
	}})
}

// Retry, search within the selected scope or switch to a names-only list. The last
// answer stays while it looks (Reading).
func (self *FileEditorViewController) Search(words string, namesOnly bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.ready() || self.editor.Revision != nil || self.editor.Selection == nil {
		return
	}
	target := *self.editor.Selection
	if words != "" {
		target.More = target.More && target.Path == "" && target.Query == words
		target.Path, target.Query, target.DraftId = "", words, ""
	}
	// what stands is the same search's, which a second failure doesn't take away
	again := words == "" && target.NamesOnly == namesOnly
	target.NamesOnly = namesOnly
	self.look(&fileViewLook{target: target, isNamed: again})
}

// Paths and names are shown only after the actual core reply was validated.
func (self *FileEditorViewController) cards(target fileViewSelection) {
	self.editor = fileViewEditor{fileViewState: fileViewState{Selection: &target}, textRevision: self.editor.textRevision}
	if target.Query == "" && target.Path == "" {
		self.publish()
		return
	}
	data, _ := json.Marshal(target)
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		raw, err := source.Card(string(data))
		var result struct {
			Cards []json.RawMessage `json:"cards"`
		}
		if err != nil || json.Unmarshal([]byte(raw), &result) != nil || result.Cards == nil {
			return fileViewFailed(FileEditorActFind, err)
		}
		return func(editor *fileViewEditor) {
			editor.Cards = json.RawMessage(raw)
			editor.cards = newFileViewCards(editor.Cards, target.Query)
		}
	}})
}

// A listed name still needs a fresh card. Open only a current card or one of its authorized drafts.
func (self *FileEditorViewController) Choose(path, draftId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	editor := &self.editor
	if !self.ready() || editor.Selection == nil || editor.Revision != nil || path == "" {
		return
	}
	type choice struct {
		Path     string   `json:"path"`
		DraftIds []string `json:"draft_ids"`
	}
	var result struct {
		Cards   []choice `json:"cards"`
		Deleted []choice `json:"deleted"`
	}
	if json.Unmarshal(editor.Cards, &result) != nil {
		return
	}
	for _, card := range slices.Concat(result.Cards, result.Deleted) {
		if card.Path != path || draftId != "" && !slices.Contains(card.DraftIds, draftId) {
			continue
		}
		target := *editor.Selection
		target.Path, target.Query, target.DraftId, target.More = path, "", draftId, false
		if target.NamesOnly {
			target.NamesOnly = false
			self.cards(target)
		} else {
			self.open(target)
		}
		return
	}
}

// Accept no mismatched session, including on status and conflict updates.
func fileViewReply(raw, session string) *fileViewRevision {
	answer := &fileViewRevision{}
	if json.Unmarshal([]byte(raw), answer) != nil || answer.SessionId == "" || session != "" && answer.SessionId != session {
		return nil
	}
	return answer
}

// Replace only the matching editor. A reload retains the native cursor.
func (self *FileEditorViewController) open(target fileViewSelection) {
	var old string
	if file := self.editor.Revision; file != nil {
		old = file.SessionId
	}
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		return fileViewOpen(source, target, old)
	}})
}

// Opens target in place of the session old, "" for none.
func fileViewOpen(source fileViewAccess, target fileViewSelection, old string) func(*fileViewEditor) {
	data, _ := json.Marshal(target)
	open := source.Open
	if documents, ok := source.(fileViewDocuments); ok {
		open = documents.openDocument
	}
	raw, err := open(string(data))
	file := fileViewReply(raw, "")
	if err != nil || file == nil {
		return fileViewFailed(FileEditorActOpen, err)
	}
	if file.Path != target.Path || file.Version == "" {
		if file.SessionId != old {
			_ = source.Leave(file.SessionId)
		}
		return fileViewFailed(FileEditorActOpen, nil)
	}
	if old != "" && old != file.SessionId {
		_ = source.Leave(old)
	}
	file.openDocument()
	return func(editor *fileViewEditor) {
		document := file.document
		file.document = nil
		if document != nil && editor.Revision != nil && editor.Revision.Path == file.Path {
			document.follow(editor.document)
		}
		cursor := editor.Cursor
		if 0 < editor.line {
			cursor = fileCursor(file.Text[:fileLineStart(file.Text, editor.line)])
		}
		*editor = fileViewEditor{
			fileViewState: fileViewState{Selection: &target, Revision: file, Cursor: cursor, Waiter: file.Waiter, Dirty: file.State == "draft" || file.State == "waiting"},
			document:      document,
			textRevision:  editor.textRevision,
		}
		editor.reset(file.Text)
	}
}

// Commit an IME edit. The first modification takes the writer hold immediately.
func (self *FileEditorViewController) Edit(text string, cursor int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	first := !self.editor.Dirty && text != self.editor.buffer.text()
	if self.ready() && self.editor.edit(text, cursor) {
		self.publish()
		if first {
			self.checkpoint()
		}
	}
}

// Replay one reversible replacement.
func (self *FileEditorViewController) History(forward bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ready() && self.editor.history(forward) {
		self.publish()
	}
}

// Search the currently held text without another file read.
func (self *FileEditorViewController) Find(query string, advance bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ready() && self.editor.Revision != nil {
		self.editor.find(query, advance)
		self.publish()
	}
}

// Resolve edits the suggested merge in a separate buffer. Other decisions
// may only be applied to the conflict currently on screen.
func (self *FileEditorViewController) Save(choice string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	editor := &self.editor
	if !self.ready() || editor.Revision == nil || !editor.Dirty || editor.Revision.ReadOnly != "" {
		return
	}
	if editor.Conflict != nil {
		switch choice {
		case "resolve":
			if editor.document != nil && !editor.document.isText() {
				// there is no text of both to change by hand
				return
			}
			editor.reset(editor.Conflict.Text)
			editor.Conflict = nil
			editor.resolving = true
			self.publish()
			return
		case "mine", "theirs", "copy":
		default:
			return
		}
	} else if choice != "" {
		return
	} else if editor.resolving {
		choice = "resolve"
	}
	id, unsaved := editor.Revision.SessionId, editor.change()
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		raw, err := fileViewSave(source, id, unsaved, choice)
		answer := fileViewReply(raw, id)
		if unsaved.change.isDocument {
			answer.compareDocument(unsaved)
		} else {
			answer.compare(unsaved.change.text)
		}
		if err != nil || answer == nil {
			return fileViewFailed(FileEditorActSave, err)
		}
		answer.openDocument()
		return func(editor *fileViewEditor) {
			if !editor.saved(answer) {
				editor.fail(FileEditorActSave, nil)
			}
		}
	}})
}

// Hands the saved file to the app's picker, a SidecarFileHost.
func (self *FileEditorViewController) Export(share bool) {
	action := "export"
	if share {
		action = "share"
	}
	self.export(func(source fileViewAccess, id string) error {
		_, err := source.Export(id, action)
		return err
	})
}

// Writes the saved file to path, which the person picked in the app's own
// dialog and agreed to replace where a file stands there. The copy is whole or
// not made at all.
func (self *FileEditorViewController) ExportTo(path string) {
	if path == "" {
		return
	}
	self.export(func(source fileViewAccess, id string) error {
		_, err := source.ExportTo(id, path)
		return err
	})
}

// Disclosure never exports an unsaved buffer.
func (self *FileEditorViewController) export(send func(source fileViewAccess, id string) error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	editor := &self.editor
	if !self.ready() || editor.Revision == nil || editor.Dirty || editor.Conflict != nil {
		return
	}
	id := editor.Revision.SessionId
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		err := send(source, id)
		return func(editor *fileViewEditor) {
			if err != nil {
				editor.fail(FileEditorActExport, err)
			}
		}
	}})
}

// Shares or exports a file the editor can't take from its card on screen, whose bytes go whole (DESIGN-COMPUTE §39.14).
// The session opened for it shows no editor and ends with the picker. A card that offers no such act does nothing.
func (self *FileEditorViewController) HandOver(path string, share bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	editor := &self.editor
	if !self.ready() || editor.Selection == nil || editor.Selection.NamesOnly || editor.Revision != nil || path == "" {
		return
	}
	type fileCard struct {
		Path     string `json:"path"`
		HandOver bool   `json:"hand_over"`
	}
	var result struct {
		Cards []fileCard `json:"cards"`
	}
	if json.Unmarshal(editor.Cards, &result) != nil || !slices.Contains(result.Cards, fileCard{Path: path, HandOver: true}) {
		return
	}
	target := *editor.Selection
	target.Path, target.Query, target.DraftId, target.More, target.HandOver = path, "", "", false, true
	data, _ := json.Marshal(target)
	action := "export"
	if share {
		action = "share"
	}
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		raw, err := source.Open(string(data))
		file := fileViewReply(raw, "")
		if err != nil || file == nil {
			return fileViewFailed(FileEditorActExport, err)
		}
		if file.Path == path && file.Version != "" {
			_, err = source.Export(file.SessionId, action)
		} else {
			err = errFileViewMismatch
		}
		// leaving tries once more to record a copy that left, so what it answers counts too
		if leaveErr := source.Leave(file.SessionId); err == nil {
			err = leaveErr
		}
		return func(editor *fileViewEditor) {
			if err != nil {
				editor.fail(FileEditorActExport, err)
			}
		}
	}})
}

// Keep the editor visible if its last checkpoint fails.
func (self *FileEditorViewController) Back(discard bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.ready() {
		return
	}
	editor := &self.editor
	if editor.Revision == nil {
		*editor = fileViewEditor{textRevision: editor.textRevision}
		self.publish()
		return
	}
	id, unsaved, pending := editor.Revision.SessionId, editor.change(), editor.pending
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		if discard {
			if err := source.Discard(id); err != nil {
				return fileViewFailed(FileEditorActLeave, err)
			}
		} else {
			if pending {
				if err := fileViewDraft(source, id, unsaved); err != nil {
					return fileViewFailed(FileEditorActDraft, err)
				}
			}
			if err := source.Leave(id); err != nil {
				return fileViewFailed(FileEditorActLeave, err)
			}
		}
		return func(editor *fileViewEditor) { *editor = fileViewEditor{textRevision: editor.textRevision} }
	}})
}

// A foreground transition can flush earlier than the server-selected interval.
func (self *FileEditorViewController) Checkpoint() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ready() {
		self.checkpoint()
	}
}

// Do not erase edits made while a checkpoint was in flight. A waiting
// conflict keeps the personal copy and the server's proposal separately.
func (self *FileEditorViewController) checkpoint() {
	editor := &self.editor
	if editor.Revision == nil {
		return
	}
	if editor.checking {
		// what was edited since that one began goes with the next
		editor.checkAgain = true
		return
	}
	id, pending, epoch := editor.Revision.SessionId, editor.pending, editor.editEpoch
	var unsaved *fileViewUnsaved
	if pending || editor.Revision.State == "waiting" {
		unsaved = editor.change()
	}
	self.queueWork(fileViewWork{check: true, run: func(source fileViewAccess) func(*fileViewEditor) {
		var draftErr error
		if pending {
			draftErr = fileViewDraft(source, id, unsaved)
		}
		var answer *fileViewRevision
		if source.valid() {
			if raw, err := source.Status(id); err == nil {
				answer = fileViewReply(raw, id)
				if unsaved == nil {
					answer.compare("")
				} else if !unsaved.change.isDocument {
					answer.compare(unsaved.change.text)
				}
			}
		}
		return func(editor *fileViewEditor) {
			if editor.Revision == nil || editor.Revision.SessionId != id {
				return
			}
			if draftErr != nil {
				editor.fail(FileEditorActDraft, draftErr)
			} else if editor.editEpoch == epoch {
				editor.pending = false
			}
			if answer == nil {
				return
			}
			editor.Waiter = answer.Waiter
			if editor.Busy || editor.pending || editor.Conflict != nil || editor.resolving || editor.editEpoch != epoch {
				return
			}
			waiting := editor.Revision.State == "waiting" && !pending
			if waiting && answer.State == "draft" {
				editor.Revision.State = "draft"
				return
			}
			if waiting && answer.State == "conflict" {
				editor.saved(answer)
				return
			}
			if !editor.Dirty && answer.State == "changed" || waiting && answer.State != "waiting" && answer.Version != editor.Revision.Version {
				target := *editor.Selection
				target.Path, target.DraftId = editor.Revision.Path, ""
				if self.ready() {
					self.open(target)
				}
			}
		}
	}})
}
