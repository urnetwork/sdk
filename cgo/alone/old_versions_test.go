//go:build sidecar_alone

package alone

// old_versions_test.go -- Settings > Storage > Old versions of files (DESIGN-UI.md's ST19), and in ur `ur history`; and the
// page of the changes that never got into the storage (T45), in ur `ur storage conflicts`.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// One file or folder of a repository, on the page of its old versions.
type oldVersions struct {
	app    *App
	page   *View
	repoId string
	path   string
	folder bool
}

// The person opens the repository's old versions and looks at the file at path, or the whole folder.
func (self *App) OpenOldVersions(repoId string, path string, folder bool) *oldVersions {
	self.t.Helper()
	made := &oldVersions{app: self, repoId: repoId, path: path, folder: folder}
	if self.ur != nil {
		return made
	}
	made.page = self.Open("OldVersions")
	made.page.Await("the repository", func(page Snapshot) bool { return page.Row("places", "key", repoId) != nil })
	made.page.Act("OpenPlace", repoId)
	return made
}

func (self *oldVersions) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}

// ur's words for it.
func (self *oldVersions) drop(more ...string) []string {
	args := []string{"history", "drop", self.repoId + ":" + self.path}
	if self.folder {
		args = append(args, "--recursive")
	}
	return append(args, more...)
}

// Waits until the page counts want old versions of it. None is no row, and in ur nothing to drop.
func (self *oldVersions) AwaitCount(want int) {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Await(strconv.Itoa(want)+" old versions of "+self.path, func(page Snapshot) bool {
			row := page.Row("folder.rows", "path", self.path)
			state := page.Text("folder.read.state")
			return page.Bool("folder.counted") && (state == "content" || state == "empty") && row.Number("version_count") == float64(want) && (row == nil || row.Bool("is_folder") == self.folder)
		})
		return
	}
	self.app.Until("counting "+strconv.Itoa(want)+" old versions of "+self.path, func() bool {
		shown, err := self.app.ur.enter(self.app.t.Context(), nil, self.drop("--dry-run", "--json")...)
		found := Snapshot{}
		if err != nil || json.Unmarshal([]byte(shown), &found) != nil {
			return want == 0 && err != nil
		}
		return found.Number("version_count") == float64(want)
	})
}

// What the check says, before anything is chosen: how many go, and that nothing is chosen for the person.
func (self *oldVersions) check(want int) Snapshot {
	self.app.t.Helper()
	self.page.Act("Choose", self.path, self.folder)
	shown := self.page.Await("the check of "+self.path, func(page Snapshot) bool {
		return !page.Bool("choice.checking") && (page.Text("choice.check_key") != "" || page.Text("choice.error_id") != "")
	})
	if shown.Text("choice.error_id") != "" || shown.Number("choice.version_count") != float64(want) || shown.Text("choice.when_id") != "" ||
		shown.Text("choice.confirm_name") == "" || shown.Number("choice.unsent_count") != 0 || !slices.Contains(shown.Texts("choice.stay_ids"), "offline_devices") {
		self.app.t.Fatalf("%s says of the %d old versions of %s: %s", self.app.Name, want, self.path, shown)
	}
	return shown
}

// The person looks at the check and leaves; types another name; and in a browser says no to their passkey. Nothing goes.
func (self *oldVersions) Refuse(want int) {
	self.app.t.Helper()
	if self.page == nil {
		if shown, err := self.app.ur.enter(self.app.t.Context(), []typed{{prompt: " to drop its history: ", answer: "something else"}}, self.drop()...); err == nil {
			self.app.t.Fatalf("ur deletes old versions for another name: %s", shown)
		}
		self.requireDeletions()
		self.AwaitCount(want)
		return
	}
	shown := self.check(want)
	checkKey, name := shown.Text("choice.check_key"), shown.Text("choice.confirm_name")
	if self.canDelete(checkKey, name, "") {
		self.app.t.Errorf("%s would delete before the person said when: %s", self.app.Name, shown)
	}
	self.page.Act("SetWhen", "week")
	self.page.Await("the week", func(page Snapshot) bool { return page.Text("choice.when_id") == "week" })
	if self.canDelete(checkKey, name+"x", "") || !self.canDelete(checkKey, name, "") {
		self.app.t.Errorf("%s's button doesn't go by the name that is typed: %s", self.app.Name, shown)
	}
	self.page.Act("Delete", checkKey, name+"x", "")
	if self.app.Name == "browser" {
		person, asked := self.app.Person, make(chan string, 8)
		self.app.Person = func(ask Ask) bool {
			asked <- ask.Subject
			return false
		}
		self.page.Act("Delete", checkKey, name, "")
		after := self.page.Await("the no to the passkey", func(page Snapshot) bool { return !page.Bool("choice.deleting") && page.Text("choice.error_id") != "" })
		self.app.Person = person
		if after.Text("choice.error_id") != "unlock" || len(asked) != 1 {
			self.app.t.Fatalf("%s ends a no, asked %d times, with %s", self.app.Name, len(asked), after)
		}
		// the key origin's own window says what it is about
		if words := <-asked; !strings.Contains(words, self.path) || !strings.Contains(words, strconv.Itoa(want)) {
			self.app.t.Errorf("the window that asks for the passkey doesn't say what goes: %s", words)
		}
	}
	self.page.Act("ClearChoice")
	left := self.page.Await("that the check is put away", func(page Snapshot) bool { return page.at("choice") == nil })
	if left.at("done") != nil {
		self.app.t.Fatalf("%s deleted on a no: %s", self.app.Name, left)
	}
	self.requireDeletions()
	self.AwaitCount(want)
}

