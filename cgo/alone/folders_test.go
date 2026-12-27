//go:build sidecar_alone

package alone

// folders_test.go -- who may change files in which folders of a repository, on its page Rules for folders and in ur
// (`ur evs rules`).

import (
	"slices"
	"strings"
)

// What the person reads before they make a rule, whatever the rule is.
const urReadsAll = "everybody with access can still read all of the repo"

// The repository's rules, once they were read.
func (self *App) openFolders(name string) (page *View, now Snapshot) {
	self.t.Helper()
	repoId := self.RepositoryId(name)
	page = self.Open("RepositoryFolders")
	page.Act("OpenPage", repoId, name)
	now = page.Await("the repository's rules for folders", func(page Snapshot) bool {
		return page.Text("key") == repoId && page.Text("read.state") == "content" && slices.Contains([]string{"free", "held"}, page.Text("state_id"))
	})
	if notes := now.Texts("note_ids"); len(notes) == 0 || notes[0] != "reads_all" {
		self.t.Errorf("%s doesn't say that everybody with access reads all of %s: %s", self.Name, name, now)
	}
	return page, now
}

// Asks giver for the right to change files in the repository, for a day, and gets it.
func (self *App) TakeWriting(giver *App, name string, reason string) {
	self.t.Helper()
	if self.ur != nil {
		repoId := ""
		self.Until("the repository in the Team's list", func() bool { repoId = self.urProject(name); return repoId != "" })
		if shown := self.UrAnswering([]typed{urYes}, "directory", "request", "repo:"+repoId, "--role=writer", "--for=24h", "--reason="+reason); !urRequestFiled.MatchString(shown) {
			self.t.Fatalf("ur doesn't ask: %s", shown)
		}
	} else {
		page := self.Open("TeamProjects")
		defer page.Close()
		project := page.Await("the repository in the Team's list", func(page Snapshot) bool { return page.Row("projects", "name", name).Bool("can_ask") }).Row("projects", "name", name)
		page.Act("StartAsk", project.Text("key"))
		ask := page.Await("the sheet", func(page Snapshot) bool { return page.Text("ask.state_id") == "edit" })
		page.Act("SetAskAccess", ask.Number("ask.id"), "writer")
		page.Act("SetAskReason", ask.Number("ask.id"), reason)
		page.Await("that it can be sent", func(page Snapshot) bool { return page.Bool("ask.can_send") && page.Text("ask.access_id") == "writer" })
		page.Act("SendAsk", ask.Number("ask.id"))
		page.Await("that it was sent", func(page Snapshot) bool {
			return page.at("ask") == nil && page.Row("projects", "name", name).Text("state_id") == "waiting"
		})
	}
	giver.AnswerAsking(self, name, reason, yes)
	self.AwaitRepository(name)
}

