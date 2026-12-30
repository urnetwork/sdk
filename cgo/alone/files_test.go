//go:build sidecar_alone

package alone

// files_test.go -- a file of an agent's, as its person finds, opens and changes it in the built-in editor: the apps' file
// screen, and in ur `ur open` in a terminal that has no other editor.

import (
	"io"
	"slices"
	"strings"
	"time"
)

type editor struct {
	bot *bot
	// the screen's text as it was typed, and its page or its terminal
	page     *View
	terminal *terminal
	path     string
}

// What ur's console writes once it has the whole terminal and reads each key.
const takesKeys = "\x1b[?2004h"

// Finds files by the person's words, and opens the one whose path ends in path. want is how many are found.
func (self *bot) FindFile(words string, want int, path string) *editor {
	self.app.t.Helper()
	made := &editor{bot: self, path: path}
	if self.app.ur != nil {
		// ur's console opens a file of the session it shows. "ur open" in a shell knows the folders that the person added, and
		// not the one in which an agent of theirs works
		made.terminal = self.app.Terminal("harness", "--agent="+self.name)
		made.terminal.Await(takesKeys)
		made.terminal.press("/open " + words + "\r")
		if 1 < want {
			made.terminal.Await("Open number ")
			made.terminal.Type(chosenNumber(made.terminal, path))
		}
		return made
	}
	made.page = self.app.Open("FileEditor")
	made.page.Act("Show", words, self.agentId, words == path)
	key := ""
	made.await("the files for "+words, func(file Snapshot, text string) bool {
		cards := file.List("cards")
		for _, card := range cards {
			if strings.HasSuffix(card.Text("path"), path) {
				key = card.Text("key")
			}
		}
		return !file.Bool("busy") && !file.Bool("reading") && len(cards) == want && key != ""
	})
	made.page.Act("Choose", key, "")
	return made
}

// The number before the line of a terminal's list that names path.
func chosenNumber(shown *terminal, path string) string {
	shown.stateLock.Lock()
	defer shown.stateLock.Unlock()
	for _, line := range slices.Backward(strings.Split(strings.ReplaceAll(string(shown.shown), "\r\n", "\n"), "\n")) {
		number, rest, found := strings.Cut(line, ". ")
		if fields := strings.Fields(rest); found && 0 < len(fields) && strings.HasSuffix(fields[0], path) {
			return number
		}
	}
	return "0"
}

// Opens the file that the agent's words name.
func (self *bot) OpenFile(path string) *editor {
	self.app.t.Helper()
	return self.FindFile(path, 1, path)
}

// The editor's state and its text. ur.io's page gets both at once.
func (self *editor) await(what string, is func(file Snapshot, text string) bool) {
	self.bot.app.t.Helper()
	self.page.Await(what, func(page Snapshot) bool {
		if view, ok := page.at("view").(map[string]any); ok {
			return is(view, page.Text("text"))
		}
		file, text := Snapshot{}, Snapshot{}
		self.page.Read("GetView", &file)
		self.page.Read("GetText", &text)
		return file.Number("text_revision") == text.Number("revision") && is(file, text.Text("text"))
	})
}

func (self *editor) AwaitText(text string) {
	self.bot.app.t.Helper()
	if self.terminal == nil {
		self.await(self.path+" with "+text, func(file Snapshot, now string) bool { return file.at("file") != nil && now == text })
		return
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		self.terminal.Await(line)
	}
}

// The person types words before the first one that is there.
func (self *editor) Type(words string) {
	self.bot.app.t.Helper()
	if self.terminal != nil {
		self.terminal.press(words)
		self.terminal.Await(strings.TrimSpace(words))
		return
	}
	revision, before := int64(0), ""
	self.await("a file to edit", func(file Snapshot, text string) bool {
		revision, before = int64(file.Number("text_revision")), text
		return file.Bool("editable")
	})
	self.page.Act("EditRange", revision, 0, 0, words, len(words))
	self.await("a change to save", func(file Snapshot, text string) bool { return file.Bool("can_save") && text == words+before })
}

// Save, up to what became of it: saved, merged, or changed by somebody else in between.
func (self *editor) Save(want string) {
	self.bot.app.t.Helper()
	if self.terminal != nil {
		self.terminal.press("\x13")
		if want == "conflict" {
			want = "Keep mine (m)"
		}
		self.terminal.Await(want)
		return
	}
	self.page.Act("Save", "")
	self.awaitSaved(want)
}

func (self *editor) awaitSaved(want string) {
	self.bot.app.t.Helper()
	self.await("the end of the save: "+want, func(file Snapshot, text string) bool {
		if file.Text("failed") != "" {
			self.bot.app.t.Fatalf("%s doesn't save %s: %s", self.bot.app.Name, self.path, file)
		}
		if want == "conflict" {
			return !file.Bool("busy") && file.at("conflict") != nil
		}
		return !file.Bool("busy") && file.at("conflict") == nil && file.Text("file.state") == want
	})
}

// The person's choice where both changed the same words: mine, theirs or copy.
func (self *editor) Decide(choice string) {
	self.bot.app.t.Helper()
	want := map[string]string{"mine": "saved", "theirs": "draft_kept", "copy": "copied"}[choice]
	if self.terminal != nil {
		self.terminal.Type(choice[:1])
		self.terminal.Await(want)
		return
	}
	self.page.Act("Save", choice)
	self.awaitSaved(want)
}

// An agent waits until the person has saved what they are writing.
func (self *editor) AwaitWaiter() {
	self.bot.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await("wants to change this file")
		return
	}
	self.await("the agent that wants to change the file", func(file Snapshot, text string) bool { return file.Text("waiter") != "" })
}

func (self *editor) Close() {
	self.bot.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
	if self.terminal != nil {
		select {
		case <-self.terminal.ended:
		case <-time.After(3 * time.Second):
			// nothing was saved: Esc leaves the editor. Ctrl-D leaves the console, which stands behind it
			self.terminal.press("\x1b")
			select {
			case <-self.terminal.ended:
			case <-time.After(3 * time.Second):
				self.terminal.press("\x04")
			}
			self.terminal.AwaitEnd()
		}
	}
}

// Keys that end no line.
func (self *terminal) press(keys string) {
	self.app.t.Helper()
	if _, err := io.WriteString(self.screen, keys); err != nil {
		self.app.t.Fatalf("%s: %v", self.name, err)
	}
}
