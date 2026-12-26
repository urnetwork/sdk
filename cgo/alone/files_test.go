//go:build sidecar_alone

package alone

// files_test.go -- a file of an agent's, as its person opens and changes it: the built-in editor in the apps, and in ur's own
// folder whatever the person edits text with.

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type editor struct {
	bot  *bot
	page *View
	path string
}

// Opens the file that the agent's words name.
func (self *bot) OpenFile(path string) *editor {
	self.app.t.Helper()
	made := &editor{bot: self, path: path}
	if self.app.ur != nil {
		return made
	}
	made.page = self.app.Open("FileEditor")
	made.page.Act("Show", path, self.agentId, true)
	return made
}

// The editor's state, which is a document of its own in its snapshot.
func (self *editor) await(what string, is func(file Snapshot) bool) {
	self.bot.app.t.Helper()
	self.page.Await(what, func(page Snapshot) bool {
		file := Snapshot{}
		if err := json.Unmarshal([]byte(page.Text("Json")), &file); err != nil {
			self.bot.app.t.Fatalf("the editor's state: %v", err)
		}
		return is(file)
	})
}

func (self *editor) AwaitText(text string) {
	self.bot.app.t.Helper()
	if self.page != nil {
		self.await(self.path+" with "+text, func(file Snapshot) bool { return file.Text("revision.path") != "" && file.Text("text") == text })
		return
	}
	content, err := os.ReadFile(filepath.Join(self.bot.app.directory, self.path))
	if err != nil || string(content) != text {
		self.bot.app.t.Fatalf("ur's %s is %q (%v), not %q", self.path, content, err, text)
	}
}

// The person writes text in the place of what was there, and saves.
func (self *editor) Save(text string) {
	self.bot.app.t.Helper()
	if self.page == nil {
		if err := os.WriteFile(filepath.Join(self.bot.app.directory, self.path), []byte(text), 0o600); err != nil {
			self.bot.app.t.Fatal(err)
		}
		return
	}
	self.await("a file to edit", func(file Snapshot) bool { return file.Bool("editable") })
	self.page.Act("Edit", text, len(text))
	self.await("a change to save", func(file Snapshot) bool { return file.Bool("can_save") && file.Text("text") == text })
	self.page.Act("Save", "")
	self.await("the saved file", func(file Snapshot) bool {
		return !file.Bool("busy") && !file.Bool("dirty") && file.Text("text") == text && file.Text("revision.state") != "draft"
	})
}

func (self *editor) Close() {
	self.bot.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}
