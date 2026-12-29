//go:build !ios_extension && (!js || sidecar_page)

// Shared file screen decisions. The editor keeps unsaved bytes and
// undo history in memory only. All native positions are UTF-16 offsets.
package sdk

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// One intent. Only a trusted picker may supply a host or draft.
type fileViewSelection struct {
	Path      string `json:"path,omitempty"`
	Query     string `json:"query,omitempty"`
	AgentId   string `json:"agent_id,omitempty"`
	Host      string `json:"host,omitempty"`
	DraftId   string `json:"draft_id,omitempty"`
	NamesOnly bool   `json:"names_only,omitempty"`
	// the names alone, while the words are typed
	Typing bool `json:"typing,omitempty"`
	// the repos too whose names this device put away. It holds for the same words, a list of all their names among them
	More bool `json:"more,omitempty"`
	// Opens a file the editor can't take for Share and Export alone. No selection on screen has it.
	HandOver bool `json:"hand_over,omitempty"`
}

// The caller supplies the current session. A repository URL means the same file in every session, and the session it is
// opened from still holds the open and the save.
func fileViewSelect(words, agent string, exact bool) fileViewSelection {
	value := strings.TrimSpace(words)
	if strings.HasPrefix(value, "ur://") {
		return fileViewSelection{Path: value, AgentId: agent}
	}
	dot := strings.LastIndexByte(value, '.')
	if exact || strings.Contains(value, "/") || dot >= 0 && dot < len(value)-1 && strings.IndexFunc(value, unicode.IsSpace) < 0 {
		return fileViewSelection{Path: value, AgentId: agent}
	}
	return fileViewSelection{Query: value, AgentId: agent}
}

// Retain the original wire snapshot, including human-readable reasons.
type fileViewRevision struct {
	SessionId           string `json:"session_id"`
	EditByteCount       int    `json:"edit_byte_count"`
	DraftIntervalMillis int64  `json:"draft_interval_millis"`
	ChangedBy           string `json:"changed_by,omitempty"`
	Writer              string `json:"writer,omitempty"`
	WriterDevice        string `json:"writer_device,omitempty"`
	ChangedSeconds      int64  `json:"changed_seconds,omitempty"`
	Waiter              string `json:"waiter,omitempty"`
	State               string `json:"state"`
	Path                string `json:"path"`
	Version             string `json:"version"`
	Text                string `json:"text"`
	ReadOnly            string `json:"read_only,omitempty"`
	// of a file that isn't text: its bytes, and what a draft has of it. The document has them once it is open
	Kind    string `json:"kind,omitempty"`
	Content []byte `json:"content,omitempty"`
	Steps   []byte `json:"steps,omitempty"`
	Edited  []byte `json:"edited,omitempty"`
	// of a conflict, for the typed view
	changes *SidecarDiffLineList
	// What a save made: the file's name, its version there and how much changed.
	Name          string   `json:"name,omitempty"`
	Location      string   `json:"location,omitempty"`
	VersionNumber uint64   `json:"version_number,omitempty"`
	AddedCount    int      `json:"added_count,omitempty"`
	RemovedCount  int      `json:"removed_count,omitempty"`
	Told          []string `json:"told,omitempty"`
	// the open file, until the editor has it
	document *fileViewDocument
}

// The full versioned state the apps draw. Text is unsaved and must never be persisted in a UI state bundle.
type FileEditorSnapshot struct {
	Version int64
	Json    string
}

// Opaque cards already carry the core's size, coverage and ACL decisions.
type fileViewState struct {
	Selection *fileViewSelection `json:"selection,omitempty"`
	Cards     json.RawMessage    `json:"cards,omitempty"`
	Revision  *fileViewRevision  `json:"revision,omitempty"`
	Conflict  *fileViewRevision  `json:"conflict,omitempty"`
	// set in a snapshot alone: the editor has it in its buffer
	Text       string `json:"text"`
	Cursor     int    `json:"cursor"`
	Query      string `json:"query"`
	Matches    int    `json:"matches"`
	Waiter     string `json:"waiter"`
	Busy       bool   `json:"busy"`
	Reading    bool   `json:"reading"`
	Failed     bool   `json:"failed"`
	Dirty      bool   `json:"dirty"`
	Editable   bool   `json:"editable"`
	Undo       bool   `json:"undo"`
	Redo       bool   `json:"redo"`
	CanSave    bool   `json:"can_save"`
	CanExport  bool   `json:"can_export"`
	CanDiscard bool   `json:"can_discard"`
	CanList    bool   `json:"can_list"`
	CanAdvance bool   `json:"can_advance"`
}

