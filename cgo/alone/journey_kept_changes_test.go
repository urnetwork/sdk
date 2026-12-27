//go:build sidecar_alone

package alone

// journey_kept_changes_test.go -- a change that the storage refused for good stays on this device until its person decides
// (T45, owner decisions 1458, 1466 and 1480): a file, and a message that was left for somebody else. Row storage-unsent of
// plan/w8/EVERY-APP.md. On Community, where the person's other device holds the storage and was away when they wrote it.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// While the device with the storage is away, a file is written here into a folder, and there somebody makes a file with that folder's
// name. The storage can't take the one from here: it says so and keeps it, also through a restart. "Try again" changes nothing while
// the other file stands, and once that is gone it puts the file where it belongs.
func TestJourneySendsARefusedChangeAgain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		holder := app.Beside(app.next())
		holder.SignUp()
		holder.SetUpWithCode()
		app.world.credit(t, holder.NetworkId, 5*usd)
		holder.AcceptTiers()
		holder.MakeRepository("house")
		repoId := holder.RepositoryId("house")
		app.SignIn(holder)
		holder.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
		app.AcceptTiers()

		const folder, path, text = "recipes", "recipes/bread.txt", "Flour, salt and water."
		there, here := holder.NewBot(privateModel), app.NewBot(privateModel)
		_, version := here.ReadRepository(repoId, path)
		holder.Quit()
		here.Hears(evsWrite(repoId, path, text, version))
		app.away(func() {
			holder.start()
			holder.AwaitOnline()
			there.Reopen()
			there.writeVersions(repoId, folder, "Ask grandmother.")
		})
		app.AwaitOnline()

		files := app.OpenUnsent(1)
		files.AwaitRefused("file", path, "not_storable")
		files.Close()
		app.Restart()
		app.AwaitOnline()
		files = app.OpenUnsent(1)
		files.SendAgain(files.AwaitRefused("file", path, "not_storable"), false)
		files.AwaitRefused("file", path, "not_storable")
		files.Close()
		there.requireFile(repoId, folder, "Ask grandmother.")

		_, version = there.ReadRepository(repoId, folder)
		there.Hears(evsDelete(repoId, folder, version))
		files = app.OpenUnsent(1)
		files.SendAgain(files.AwaitRefused("file", path, "not_storable"), true)
		files.Await()
		files.Close()
		there.requireFile(repoId, path, text)
	})
}

// While the device with the storage is away, the person writes to a group of theirs, which is deleted there meanwhile. Nobody gets the
// message any more: the app says so and still has it. They save it, and then delete it here, which a no doesn't do.
func TestJourneyKeepsAMessageThatWasRefused(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		t.Parallel()
		// ur alone deletes the repository of a group (ur evs delete)
		holder := app.Beside("ur")
		holder.startMail()
		app.world.credit(t, holder.NetworkId, 5*usd)
		holder.AcceptTiers()
		agent := holder.NewBot(privateModel)
		address := holder.MakeAddress("dana")
		before := agent.fileRepositories()
		group := holder.MakeGroup("family")
		made := slices.DeleteFunc(agent.fileRepositories(), func(id string) bool { return slices.Contains(before, id) })
		if len(made) != 1 {
			t.Fatalf("a group made the repositories %q", made)
		}
		app.SignIn(holder)
		holder.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
		app.Until("listing the group", func() bool { return slices.Contains(app.addresses(), group) })

		holder.Quit()
		written := &draft{from: address, to: group, subject: "Sunday", text: "Lunch is at one, and bring the good chairs."}
		app.sendInside(written)
		app.away(func() {
			holder.start()
			holder.AwaitOnline()
			if shown := holder.UrAnswering([]typed{urYes}, "evs", "delete", made[0]); !strings.Contains(shown, "is deleted") {
				t.Fatalf("ur evs delete: %s", shown)
			}
		})
		app.AwaitOnline()

		files := app.OpenUnsent(1)
		refused := files.AwaitRefused("deposit", "", "repository_gone")
		saved := files.Save(refused)
		if !strings.Contains(saved, written.subject) || !strings.Contains(saved, written.text) {
			t.Fatalf("%s saves of the message: %s", app.Name, saved)
		}
		files.RefuseDelete(files.AwaitRefused("deposit", "", "repository_gone"))
		files.Close()
		app.Restart()
		app.AwaitOnline()
		files = app.OpenUnsent(1)
		files.Delete(files.AwaitRefused("deposit", "", "repository_gone"))
		files.Await()
		files.Close()
		app.Restart()
		app.AwaitOnline()
		files = app.OpenUnsent(0)
		defer files.Close()
		files.Await()
	})
}

// The network's repositories for files by their ids, as the person's agent names them. A group's is one of them, which Storage and
// `ur repo ls` leave out.
func (self *bot) fileRepositories() (ids []string) {
	self.app.t.Helper()
	text, listed := self.Hears(evsRepos()), Snapshot{}
	if err := json.Unmarshal([]byte(text), &listed); err != nil {
		self.app.t.Fatalf("%s's agent hears of the repositories: %v: %s", self.app.Name, err, text)
	}
	for _, repository := range listed.List("data.repos") {
		if repository.Text("kind") == "general" {
			ids = append(ids, repository.Text("repo_id"))
		}
	}
	return ids
}

// The person sends draft to somebody in their own network, which asks for no approval.
func (self *App) sendInside(draft *draft) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{urYes}, self.urSend(draft)...)
		return
	}
	page := self.writeMail(draft, false)
	defer page.Close()
	page.Act("Send")
	if end := page.Await("the end of Send", func(page Snapshot) bool { return sendingAt(page) != "" }); sendingAt(end) != "done" {
		self.t.Fatalf("%s doesn't send a message inside the network: %s", self.Name, end)
	}
}

