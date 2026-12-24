//go:build !ios_extension && !sidecar_page

package sdk

// file_editor_view.go -- the file screen's typed state (DESIGN-UI T43 to T46), for
// an app that keeps the text in its own text control. GetSnapshot's JSON, with the
// whole text in it, stays for an app that reads that.
//
//   - The app gives each change the person types as a range (EditRange), and reads
//     the text back (GetText) only when TextRevision rose: when a file opened, or
//     undo, a merge or a refused edit changed it.
//   - Every place in the text is counted in UTF-16.

import (
	"encoding/json"
	"strings"
)

// What failed last (FileEditorView.Failed), "" for nothing. Keep these untyped so
// gomobile exports them on every app platform.
const (
	// looking for a file, which Search with no words does again
	FileEditorActFind   = "find"
	FileEditorActOpen   = "open"
	FileEditorActDraft  = "draft"
	FileEditorActSave   = "save"
	FileEditorActExport = "export"
	FileEditorActLeave  = "leave"
)

// A file found, before it is opened. It is no permission to open or change it.
// Immutable.
type FileEditorCard struct {
	// for Choose
	Key string `json:"key"`
	// untrusted, all of it. Location is the device and folder it is in
	Name     string `json:"name"`
	Path     string `json:"path"`
	Location string `json:"location"`
	Preview  string `json:"preview"`
	// why it was found, and why it can only be read; "" for neither
	Why      string `json:"why"`
	ReadOnly string `json:"read_only"`
	// who wrote it last, and when; "" and 0 when not known
	Writer          string `json:"writer"`
	ChangedAtMillis int64  `json:"changed_at_millis"`
	ByteCount       int64  `json:"byte_count"`
	// the drafts of the person's that wait on this device, for Choose
	DraftIds *StringList `json:"draft_ids"`
}

type FileEditorCardList struct {
	exportedList[*FileEditorCard]
}

func NewFileEditorCardList() *FileEditorCardList {
	return &FileEditorCardList{
		exportedList: *newExportedList[*FileEditorCard](),
	}
}

// A file that a message names (T1, T43). Immutable.
type FileEditorNamed struct {
	// for Show, untrusted
	Path string `json:"path"`
	// nil for one named inside a sentence, which is a link alone
	Card *FileEditorCard `json:"card"`
}

type FileEditorNamedList struct {
	exportedList[*FileEditorNamed]
}

func NewFileEditorNamedList() *FileEditorNamedList {
	return &FileEditorNamedList{
		exportedList: *newExportedList[*FileEditorNamed](),
	}
}

// The file that is open. Immutable.
type FileEditorFile struct {
	// untrusted, all of it
	Path string `json:"path"`
	// why it can only be read, "" when it can be changed
	ReadOnly string `json:"read_only"`
	// what became of it: opened, draft, waiting, saved, merged, copied or draft_kept
	State string `json:"state"`
	// who wrote it last beside the person, and when; "" and 0 when not known
	Writer          string `json:"writer"`
	ChangedAtMillis int64  `json:"changed_at_millis"`
	// the most bytes that can be edited
	EditByteCount int64 `json:"edit_byte_count"`
}

// Someone changed the file while the person did, where the two can't be joined by
// themselves. Immutable.
type FileEditorConflict struct {
	// untrusted, who, and when; "" and 0 when not known
	Writer          string `json:"writer"`
	ChangedAtMillis int64  `json:"changed_at_millis"`
	// From the person's text to the other's: a line removed is the person's, one
	// added is the other's. What could be joined is in both. Empty when they differ in
	// what can't be seen alone
	Changes *SidecarDiffLineList `json:"changes"`
}