func (self *oldVersions) canDelete(checkKey string, name string, word string) (can bool) {
	self.app.t.Helper()
	self.page.Read("CanDelete", &can, checkKey, name, word)
	return can
}

// The person deletes the want old versions: in a week, or now.
func (self *oldVersions) Delete(want int, now bool) {
	self.app.t.Helper()
	when, begun := "week", time.Now()
	if now {
		when = "now"
	}
	if self.page == nil {
		args, answers := self.drop(), []typed{{prompt: " to drop its history: ", answer: self.path}}
		if now {
			args, answers = append(args, "--now"), append(answers, typed{prompt: "with no week's window: ", answer: "now"})
		}
		if shown := self.app.UrAnswering(answers, args...); !strings.Contains(shown, "pending until") {
			self.app.t.Fatalf("ur history drop: %s", shown)
		}
		return
	}
	shown := self.check(want)
	checkKey, name := shown.Text("choice.check_key"), shown.Text("choice.confirm_name")
	self.page.Act("SetWhen", when)
	shown = self.page.Await("the time", func(page Snapshot) bool { return page.Text("choice.when_id") == when })
	word := shown.Text("choice.confirm_word")
	if (word != "") != now || now && self.canDelete(checkKey, name, "") {
		self.app.t.Errorf("%s asks for the word %q to delete %s", self.app.Name, word, when)
	}
	self.page.Act("Delete", checkKey, name, word)
	end := self.page.Await("the deletion", func(page Snapshot) bool {
		return page.at("done") != nil || !page.Bool("choice.deleting") && page.Text("choice.error_id") != ""
	})
	if end.Text("done.path") != self.path || end.Bool("done.now") != now {
		self.app.t.Fatalf("%s doesn't delete the old versions of %s: %s", self.app.Name, self.path, end)
	}
	if waits := time.UnixMilli(int64(end.Number("done.runs_at_millis"))).Sub(begun); !now && (waits < 6*24*time.Hour || 8*24*time.Hour < waits) {
		self.app.t.Errorf("%s says that a deletion in a week runs in %s", self.app.Name, waits)
	}
	self.page.Act("ClearDone")
}

// The repository's deletions, the newest first: what ur lists has the page's names here.
func (self *oldVersions) await(what string, is func(deletions []Snapshot) bool) []Snapshot {
	self.app.t.Helper()
	found := []Snapshot{}
	if self.page != nil {
		self.page.Await(what, func(page Snapshot) bool {
			found = page.List("deletions")
			state := page.Text("folder.read.state")
			return (state == "content" || state == "empty") && !page.Bool("deletions_unread") && is(found)
		})
		return found
	}
	self.app.Until(what, func() bool {
		listed := []Snapshot{}
		if err := json.Unmarshal([]byte(self.app.Ur("history", "drops", self.repoId, "--json")), &listed); err != nil {
			self.app.t.Fatalf("ur history drops: %v", err)
		}
		for _, drop := range listed {
			state := drop.Text("state")
			if named, ok := map[string]string{"cancelled": "stopped", "executing": "running"}[state]; ok {
				state = named
			}
			drop["key"], drop["state_id"], drop["can_stop"] = drop["drop_id"], state, state == "pending"
		}
		found = listed
		return is(listed)
	})
	return found
}