// One replacement at a rune boundary, never a complete second copy of the buffer.
type fileViewDelta struct {
	start  int
	before string
	after  string
}

// Keep the session's original version separate from conflict text.
type fileViewEditor struct {
	fileViewState
	buffer fileViewBuffer
	// nil for plain text
	document *fileViewDocument
	// how often the controller, and not the person's typing, changed the text
	textRevision int64
	// the line, from 1, that the file is opened at, 0 for where the cursor was
	line int
	// what is looked for and not all answered, nil for nothing
	look *fileViewLook
	// what of the state is made once, for the typed view
	cards        *fileViewCards
	failedAct    string
	offline      bool
	resolving    bool
	pending      bool
	checking     bool
	checkAgain   bool // a checkpoint was asked for while one was on its way
	editEpoch    uint64
	historyBytes int
	undo         []fileViewDelta
	redo         []fileViewDelta
}

// Button state follows the same admission predicates as the public actions.
func (self *fileViewEditor) snapshot(version int64) *FileEditorSnapshot {
	view := self.stateNow()
	view.Text = self.buffer.text()
	data, _ := json.Marshal(view)
	return &FileEditorSnapshot{Version: version, Json: string(data)}
}

// The state with what may be done in it, and without the text.
func (self *fileViewEditor) stateNow() *fileViewState {
	view := self.fileViewState
	view.Editable = self.editable()
	view.Reading = self.look != nil
	live := !view.Busy
	view.Undo = live && view.Editable && len(self.undo) > 0
	view.Redo = live && view.Editable && len(self.redo) > 0
	view.CanSave = live && self.isWritable() && view.Dirty
	if document := self.document; document != nil && !document.isText() {
		view.Editable = self.canEditDocument()
		view.Undo = live && self.isWritable() && document.canUndo()
		view.Redo = live && self.isWritable() && document.canRedo()
	}
	view.CanDiscard = live && view.Dirty
	view.CanExport = live && view.Revision != nil && !view.Dirty && view.Conflict == nil
	view.CanList = live && view.Selection != nil && !view.Selection.NamesOnly
	view.CanAdvance = live && view.Matches > 0
	return &view
}

// A conflict becomes editable only when the person chooses Resolve. A file that isn't text has none to type in.
func (self *fileViewEditor) editable() bool {
	return self.isWritable() && (self.document == nil || self.document.isText())
}