// The file screen, without the text. Immutable.
type FileEditorView struct {
	Version int64 `json:"version"`
	// nothing was asked for: there is no screen
	Closed bool `json:"closed"`

	// what is looked for: a path, or words; and whether names alone are listed
	Path      string `json:"path"`
	Words     string `json:"words"`
	NamesOnly bool   `json:"names_only"`
	// nil until they are read. More were found than are listed, and where was looked
	Cards     *FileEditorCardList `json:"cards"`
	MoreCount int                 `json:"more_count"`
	Coverage  *StringList         `json:"coverage"`

	// nil until a file opened, and without a conflict
	File     *FileEditorFile     `json:"file"`
	Conflict *FileEditorConflict `json:"conflict"`
	// rises when the text is not what the person typed: GetText has it then
	TextRevision int64 `json:"text_revision"`
	// where the controller put the cursor, with that text or a match
	Cursor int `json:"cursor"`

	// what Find looks for in the text, and how many times it is there
	Find       string `json:"find"`
	MatchCount int    `json:"match_count"`
	// an agent waits to change this file, untrusted; "" for none
	Waiter string `json:"waiter"`

	// an action is on its way
	Busy bool `json:"busy"`
	// a FileEditorAct* value, and whether it was for want of a connection
	Failed  string `json:"failed"`
	Offline bool   `json:"offline"`
	// there is something not saved
	Dirty bool `json:"dirty"`

	// what can be done now
	Editable   bool `json:"editable"`
	CanUndo    bool `json:"can_undo"`
	CanRedo    bool `json:"can_redo"`
	CanSave    bool `json:"can_save"`
	CanDiscard bool `json:"can_discard"`
	// share a copy, or save one
	CanExport bool `json:"can_export"`
	// look again with other words, and go to the next match
	CanSearch  bool `json:"can_search"`
	CanAdvance bool `json:"can_advance"`
}

// The text of a TextRevision. It is not saved: never keep it where the screen's
// state is kept.
type FileEditorText struct {
	Revision int64  `json:"revision"`
	Text     string `json:"text"`
	Cursor   int    `json:"cursor"`
}

// The state without the text. A revoked handle never exposes what it held.
func (self *FileEditorViewController) GetView() *FileEditorView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.started || self.ctx.Err() != nil {
		return &FileEditorView{Version: self.version, Closed: true, Coverage: NewStringList(), TextRevision: self.editor.textRevision}
	}
	return self.editor.view(self.version)
}

func (self *FileEditorViewController) GetText() *FileEditorText {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	text := &FileEditorText{Revision: self.editor.textRevision}
	if !self.closed && self.started && self.ctx.Err() == nil {
		text.Text = self.editor.buffer.text()
		text.Cursor = self.editor.Cursor
	}
	return text
}

// What the person typed: text in place of what is from start to end, in the text
// of textRevision with their changes since. One that can't be made raises
// TextRevision, so the app takes the controller's text again.
func (self *FileEditorViewController) EditRange(textRevision int64, start int, end int, text string, cursor int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.started || self.editor.Revision == nil || textRevision != self.editor.textRevision {
		// the app has another text to take already
		return
	}
	first := !self.editor.Dirty
	if !self.ready() || !self.editor.editRange(start, end, text, cursor) {
		self.editor.textRevision += 1
		self.publish()
		return
	}
	self.publish()
	if first && self.editor.Dirty {
		self.checkpoint()
	}
}

func (self *fileViewEditor) view(version int64) *FileEditorView {
	now := self.stateNow()
	view := &FileEditorView{
		Version: version, Closed: now.Selection == nil, Coverage: NewStringList(), TextRevision: self.textRevision, Cursor: now.Cursor,
		Find: now.Query, MatchCount: now.Matches, Waiter: sidecarShownText(now.Waiter), Busy: now.Busy, Dirty: now.Dirty, Editable: now.Editable && !now.Busy,
		CanUndo: now.Undo, CanRedo: now.Redo, CanSave: now.CanSave, CanDiscard: now.CanDiscard, CanExport: now.CanExport, CanSearch: now.CanList, CanAdvance: now.CanAdvance,
	}
	if now.Selection != nil {
		view.Path, view.Words, view.NamesOnly = sidecarShownText(now.Selection.Path), now.Selection.Query, now.Selection.NamesOnly
	}
	if now.Failed {
		view.Failed, view.Offline = self.failedAct, self.offline
	}
	if self.cards != nil {
		view.Cards, view.MoreCount, view.Coverage = self.cards.cards, self.cards.moreCount, self.cards.coverage
	}
	if file := now.Revision; file != nil {
		view.File = &FileEditorFile{
			Path: sidecarShownText(file.Path), ReadOnly: sidecarShownText(file.ReadOnly), State: file.State, Writer: sidecarShownText(file.Writer),
			ChangedAtMillis: 1000 * file.ChangedSeconds, EditByteCount: int64(file.EditByteCount),
		}
	}
	if conflict := now.Conflict; conflict != nil {
		view.Conflict = &FileEditorConflict{Writer: sidecarShownText(conflict.Writer), ChangedAtMillis: 1000 * conflict.ChangedSeconds, Changes: conflict.changes}
		if conflict.changes == nil {
			view.Conflict.Changes = NewSidecarDiffLineList()
		}
	}
	return view
}

