//go:build sidecar_alone

package alone

// kept_test.go -- the work of a session that has ended and is only in its folder on this device: the page Unsaved work, and
// `ur threads unsaved`.

import (
	"slices"
	"strings"
)

type kept struct {
	app  *App
	page *View
	// the one folder, by the page's key or ur's id, and its one repository
	folder    string
	directory string
}

// The one folder that is kept, whose repository says what becomes of it: "pushes" or "stays".
func (self *App) OpenKept(way string) *kept {
	self.t.Helper()
	made := &kept{app: self}
	if self.ur != nil {
		words := map[string]string{"pushes": "Ready to push: ", "stays": "Only in this folder"}[way]
		self.awaitShown("work that isn't saved", func(shown string) bool {
			for _, line := range strings.Split(shown, "\n") {
				if id, _, found := strings.Cut(line, "  "); found && id != "" && strings.Contains(line, ", left ") {
					made.folder = id
				}
			}
			return made.folder != "" && strings.Contains(shown, words)
		}, "threads", "unsaved")
		made.directory = "notes"
		return made
	}
	open := self.Open("LeftOpen")
	open.Await("work that isn't saved", func(page Snapshot) bool { return page.Text("kept_id") == "kept" && page.Number("kept_count") == 1 })
	open.Close()
	made.page = self.Open("Kept")
	made.page.Await("the folder", func(page Snapshot) bool {
		folders := page.List("folders")
		if len(folders) != 1 || folders[0].Bool("busy") {
			return false
		}
		repositories := folders[0].List("repositories")
		if len(repositories) != 1 || repositories[0].Text("way_id") != way || repositories[0].Number("commit_count") != 1 {
			return false
		}
		made.folder, made.directory = folders[0].Text("key"), repositories[0].Text("directory")
		return true
	})
	return made
}

// The person looks at the push of the folder's commits, sees each of shows in it, and says yes or no.
func (self *kept) Push(yes bool, shows ...string) {
	self.app.t.Helper()
	if self.page == nil {
		answer, end := "n", "nothing was pushed"
		if yes {
			answer, end = "y", "Pushed "
		}
		shown := self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: answer}}, "threads", "unsaved", "push", self.folder, "--repo="+self.directory)
		for _, words := range append(shows, end) {
			if !strings.Contains(shown, words) {
				self.app.t.Fatalf("ur's push of unsaved work doesn't say %q: %s", words, shown)
			}
		}
		return
	}
	self.page.Act("ReviewPush", self.folder, self.directory)
	push := self.page.Await("the push to look at", func(page Snapshot) bool { return page.Text("act_id") == "" && page.at("push") != nil })
	for _, words := range shows {
		if !push.shows(words) {
			self.app.t.Errorf("%s asks for a push and doesn't show %q: %s", self.app.Name, words, push)
		}
	}
	if !yes {
		self.page.Act("ClosePush")
		self.page.Await("the folder again", func(page Snapshot) bool { return page.at("push") == nil })
		return
	}
	self.page.Act("SendPush", push.Text("push.digest"))
	end := self.page.Await("the end of the push", func(page Snapshot) bool { return page.Text("act_id") == "" && page.Text("notice_id") != "" })
	if end.Text("notice_id") != "pushed" || !end.Bool("notice_folder_gone") {
		self.app.t.Fatalf("%s doesn't push what isn't saved: %s", self.app.Name, end)
	}
}

func (self *kept) Delete() {
	self.app.t.Helper()
	if self.page == nil {
		if shown := self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "threads", "unsaved", "delete", self.folder); !strings.Contains(shown, "nothing changed") {
			self.app.t.Fatalf("ur's no deletes a folder: %s", shown)
		}
		self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "threads", "unsaved", "delete", self.folder)
		return
	}
	self.page.Act("DeleteFolder", self.folder)
	self.page.Await("the folder's end", func(page Snapshot) bool {
		return page.Text("notice_id") == "deleted" && !slices.ContainsFunc(page.List("folders"), func(folder Snapshot) bool { return folder.Text("key") == self.folder })
	})
}

func (self *kept) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}

func (self *App) requireEverythingSaved() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("threads", "unsaved"); !strings.Contains(shown, "Everything is saved.") {
			self.t.Fatalf("ur still keeps a folder: %s", shown)
		}
		return
	}
	open := self.Open("LeftOpen")
	defer open.Close()
	open.Await("nothing that isn't saved", func(page Snapshot) bool { return page.Text("kept_id") == "none" })
}