// Waits until the newest deletion of the repository is of this path and stands in one of states. The answer is its key.
func (self *oldVersions) AwaitDeletion(states ...string) (key string) {
	self.app.t.Helper()
	newest := self.await("a deletion that is "+strings.Join(states, " or "), func(deletions []Snapshot) bool {
		return 0 < len(deletions) && slices.Contains(states, deletions[0].Text("state_id"))
	})[0]
	paths := newest.Texts("paths")
	if !slices.ContainsFunc(paths, func(path string) bool {
		return path == self.path || self.folder && strings.HasPrefix(path, self.path+"/")
	}) {
		self.app.t.Errorf("%s says that the deletion takes %q, not %s", self.app.Name, paths, self.path)
	}
	if can := newest.Text("state_id") == "pending"; newest.Bool("can_stop") != can {
		self.app.t.Errorf("%s offers to stop a deletion: %s", self.app.Name, newest)
	}
	return newest.Text("key")
}

func (self *oldVersions) requireDeletions(states ...string) {
	self.app.t.Helper()
	self.await("the deletions "+strings.Join(states, ", "), func(deletions []Snapshot) bool {
		return slices.EqualFunc(deletions, states, func(deletion Snapshot, state string) bool { return deletion.Text("state_id") == state })
	})
}

// The person stops the deletion that waits. In ur they say no first.
func (self *oldVersions) Stop() {
	self.app.t.Helper()
	key := self.AwaitDeletion("pending")
	if self.page == nil {
		if shown, err := self.app.ur.enter(self.app.t.Context(), []typed{urNo}, "history", "cancel", self.repoId, key); err == nil {
			self.app.t.Fatalf("ur stops a deletion without the yes: %s", shown)
		}
		self.AwaitDeletion("pending")
		self.app.UrAnswering([]typed{urYes}, "history", "cancel", self.repoId, key)
	} else {
		self.page.Act("StopDeletion", key)
	}
	if stopped := self.AwaitDeletion("stopped"); stopped != key {
		self.app.t.Errorf("%s stopped another deletion", self.app.Name)
	}
}

// The files in a repository whose change here never got into the storage.
type unsent struct {
	app  *App
	page *View
}

// Storage says how many there are, and leads to them. ur lists them.
func (self *App) OpenUnsent(count int) *unsent {
	self.t.Helper()
	made := &unsent{app: self}
	if self.ur != nil {
		return made
	}
	storage := self.Open("Storage")
	defer storage.Close()
	storage.Await(strconv.Itoa(count)+" changes that aren't in the storage", func(page Snapshot) bool { return page.Number("conflict_count") == float64(count) })
	made.page = self.Open("StorageConflicts")
	return made
}

func (self *unsent) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}

// Waits until these files alone are left, and answers the row of the first with both of its versions.
func (self *unsent) Await(names ...string) (row Snapshot) {
	self.app.t.Helper()
	what := "the changes of " + strings.Join(names, ", ")
	if self.page != nil {
		self.page.Await(what, func(page Snapshot) bool {
			rows := page.List("rows")
			if state := page.Text("read.state"); state != "content" && state != "empty" || len(rows) != len(names) {
				return false
			}
			for _, name := range names {
				found := page.Row("rows", "name", name)
				if found == nil || found.Text("reason_id") != "changed" || found.at("theirs") == nil {
					return false
				}
				if name == names[0] {
					row = found
				}
			}
			return true
		})
		return row
	}
	self.app.Until(what, func() bool {
		listed := map[string]string{}
		for _, line := range strings.Split(self.app.Ur("storage", "conflicts"), "\n") {
			if fields := strings.Fields(line); 2 < len(fields) && strings.HasPrefix(fields[2], "(repository") {
				listed[fields[1]] = fields[0]
			}
		}
		if len(listed) != len(names) || slices.ContainsFunc(names, func(name string) bool { return listed[name] == "" }) {
			return false
		}
		if 0 < len(names) {
			row = Snapshot{"key": listed[names[0]], "name": names[0]}
		}
		return true
	})
	return row
}