func (self *fileViewEditor) fail(act string, err error) {
	self.Failed = true
	self.failedAct = act
	self.offline = err != nil && sidecarIsOffline(err)
}

// Compares a conflict with the person's text, which stays apart from it until they
// choose. It takes a moment for a long file, so the worker does it.
func (self *fileViewRevision) compare(text string) {
	if self != nil && self.State == "conflict" {
		self.changes = newSidecarLineDiff(sidecarShownText(text), sidecarShownText(fileConflictTheirs(self.Text)))
	}
}

// The other side of a merge the core marked (sidecar.fileEditorMerge), with all it
// could join. A text without whole marks is shown as it is.
func fileConflictTheirs(merged string) string {
	const (
		both   = iota
		mine   // up to the text opened
		opened // up to theirs
		theirs
	)
	side := both
	kept := strings.Builder{}
	for line := range strings.SplitAfterSeq(merged, "\n") {
		mark := strings.TrimRight(line, "\r\n")
		next := side
		switch {
		case side == both && mark == "<<<<<<< Mine":
			next = mine
		case side == mine && mark == "||||||| Opened":
			next = opened
		case side == opened && mark == "=======":
			next = theirs
		case side == theirs && mark == ">>>>>>> Theirs":
			next = both
		}
		if next == side && (side == both || side == theirs) {
			kept.WriteString(line)
		}
		side = next
	}
	if side != both {
		return merged
	}
	return kept.String()
}

// The cards of an answer, as the typed view has them.
type fileViewCards struct {
	cards     *FileEditorCardList
	moreCount int
	coverage  *StringList
}

func newFileViewCards(encoded []byte) *fileViewCards {
	var result struct {
		Cards []struct {
			Path           string   `json:"path"`
			Name           string   `json:"name"`
			Location       string   `json:"location"`
			Size           int64    `json:"size"`
			ChangedSeconds int64    `json:"changed_seconds"`
			Writer         string   `json:"writer"`
			Preview        string   `json:"preview"`
			Why            string   `json:"why"`
			ReadOnly       string   `json:"read_only"`
			DraftIds       []string `json:"draft_ids"`
		} `json:"cards"`
		More     int      `json:"more"`
		Coverage []string `json:"coverage"`
	}
	if json.Unmarshal(encoded, &result) != nil {
		return nil
	}
	cards := &fileViewCards{cards: NewFileEditorCardList(), moreCount: result.More, coverage: NewStringList()}
	for _, one := range result.Cards {
		card := &FileEditorCard{
			Key: one.Path, Name: sidecarShownText(one.Name), Path: sidecarShownText(one.Path), Location: sidecarShownText(one.Location),
			Preview: sidecarShownText(one.Preview), Why: sidecarShownText(one.Why), ReadOnly: sidecarShownText(one.ReadOnly),
			Writer: sidecarShownText(one.Writer), ChangedAtMillis: 1000 * one.ChangedSeconds, ByteCount: one.Size, DraftIds: NewStringList(),
		}
		card.DraftIds.addAll(one.DraftIds...)
		cards.cards.Add(card)
	}
	for _, place := range result.Coverage {
		cards.coverage.Add(sidecarShownText(place))
	}
	return cards
}

