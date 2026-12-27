//go:build sidecar_alone

package alone

// journey_old_versions_test.go -- journey B: a person makes room by deleting the old versions of files (STORE-4, ST19, owner
// decision 1451), and decides about a file that they changed on two devices while the one with the storage was away (T45,
// owner decision 1466). Rows storage-see and storage-unsent of plan/w8/EVERY-APP.md.

import (
	"strings"
	"testing"
)

// The person's agent writes each of texts over the one before, so all but the last are old versions.
func (self *bot) writeVersions(repoId string, path string, texts ...string) {
	self.app.t.Helper()
	_, version := self.ReadRepository(repoId, path)
	for _, text := range texts {
		self.Hears(evsWrite(repoId, path, text, version))
		now, next := self.ReadRepository(repoId, path)
		if next == version || !strings.Contains(now, text) {
			self.app.t.Fatalf("%s's agent wrote %q to %s and reads %s", self.app.Name, text, path, now)
		}
		version = next
	}
}

// A file's old versions are looked at and kept, then deleted in a week, which is stopped, and a folder's go at once. The files
// stay as they are, and all of it outlives a restart.
func TestJourneyDeletesOldVersions(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		app.MakeRepository("kitchen")
		repoId := app.RepositoryId("kitchen")
		agent.writeVersions(repoId, "bread.txt", "Flour.", "Flour and salt.", "Flour, salt and water.")
		agent.writeVersions(repoId, "menus/monday.txt", "Soup.", "Soup and bread.")
		if app.Name == "browser" {
			app.awaitApprovalKey()
		}

		bread := app.OpenOldVersions(repoId, "bread.txt", false)
		bread.AwaitCount(2)
		bread.Refuse(2)
		bread.Delete(2, false)
		bread.AwaitDeletion("pending")
		bread.AwaitCount(0)
		bread.Close()
		app.Restart()
		app.AwaitOnline()
		bread = app.OpenOldVersions(repoId, "bread.txt", false)
		bread.Stop()
		bread.AwaitCount(2)
		bread.Close()

		menus := app.OpenOldVersions(repoId, "menus", true)
		menus.AwaitCount(1)
		menus.Delete(1, true)
		menus.AwaitDeletion("running", "done")
		menus.AwaitCount(0)
		menus.Close()

		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		for path, text := range map[string]string{"bread.txt": "Flour, salt and water.", "menus/monday.txt": "Soup and bread."} {
			agent.requireFile(repoId, path, text)
		}
		bread = app.OpenOldVersions(repoId, "bread.txt", false)
		defer bread.Close()
		bread.AwaitCount(2)
	})
}

// What one device deletes in a week, the person sees on their other one and stops there.
func TestJourneyStopsADeletionFromAnotherDevice(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		other := app.Beside(app.next())
		agent := other.StartBot()
		other.AddApprovalKey()
		other.MakeRepository("kitchen")
		repoId := other.RepositoryId("kitchen")
		agent.writeVersions(repoId, "bread.txt", "Flour.", "Flour and salt.")
		app.SignIn(other)
		other.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
		app.AwaitRepository("kitchen")
		app.AddApprovalKey()
		for _, device := range []*App{other, app} {
			if device.Name == "browser" {
				device.awaitApprovalKey()
			}
		}

		there := other.OpenOldVersions(repoId, "bread.txt", false)
		defer there.Close()
		there.AwaitCount(1)
		there.Delete(1, false)
		here := app.OpenOldVersions(repoId, "bread.txt", false)
		defer here.Close()
		here.Stop()
		here.AwaitCount(1)
		there.AwaitDeletion("stopped")
		there.AwaitCount(1)
	})
}

// On Community the person's other device holds the storage. While it is away they change three files here, and there they
// change the same three later. Both versions stand until they choose, also through a restart: this one, the other, or both.
func TestJourneyDecidesWhereTwoDevicesChangedAFile(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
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

		names := []string{"mine.txt", "theirs.txt", "both.txt"}
		there, here, versions := holder.NewBot(privateModel), app.NewBot(privateModel), map[string]int{}
		for _, name := range names {
			there.writeVersions(repoId, name, "Milk.")
			_, versions[name] = here.ReadRepository(repoId, name)
		}
		holder.Quit()
		for _, name := range names {
			here.Hears(evsWrite(repoId, name, "Milk and bread.", versions[name]))
		}
		app.away(func() {
			holder.start()
			holder.AwaitOnline()
			there.Reopen()
			for _, name := range names {
				there.writeVersions(repoId, name, "Milk and tea.")
			}
		})
		app.AwaitOnline()

		files := app.OpenUnsent(len(names))
		first := files.Await(names...)
		files.Compare(first, "Milk and bread.", "Milk and tea.")
		files.Refuse(first, "mine")
		files.Close()
		app.Restart()
		app.AwaitOnline()
		files = app.OpenUnsent(len(names))
		for i, name := range names {
			files.Take(files.Await(names[i:]...), strings.TrimSuffix(name, ".txt"))
		}
		files.Await()
		files.Close()

		for name, text := range map[string]string{"mine.txt": "Milk and bread.", "theirs.txt": "Milk and tea.", "both.txt": "Milk and tea."} {
			there.requireFile(repoId, name, text)
		}
		if listed := there.Hears([]call{{Name: "evs_list", Arguments: map[string]any{"repo": repoId}}}); strings.Count(listed, "both") < 2 {
			t.Errorf("%s's copy isn't beside the other's version: %s", app.Name, listed)
		}
	})
}

// A repository that this device keeps offline opens while the one with the storage is away, also after a restart, and the person
// ends it again (ST3, D-UI-7).
func TestJourneyKeepsARepositoryOffline(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		holder := app.Beside(app.next())
		holder.SignUp()
		holder.SetUpWithCode()
		app.world.credit(t, holder.NetworkId, 5*usd)
		holder.AcceptTiers()
		holder.MakeRepository("house")
		repoId := holder.RepositoryId("house")
		holder.NewBot(privateModel).writeVersions(repoId, "keys.txt", "Under the mat.")
		app.SignIn(holder)
		holder.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
		app.AcceptTiers()
		app.AwaitRepository("house")

		app.KeepOffline("house", repoId, true)
		here := app.NewBot(privateModel)
		here.requireFile(repoId, "keys.txt", "Under the mat.")
		holder.Quit()
		app.Restart()
		app.AwaitOnline()
		here.Reopen()
		here.requireFile(repoId, "keys.txt", "Under the mat.")
		holder.start()
		holder.AwaitOnline()
		app.KeepOffline("house", repoId, false)
	})
}

func (self *bot) requireFile(repoId string, path string, has string) {
	self.app.t.Helper()
	if text, _ := self.ReadRepository(repoId, path); !strings.Contains(text, has) {
		self.app.t.Fatalf("%s's agent reads %s, not %q", self.app.Name, text, has)
	}
}