// Lets person change files only in folders. With yes false whoever makes the rule thinks better of it where they are asked:
// in ur, and in the sheet of a browser's key origin.
func (self *App) HoldToFolders(name string, person *App, yes bool, folders ...string) {
	self.t.Helper()
	if self.ur != nil {
		args := slices.Concat([]string{"evs", "rules", self.RepositoryId(name), "limit", "user:" + person.Address}, folders)
		if !yes {
			if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, args...); err != nil || !strings.Contains(shown, "nothing changed") {
				self.t.Fatalf("ur after a no: %v: %s", err, shown)
			}
			return
		}
		if shown := self.UrAnswering([]typed{urYes}, args...); !strings.Contains(shown, urReadsAll) || !strings.Contains(shown, "filed the set at position ") {
			self.t.Fatalf("ur makes no rule, or doesn't say who reads: %s", shown)
		}
		return
	}
	page, _ := self.openFolders(name)
	defer page.Close()
	page.Act("StartRule")
	sheet := page.Await("the sheet of a rule", func(page Snapshot) bool { return page.Text("sheet.state_id") == "edit" })
	if notes := sheet.Texts("sheet.note_ids"); len(notes) == 0 || notes[0] != "reads_all" {
		self.t.Errorf("%s makes a rule and doesn't say who reads: %s", self.Name, sheet)
	}
	chosen := sheet.Row("sheet.choices", "name", person.Address)
	if chosen.Text("kind_id") != "person" {
		self.t.Fatalf("%s offers no rule for %s: %s", self.Name, person.Address, sheet)
	}
	page.Act("SetWho", sheet.Number("sheet.id"), chosen.Text("key"))
	for _, folder := range folders {
		page.Act("AddFolder", sheet.Number("sheet.id"), folder)
	}
	page.Await("that it can be saved", func(page Snapshot) bool {
		return page.Bool("sheet.can_save") && slices.Equal(page.Texts("sheet.folders"), folders)
	})
	if !yes {
		asked := self.Person
		self.Person = func(ask Ask) bool { return false }
		defer func() { self.Person = asked }()
	}
	page.Act("SaveRule", sheet.Number("sheet.id"))
	end := page.Await("what became of the rule", func(page Snapshot) bool { return page.Text("sheet.state_id") == "failed" || page.at("notice") != nil })
	if yes && (end.at("sheet") != nil || end.Text("notice.error_id") != "") || !yes && end.Text("sheet.error_id") != "not_confirmed" {
		self.t.Fatalf("%s, answered %t, ends with: %s", self.Name, yes, end)
	}
}

// Takes the rule of person away. A no to the question leaves it.
func (self *App) FreeFromFolders(name string, person *App) {
	self.t.Helper()
	if self.ur != nil {
		args := []string{"evs", "rules", self.RepositoryId(name), "free", "user:" + person.Address}
		if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, args...); err != nil || !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur after a no: %v: %s", err, shown)
		}
		self.UrAnswering([]typed{urYes}, args...)
		return
	}
	page, _ := self.openFolders(name)
	defer page.Close()
	rule := func(page Snapshot) Snapshot {
		for _, rule := range page.List("rules") {
			if rule.Text("who.name") == person.Address {
				return rule
			}
		}
		return nil
	}
	key := rule(page.Await("the rule", func(page Snapshot) bool { return rule(page).Bool("can_change") })).Text("key")
	page.Act("AskRemove", key)
	page.Await("the question", func(page Snapshot) bool { return page.Text("question.act_id") == "remove" })
	page.Act("CancelQuestion")
	page.Await("the rule as it was", func(page Snapshot) bool { return page.at("question") == nil && rule(page) != nil })
	page.Act("AskRemove", key)
	page.Act("ConfirmQuestion", page.Await("the question", func(page Snapshot) bool { return page.Text("question.act_id") == "remove" }).Number("question.id"))
	if end := page.Await("that it is gone", func(page Snapshot) bool { return page.at("notice") != nil }); end.Text("notice.error_id") != "" || rule(end) != nil {
		self.t.Fatalf("%s keeps the rule: %s", self.Name, end)
	}
}

// Waits until the app says that person may change files only in folders, or without any everywhere.
func (self *App) AwaitFolders(name string, person *App, folders ...string) {
	self.t.Helper()
	if self.ur != nil {
		repoId := self.RepositoryId(name)
		self.Until("told where "+person.Address+" may change files", func() bool {
			held := []string{}
			for _, line := range strings.Split(self.Ur("evs", "rules", repoId, "show"), "\n") {
				if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "user:"+person.Address {
					held = append(held, strings.TrimSuffix(fields[1], "/"))
				}
			}
			return slices.Equal(held, folders)
		})
		return
	}
	writes := "all"
	if len(folders) != 0 {
		writes = "some"
	}
	page, _ := self.openFolders(name)
	defer page.Close()
	page.Await("where "+person.Address+" may change files", func(page Snapshot) bool {
		row := page.Row("people", "name", person.Address)
		if self == person {
			row = Snapshot(nil)
			if own, ok := page.at("own").(map[string]any); ok {
				row = own
			}
		}
		return row.Text("writes_id") == writes && slices.Equal(row.Texts("folders"), folders)
	})
}