// The card of the one file that path names now, nil for none. The agent's folder
// is where a path that is no ur:// link starts.
func fileViewCardOf(read func(string) (string, error), path string, agentId string) *FileEditorCard {
	target := fileViewSelect(path, agentId, true)
	if !fileMentionHasPlace(target.Path, agentId) {
		return nil
	}
	data, _ := json.Marshal(target)
	raw, err := read(string(data))
	if err != nil {
		return nil
	}
	cards := newFileViewCards([]byte(raw))
	if cards == nil || cards.cards.Len() != 1 || cards.cards.Get(0).Key != target.Path {
		return nil
	}
	return cards.cards.Get(0)
}

// Whether path can be looked up: a link, or a path in an agent's folder.
func fileMentionHasPlace(path string, agentId string) bool {
	return path != "" && (agentId != "" || strings.HasPrefix(path, "ur://"))
}

// The most files that one message is given.
const fileNamedCount = 10

// The files that a message of an agent's names, in its order and each once. A
// path on a line of its own is a file only where one is found, and has its card.
// One inside a sentence is a link, which Show checks. Empty once the member left
// or the view closed. It asks the core, so call it off the main thread; it needs
// no Start.
func (self *FileEditorViewController) NamedFiles(text string, agentId string) *FileEditorNamedList {
	source := func() fileViewAccess {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.source
	}()
	named := NewFileEditorNamedList()
	mentions := FileMentions(text, fileNamedCount)
	if source == nil || mentions.Len() == 0 {
		return named
	}
	alone := map[string]bool{}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if inner, ok := strings.CutPrefix(line, "`"); ok {
			if inner, ok = strings.CutSuffix(inner, "`"); ok {
				line = strings.TrimSpace(inner)
			}
		}
		alone[line] = true
	}
	for _, path := range mentions.getAll() {
		if self.ctx.Err() != nil || !source.valid() {
			return NewFileEditorNamedList()
		}
		if !fileMentionHasPlace(path, agentId) {
			continue
		}
		if !alone[path] {
			named.Add(&FileEditorNamed{Path: path})
		} else if card := fileViewCardOf(source.Card, path, agentId); card != nil {
			named.Add(&FileEditorNamed{Path: path, Card: card})
		}
	}
	if self.ctx.Err() != nil || !source.valid() {
		return NewFileEditorNamedList()
	}
	return named
}

// The paths a message names, each once and at most limit: ur:// links, paths with
// a folder, and what stands in backquotes. Only a person follows one, and Show
// checks it as if they had typed it.
func FileMentions(text string, limit int) *StringList {
	mentions := NewStringList()
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		for i, part := range strings.Split(line, "`") {
			tokens := []string{part}
			if i%2 == 0 && (part != line || strings.ContainsFunc(part, fileMentionSpace)) {
				tokens = nil
				for _, token := range strings.FieldsFunc(part, fileMentionSpace) {
					token = strings.TrimRight(strings.TrimLeft(token, `(["`), `)],;."`)
					if strings.Contains(token, "/") && !strings.HasPrefix(token, "/") {
						tokens = append(tokens, token)
					}
				}
			}
			for _, token := range tokens {
				path := strings.TrimSpace(token)
				if limit <= mentions.Len() {
					return mentions
				}
				if fileMentionFits(path, line) && !mentions.Contains(path) {
					mentions.Add(path)
				}
			}
		}
	}
	return mentions
}

func fileMentionSpace(r rune) bool {
	return r == ' ' || r == '\t'
}

// Whether a path is one a message may name: inside its workspace, or a whole ur://
// link.
func fileMentionFits(path string, line string) bool {
	if path == "" || strings.HasPrefix(path, "/") || strings.HasPrefix(path, "-") || sidecarShownText(path) != path || strings.ContainsAny(path, "\n\t") {
		return false
	}
	name, isLink := strings.CutPrefix(path, "ur://")
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if strings.TrimSpace(part) == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return false
		}
	}
	if isLink {
		return 3 <= len(parts)
	}
	last := parts[len(parts)-1]
	hasEnding := strings.Contains(last, ".") && strings.TrimSpace(last[strings.LastIndexByte(last, '.')+1:]) != ""
	return !strings.ContainsAny(path, `:\`) && !(path == line && strings.ContainsFunc(path, fileMentionSpace)) && (1 < len(parts) || hasEnding)
}
