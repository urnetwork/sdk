//go:build !ios_extension && (!js || sidecar_page)

package sdk

// file_editor_look.go -- looking for files while the person types (T43): the names at
// each letter, and the whole answer, with sessions, contents and mail, once the typing
// rests. Neither locks the screen, and what stands stays until something newer does.
//
// The two are asked for apart, so a slow whole answer holds back no letter. Only the
// newest words' answers are shown.

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// How long no letter is typed before the whole answer is asked for.
const fileLookRest = 400 * time.Millisecond

// What is looked for now. Its answers count only while it is the editor's.
type fileViewLook struct {
	target fileViewSelection
	// the names are asked for first
	typed bool
	// when the whole answer is asked for
	at time.Time
	// its names stand, or an earlier answer of the same search, under the controller's lock
	isNamed bool
}

// The words as they are typed, for each letter. The names that fit stand at once, and
// the whole answer once the typing rests: Reading is true until then.
func (self *FileEditorViewController) Type(words string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.ready() || self.editor.Revision != nil {
		return
	}
	target := fileViewSelection{}
	if held := self.editor.Selection; held != nil {
		if held.Path == "" && held.Query == words && !held.NamesOnly && !self.editor.Failed {
			// a field may say the same twice
			return
		}
		target = *held
	}
	target.Path, target.Query, target.DraftId, target.NamesOnly, target.More = "", words, "", false, false
	self.look(&fileViewLook{target: target, typed: true, at: time.Now().Add(fileLookRest)})
}

// Looks for the same again, in the repos too whose names this device put away (AwayCount),
// and reads those names for it, which may take a while: SearchingMore is true until then.
// What was found stands meanwhile, and stays when they can't be read; Search with no words
// tries that again. Other words are looked for in what the device keeps, as before.
func (self *FileEditorViewController) SearchMore() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.ready() || !self.editor.canSearchMore() {
		return
	}
	target := *self.editor.Selection
	target.More = true
	self.look(&fileViewLook{target: target, isNamed: true})
}

// Whether something is left that SearchMore looks in, and nothing is looked for now.
func (self *fileViewEditor) canSearchMore() bool {
	return self.Selection != nil && self.Revision == nil && self.look == nil && self.cards != nil && 0 < self.cards.awayCount
}

// With the lock held, looks for something else. The last answer stays until its own is here.
func (self *FileEditorViewController) look(look *fileViewLook) {
	editor := fileViewEditor{fileViewState: fileViewState{Selection: &look.target}, textRevision: self.editor.textRevision}
	if look.target.Path != "" || strings.TrimSpace(look.target.Query) != "" {
		editor.look = look
		editor.Cards, editor.cards = self.editor.Cards, self.editor.cards
	}
	self.editor = editor
	self.publish()
	self.wakeLooks()
}

func (self *FileEditorViewController) wakeLooks() {
	for _, wake := range []chan struct{}{self.nameLook, self.wholeLook} {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// Asks for one of the two answers of what is looked for, one at a time.
func (self *FileEditorViewController) runLooks(source fileViewAccess, wake chan struct{}, names bool) {
	var asked *fileViewLook
	for self.ctx.Err() == nil {
		self.stateLock.Lock()
		look := self.editor.look
		if !self.started || self.closed || look == asked || names && look != nil && !look.typed {
			look = nil
		}
		self.stateLock.Unlock()
		var rest <-chan time.Time
		if look != nil {
			wait := time.Until(look.at)
			if names || wait <= 0 {
				asked = look
				if !self.answerLook(source, look, names) {
					return
				}
				continue
			}
			rest = time.After(wait)
		}
		select {
		case <-self.ctx.Done():
		case <-wake:
		case <-rest:
		}
	}
}

// False once the member is another.
func (self *FileEditorViewController) answerLook(source fileViewAccess, look *fileViewLook, names bool) bool {
	target := look.target
	target.Typing = names
	data, _ := json.Marshal(target)
	if !source.valid() {
		self.revoke()
		return false
	}
	raw, err := source.Card(string(data))
	cards := newFileViewCards([]byte(raw), target.Query)
	if !source.valid() {
		self.stateLock.Lock()
		self.editor.pending = false
		self.stateLock.Unlock()
		self.revoke()
		return false
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	editor := &self.editor
	if self.closed || editor.look != look || names && (err != nil || cards == nil) {
		// something newer is looked for, or a file is open; what can't be read the whole answer says
		return true
	}
	if names {
		look.isNamed = true
	} else {
		editor.look = nil
	}
	if err == nil && cards != nil {
		editor.Cards, editor.cards = json.RawMessage(raw), cards
	} else {
		if !look.isNamed {
			// they are another search's
			editor.Cards, editor.cards = nil, nil
		}
		editor.fail(FileEditorActFind, err)
	}
	self.publish()
	return true
}

// Who changed a file, as the view has it: a FileEditorBy* value, a name and a device.
// Without a name nobody is named.
func fileViewChanged(by string, writer string, device string) (string, string, string) {
	writer, device = sidecarShownText(writer), sidecarShownText(device)
	switch {
	case by == FileEditorByYou:
		return by, "", device
	case (by == FileEditorByAgent || by == FileEditorByPerson) && writer != "":
		return by, writer, device
	}
	return "", "", ""
}

func fileViewChangedNow(changedSeconds int64) bool {
	return changedSeconds != 0 && time.Since(time.Unix(changedSeconds, 0)).Abs() < time.Minute
}

// Where text has one of the words that were looked for, each at a word's start: start
// and end pairs in UTF-16.
func fileViewMarks(text string, words string) *IntList {
	marks := NewIntList()
	patterns := strings.Fields(words)
	slices.SortFunc(patterns, func(a string, b string) int { return len(b) - len(a) })
	for i, word := range patterns {
		patterns[i] = regexp.QuoteMeta(word)
	}
	if len(patterns) == 0 {
		return marks
	}
	pattern, err := regexp.Compile("(?i)" + strings.Join(patterns, "|"))
	if err != nil {
		return marks
	}
	offset, units := 0, 0
	for _, place := range pattern.FindAllStringIndex(text, -1) {
		if before, _ := utf8.DecodeLastRuneInString(text[:place[0]]); unicode.IsLetter(before) || unicode.IsDigit(before) {
			continue
		}
		start := units + fileCursor(text[offset:place[0]])
		offset, units = place[1], start+fileCursor(text[place[0]:place[1]])
		marks.Add(start)
		marks.Add(units)
	}
	return marks
}
