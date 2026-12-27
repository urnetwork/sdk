//go:build sidecar_alone

package alone

// journey_takeout_test.go -- journey B: a person takes out everything that they have, as files that open without the app
// (owner decisions 1497, 1500 and 1534). Row takeout of plan/w8/EVERY-APP.md.

import (
	"archive/zip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Behind an unlock that the person refuses nothing is copied. After their yes the folder has the files as they are now, and no
// older version of them, and a copy made after a restart has what changed meanwhile.
func TestJourneyTakesEverythingOut(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		app.MakeRepository("kitchen")
		repoId := app.RepositoryId("kitchen")
		agent.writeVersions(repoId, "bread.txt", "Flour.", "Flour, salt and water.")
		if app.Name == "browser" {
			app.awaitApprovalKey()
		}

		drive := t.TempDir()
		app.says(false)
		app.TakeOut(drive, false)
		if taken := takenOut(t, drive); len(taken) != 0 {
			t.Fatalf("%s copied %d files after its person's no", app.Name, len(taken))
		}
		app.says(true)
		app.TakeOut(drive, true)
		requireTaken(t, app, drive, "bread.txt", "Flour, salt and water.")

		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		agent.writeVersions(repoId, "bread.txt", "Rye.")
		later := t.TempDir()
		app.TakeOut(later, true)
		requireTaken(t, app, later, "bread.txt", "Rye.")
	})
}

// The plan has ended and the network can only be read. Its person still takes out everything (decision 1501).
func TestJourneyTakesEverythingOutAfterThePlanEnded(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		app.MakeRepository("kitchen")
		agent.writeVersions(app.RepositoryId("kitchen"), "bread.txt", "Flour, salt and water.")
		// a month's plan, and the days that a late payment has
		app.AfterDays(45)
		app.AwaitOnline()
		app.AwaitPlan("the plan's end", isFree)
		if app.ur == nil {
			page := app.Open("Takeout")
			page.Await("that the network can only be read", func(page Snapshot) bool { return page.Bool("read_only") })
			page.Close()
		}
		drive := t.TempDir()
		app.TakeOut(drive, true)
		requireTaken(t, app, drive, "bread.txt", "Flour, salt and water.")
	})
}

// Copies everything into dir, to the end. agrees: the person says yes to the unlock, else the copy has to be refused.
func (self *App) TakeOut(dir string, agrees bool) {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(agrees)}, "takeout", dir)
		if (err == nil) != agrees {
			self.t.Fatalf("ur takeout ends with %v: %s", err, shown)
		}
		return
	}
	page := self.Open("Takeout")
	defer page.Close()
	if before := page.Await("where a copy stands", func(page Snapshot) bool { return page.Text("state_id") != "" }); before.Text("state_id") == "done" {
		page.Act("ClearDone")
		page.Await("the last copy put away", func(page Snapshot) bool { return page.Text("state_id") != "done" })
	}
	page.Act("Measure")
	counted := page.Await("what there is", func(page Snapshot) bool { return page.Text("state_id") == "ready" || page.Text("error_id") != "" })
	if counted.Text("error_id") != "" || counted.Row("parts", "part_id", "files").Number("count") == 0 {
		self.t.Fatalf("%s counts no file: %s", self.Name, counted)
	}
	name := dir
	if self.Name == "android" {
		name = "content://picked" + dir
	}
	page.Act("ChoosePlace", name, filepath.Base(dir))
	placed := page.Await("the room there", func(page Snapshot) bool { return page.Text("place") != "" && !page.Bool("reading_place") })
	if !placed.Bool("can_begin") {
		self.t.Fatalf("%s can't begin there: %s", self.Name, placed)
	}
	if placed.Bool("asks_device_unlock") && !self.Person(Ask{Kind: "unlock", Act: "takeout"}) {
		// a phone's app asks before it begins, and leaves it at a no
		if agrees {
			self.t.Fatalf("%s's person said no", self.Name)
		}
		return
	}
	page.Act("Begin", "")
	if self.Name == "browser" {
		self.must(&request{Op: "save_takeout", View: page.id, Args: []any{dir}})
	}
	end := page.Await("the copy's end", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "stopped"}, page.Text("state_id")) || page.Text("act_id") == "" && page.Text("error_id") != ""
	})
	if (end.Text("state_id") == "done") != agrees {
		self.t.Fatalf("%s ends the copy with %s", self.Name, end)
	}
	if agrees && end.Number("done.unread_count") != 0 {
		self.t.Errorf("%s couldn't read some of it: %s", self.Name, end)
	}
}

// The files of the copies in dir by their paths, those in ZIP files among them.
func takenOut(t *testing.T, dir string) map[string]string {
	t.Helper()
	taken := map[string]string{}
	read := func(name string, file io.ReadCloser, err error) error {
		if err != nil {
			return err
		}
		defer file.Close()
		content, err := io.ReadAll(file)
		taken[name] = string(content)
		return err
	}
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if filepath.Ext(path) != ".zip" {
			file, err := os.Open(path)
			return read(filepath.ToSlash(name), file, err)
		}
		archive, err := zip.OpenReader(path)
		if err != nil {
			return err
		}
		defer archive.Close()
		for _, each := range archive.File {
			if !strings.HasSuffix(each.Name, "/") {
				file, err := each.Open()
				if err := read(filepath.ToSlash(name)+"/"+each.Name, file, err); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return taken
}

// The copy in dir has one file called name, with content alone in it, and says what it is.
func requireTaken(t *testing.T, app *App, dir string, name string, content string) {
	t.Helper()
	taken := takenOut(t, dir)
	found, names := []string{}, []string{}
	hasReadme := false
	for path, text := range taken {
		names = append(names, path)
		if strings.HasSuffix(path, "/"+name) {
			found = append(found, text)
		}
		hasReadme = hasReadme || strings.HasSuffix(path, "/README.txt")
	}
	slices.Sort(names)
	if !slices.Equal(found, []string{content}) {
		t.Fatalf("%s's copy has %q as %s, not %q, among %s", app.Name, found, name, content, strings.Join(names, " "))
	}
	if !hasReadme {
		t.Errorf("%s's copy says nowhere what it is: %s", app.Name, strings.Join(names, " "))
	}
}