// ur's words for what the page has ids for.
var urUnsentWords = map[string]string{
	"deposit": "something left for somebody else", "not_storable": "the storage can't hold a file with this name in this place",
	"repository_gone": "the repository was deleted, or isn't shared with this device any more",
}

// Waits until one change is left here and the storage refused it for reason: a file at path, or what kind says. The person can send it
// again, save it and delete it, and is offered no other version.
func (self *unsent) AwaitRefused(kind string, path string, reason string) (row Snapshot) {
	self.app.t.Helper()
	what := "one refused " + kind + ", " + reason
	if self.page != nil {
		folder, name := "", path
		if at := strings.LastIndexByte(path, '/'); 0 <= at {
			folder, name = path[:at], path[at+1:]
		}
		self.page.Await(what, func(page Snapshot) bool {
			rows := page.List("rows")
			if page.Text("read.state") != "content" || len(rows) != 1 {
				return false
			}
			row = rows[0]
			return row.Text("kind_id") == kind && row.Text("folder_path") == folder && row.Text("name") == name && row.Text("reason_id") == reason &&
				row.Text("taking_id") == "" && !row.Bool("saving")
		})
		if !row.Bool("can_take_again") || !row.Bool("can_delete") || !row.Bool("can_save") || row.at("theirs") != nil ||
			row.Bool("can_take_mine") || row.Bool("can_take_theirs") || row.Bool("can_take_both") {
			self.app.t.Errorf("%s offers for %s: %s", self.app.Name, what, row)
		}
		return row
	}
	name := urUnsentWords[kind]
	if kind == "file" {
		name = path
	}
	self.app.Until("listing "+what, func() bool {
		row = nil
		shown := self.app.Ur("storage", "conflicts")
		if strings.Count(shown, "  (repository ") != 1 || !strings.Contains(shown, "  refused: "+urUnsentWords[reason]) {
			return false
		}
		for _, line := range strings.Split(shown, "\n") {
			if key, rest, found := strings.Cut(line, "  "); found && strings.HasPrefix(rest, name+"  (repository ") {
				row = Snapshot{"key": key, "name": path}
			}
		}
		return row != nil
	})
	return row
}

// The person's choice about a refused change, and whether it did what it says. Where it didn't, the change stays and the app says why.
func (self *unsent) settle(row Snapshot, take string, works bool) {
	self.app.t.Helper()
	key := row.Text("key")
	if self.page == nil {
		answers := []typed{}
		if take == "delete" {
			answers = append(answers, urYes)
		}
		if shown, err := self.app.ur.enter(self.app.t.Context(), answers, "storage", "conflicts", take, key); (err == nil) != works {
			self.app.t.Fatalf("ur storage conflicts %s: %v: %s", take, err, shown)
		}
		return
	}
	self.page.Act("SettleConflict", key, row.Text("version_key"), take)
	end := self.page.Await("the end of "+take, func(page Snapshot) bool {
		now := page.Row("rows", "key", key)
		return now == nil && page.at("done") != nil || now != nil && now.Text("taking_id") == "" && now.Text("error_id") != ""
	})
	if (end.Row("rows", "key", key) == nil) != works || works && (end.Text("done.taken_id") != take || end.Text("done.name") != row.Text("name")) {
		self.app.t.Fatalf("%s ends %s with %s", self.app.Name, take, end)
	}
	if works {
		self.page.Act("ClearConflictDone")
	}
}

// "Try again".
func (self *unsent) SendAgain(row Snapshot, works bool) {
	self.app.t.Helper()
	self.settle(row, "again", works)
}

func (self *unsent) Delete(row Snapshot) {
	self.app.t.Helper()
	self.settle(row, "delete", true)
}

// In ur a no to the question, and elsewhere a yes to a row that has changed since: nothing is deleted.
func (self *unsent) RefuseDelete(row Snapshot) {
	self.app.t.Helper()
	if self.page != nil {
		self.Refuse(row, "delete")
		return
	}
	if shown := self.app.UrAnswering([]typed{urNo}, "storage", "conflicts", "delete", row.Text("key")); !strings.Contains(shown, "nothing changed") {
		self.app.t.Fatalf("ur deletes a refused change on a no: %s", shown)
	}
}

// Saves what was written here as a file, and answers what that says. The change itself stays.
func (self *unsent) Save(row Snapshot) (text string) {
	self.app.t.Helper()
	folder := filepath.Join(self.app.directory, "saved-refused")
	if err := os.Mkdir(folder, 0o700); err != nil {
		self.app.t.Fatal(err)
	}
	if self.page == nil {
		self.app.Ur("storage", "conflicts", "save", row.Text("key"), folder)
	} else {
		into := folder
		if self.app.Name == "browser" {
			into = ""
		}
		self.page.Act("SaveVersions", row.Text("key"), into)
		saved := self.page.Await("it as a file", func(page Snapshot) bool {
			return len(page.Row("rows", "key", row.Text("key")).Texts("saved_paths")) == 1
		}).Row("rows", "key", row.Text("key"))
		if into == "" {
			// the page's download
			self.app.must(&request{Op: "take_file", Args: []any{saved.Texts("saved_paths")[0], filepath.Join(folder, "download")}})
		}
	}
	files, err := os.ReadDir(folder)
	if err != nil || len(files) != 1 {
		self.app.t.Fatalf("%s saves %d files, %v", self.app.Name, len(files), err)
	}
	content, err := os.ReadFile(filepath.Join(folder, files[0].Name()))
	if err != nil {
		self.app.t.Fatal(err)
	}
	return string(content)
}