// Native selections count surrogate pairs as two positions.
func fileCursor(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

// Where a line starts, from 1, and the last line's start for one past the end.
func fileLineStart(text string, line int) int {
	start := 0
	for ; 1 < line; line -= 1 {
		end := strings.IndexByte(text[start:], '\n')
		if end < 0 {
			break
		}
		start += end + 1
	}
	return start
}

// Drop history after switching bases. The daemon retains the original conflict basis.
func (self *fileViewEditor) reset(text string) {
	self.buffer = newFileViewBuffer(text)
	self.textRevision += 1
	self.Cursor = min(self.Cursor, self.buffer.unitCount)
	self.Query, self.Matches = "", 0
	self.undo, self.redo = nil, nil
	self.historyBytes = 0
	self.editEpoch++
}

// Record one full IME commit, trimming matching prefixes and suffixes at rune boundaries.
func (self *fileViewEditor) edit(text string, cursor int) bool {
	if !self.editable() || self.Busy || !utf8.ValidString(text) {
		return false
	}
	if held := self.buffer.text(); held != text {
		start := 0
		for start < min(len(held), len(text)) && held[start] == text[start] {
			start++
		}
		for start > 0 && start < len(text) && !utf8.RuneStart(text[start]) {
			start--
		}
		end, next := len(held), len(text)
		for end > start && next > start && held[end-1] == text[next-1] {
			end--
			next--
		}
		for next < len(text) && !utf8.RuneStart(text[next]) {
			end++
			next++
		}
		self.replace(start, end, text[start:next])
	}
	self.Cursor = max(0, min(cursor, self.buffer.unitCount))
	return true
}

// Records one replacement of the person's, which undo takes back.
func (self *fileViewEditor) replace(start int, end int, text string) {
	item := fileViewDelta{start: start, before: self.buffer.replace(start, end, text), after: strings.Clone(text)}
	self.undo = append(self.undo, item)
	self.redo = nil
	self.historyBytes += len(item.before) + len(item.after)
	for self.historyBytes > self.Revision.EditByteCount && len(self.undo) > 1 {
		old := self.undo[0]
		self.historyBytes -= len(old.before) + len(old.after)
		self.undo[0] = fileViewDelta{}
		self.undo = self.undo[1:]
	}
	self.changed()
}

// Puts text in place of what is between two places counted in UTF-16, false for
// what can't be edited or for a place inside a character.
func (self *fileViewEditor) editRange(start int, end int, text string, cursor int) bool {
	if !self.editable() || self.Busy || end < start || !utf8.ValidString(text) {
		return false
	}
	startOffset, startFits := self.buffer.offsetOf(start)
	endOffset, endFits := self.buffer.offsetOf(end)
	if !startFits || !endFits {
		return false
	}
	if start < end || text != "" {
		self.replace(startOffset, endOffset, text)
	}
	self.Cursor = max(0, min(cursor, self.buffer.unitCount))
	return true
}

// Editing a waiting version creates a new checkpoint on the same editor.
func (self *fileViewEditor) changed() {
	if self.Revision.State == "waiting" {
		self.Revision.State = "draft"
	}
	self.Dirty, self.pending = true, true
	self.Query, self.Matches = "", 0
	self.editEpoch++
}

// Undo and redo are edits and must reach the draft, too.
func (self *fileViewEditor) history(forward bool) bool {
	if document := self.document; document != nil && !document.isText() {
		if !self.isWritable() || self.Busy || !document.history(forward) {
			return false
		}
		self.changed()
		return true
	}
	from, to := &self.undo, &self.redo
	if forward {
		from, to = to, from
	}
	if !self.editable() || self.Busy || len(*from) == 0 {
		return false
	}
	last := len(*from) - 1
	item := (*from)[last]
	(*from)[last] = fileViewDelta{}
	*from = (*from)[:last]
	*to = append(*to, item)
	old, next := item.after, item.before
	weight := len(old) + len(next)
	if forward {
		old, next = next, old
		self.historyBytes += weight
	} else {
		self.historyBytes -= weight
	}
	self.buffer.replace(item.start, item.start+len(old), next)
	self.textRevision += 1
	self.changed()
	self.Cursor = self.buffer.beforeUnitCount
	return true
}

// Literal, case-insensitive matches wrap once. Only the active selection is retained.
func (self *fileViewEditor) find(query string, advance bool) {
	self.Query, self.Matches = query, 0
	self.syncDocument()
	if self.document != nil && !self.document.showsText() {
		self.Matches = self.document.find(query, advance)
		return
	}
	if query == "" {
		return
	}
	pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return
	}
	text := self.buffer.text()
	offset, first, next := 0, -1, -1
	units := 0
	for offset < len(text) {
		match := pattern.FindStringIndex(text[offset:])
		if match == nil {
			break
		}
		position := units + fileCursor(text[offset:offset+match[0]])
		if first < 0 {
			first = position
		}
		if next < 0 && (position > self.Cursor || !advance && position == self.Cursor) {
			next = position
		}
		units += fileCursor(text[offset : offset+match[1]])
		offset += match[1]
		self.Matches++
	}
	if next >= 0 {
		self.Cursor = next
	} else if first >= 0 {
		self.Cursor = first
	}
}

// A response can only update the exact editor which submitted the save.
func (self *fileViewEditor) saved(answer *fileViewRevision) bool {
	if self.Revision == nil || answer == nil || answer.SessionId != self.Revision.SessionId {
		return false
	}
	switch answer.State {
	case "conflict":
		self.Conflict = answer
		return true
	case "saved", "merged", "copied", "draft_kept", "waiting":
		if answer.document != nil {
			answer.document.follow(self.document)
		}
		self.document, answer.document = answer.document, nil
		self.Revision = answer
		self.Conflict = nil
		self.resolving, self.pending = false, false
		self.Dirty = answer.State == "waiting"
		self.Waiter = answer.Waiter
		textRevision, isSame := self.textRevision, answer.Text == self.buffer.text()
		self.reset(answer.Text)
		if isSame {
			// the app has this text on its screen
			self.textRevision = textRevision
		}
		return true
	}
	return false
}