// The person sees what each version of the file says: on the page of a browser, and elsewhere in two files that they saved.
func (self *unsent) Compare(row Snapshot, mine string, theirs string) {
	self.app.t.Helper()
	if self.app.Name == "browser" {
		self.page.Act("CompareConflict", row.Text("key"))
		self.page.Await("what both versions say", func(page Snapshot) bool {
			now := page.Row("rows", "key", row.Text("key"))
			return now.Text("mine.text") == mine && now.Text("theirs.text") == theirs
		})
		// and it can download both
		self.page.Act("SaveVersions", row.Text("key"), "")
		self.page.Await("both versions to download", func(page Snapshot) bool {
			now := page.Row("rows", "key", row.Text("key"))
			return len(now.Texts("saved_paths")) == 2 && len(now.Texts("saved_names")) == 2
		})
		return
	}
	folder := filepath.Join(self.app.directory, "saved-"+row.Text("name"))
	if err := os.Mkdir(folder, 0o700); err != nil {
		self.app.t.Fatal(err)
	}
	if self.page == nil {
		self.app.Ur("storage", "conflicts", "save", row.Text("key"), folder)
	} else {
		self.page.Act("SaveVersions", row.Text("key"), folder)
		self.page.Await("both versions as files", func(page Snapshot) bool {
			return len(page.Row("rows", "key", row.Text("key")).Texts("saved_paths")) == 2
		})
	}
	saved := []string{}
	files, err := os.ReadDir(folder)
	if err != nil {
		self.app.t.Fatal(err)
	}
	for _, file := range files {
		text, err := os.ReadFile(filepath.Join(folder, file.Name()))
		if err != nil {
			self.app.t.Fatal(err)
		}
		saved = append(saved, string(text))
	}
	if want := []string{mine, theirs}; len(saved) != 2 || !slices.Contains(saved, want[0]) || !slices.Contains(saved, want[1]) {
		self.app.t.Fatalf("%s saves %q, not %q", self.app.Name, saved, want)
	}
}

// A choice about versions that aren't the ones on the screen, and in ur a no: nothing happens.
func (self *unsent) Refuse(row Snapshot, take string) {
	self.app.t.Helper()
	if self.page == nil {
		if shown := self.app.UrAnswering([]typed{urNo}, "storage", "conflicts", "take", row.Text("key"), take); !strings.Contains(shown, "nothing changed") {
			self.app.t.Fatalf("ur takes %s on a no: %s", take, shown)
		}
		return
	}
	self.page.Act("SettleConflict", row.Text("key"), row.Text("version_key")+"0", take)
	if after := self.page.Await("the file still", func(page Snapshot) bool { return true }).Row("rows", "key", row.Text("key")); after == nil || after.Text("taking_id") != "" {
		self.app.t.Fatalf("%s takes %s for versions that nobody saw: %s", self.app.Name, take, after)
	}
}

// The person takes a version: mine, theirs or both.
func (self *unsent) Take(row Snapshot, take string) {
	self.app.t.Helper()
	if self.page == nil {
		self.app.UrAnswering([]typed{urYes}, "storage", "conflicts", "take", row.Text("key"), take)
		return
	}
	self.page.Act("SettleConflict", row.Text("key"), row.Text("version_key"), take)
	end := self.page.Await("the end of the choice", func(page Snapshot) bool {
		now := page.Row("rows", "key", row.Text("key"))
		return now == nil && page.Text("done.name") == row.Text("name") || now != nil && now.Text("taking_id") == "" && now.Text("error_id") != ""
	})
	if end.Text("done.taken_id") != take || (end.Text("done.copy_name") != "") != (take == "both") {
		self.app.t.Fatalf("%s doesn't take %s for %s: %s", self.app.Name, take, row.Text("name"), end)
	}
	self.page.Act("ClearConflictDone")
}

// Storage's switch on a repository: what this device opened of it, and opens from then on, stays here.
func (self *App) KeepOffline(name string, repoId string, keep bool) {
	self.t.Helper()
	if self.ur != nil {
		word, kept := "off", false
		if keep {
			word = "on"
		}
		self.Ur("storage", "offline", repoId, word)
		self.Until("keeping "+name+" offline: "+word, func() bool {
			kept = strings.Contains(self.Ur("storage", "status"), "keeps what was opened of "+repoId)
			return kept == keep
		})
		return
	}
	page := self.Open("Storage")
	defer page.Close()
	page.Await("the switch of "+name, func(page Snapshot) bool {
		row := page.Row("repositories.rows", "key", repoId)
		return row.Bool("can_keep_offline") && row.Bool("keeps_offline") != keep
	})
	page.Act("SetRepositoryKeptOffline", repoId, keep)
	page.Await("the switch of "+name+" the other way", func(page Snapshot) bool {
		return page.Text("act_id") == "" && page.Row("repositories.rows", "key", repoId).Bool("keeps_offline") == keep
	})
}
