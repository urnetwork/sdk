//go:build sidecar_alone

package alone

// journey_takeout_test.go -- journey B: a person takes out everything that they have, as files that open without the app
// (owner decisions 1497, 1500 and 1534). Row takeout of plan/w8/EVERY-APP.md.

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Behind an unlock that the person refuses nothing is copied. After their yes the folder has the files as they are now, and no
// older version of them, their mail and what they said to an agent, all read here by programs that know nothing of us. A copy
// made after a restart has what changed meanwhile.
func TestJourneyTakesEverythingOut(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		app.Pay(Pro)
		app.AwaitOnline()
		address := app.MakeAddress("dana")
		app.AllowReceiving()
		booking := &letter{From: "bookings", To: address, Subject: "Your booking", Text: "Table for two at eight. The menu is attached.",
			FileName: "menu.txt", FileText: "Soup, then fish.\r\n"}
		app.world.deliver(t, booking)
		app.AwaitMail(booking.Subject)

		agent := app.takeoutBot()
		app.MakeRepository("kitchen")
		repoId := app.RepositoryId("kitchen")
		agent.writeVersions(repoId, "bread.txt", "Flour.", "Flour, salt and water.")

		drive := t.TempDir()
		app.says(false)
		app.TakeOut(drive, false)
		if taken := takenOut(t, drive); len(taken) != 0 {
			t.Fatalf("%s copied %d files after its person's no", app.Name, len(taken))
		}
		app.says(true)
		app.TakeOut(drive, true)
		requireTaken(t, app, drive, "bread.txt", "Flour, salt and water.")
		requireTakenMail(t, app, drive, booking)
		requireTakenSession(t, app, drive, agent)

		app.Restart()
		app.AwaitOnline()
		agent.Reopen()
		agent.writeVersions(repoId, "bread.txt", "Rye.")
		later := t.TempDir()
		app.TakeOut(later, true)
		requireTaken(t, app, later, "bread.txt", "Rye.")
	})
}

// A compute plan has ended, its credit is spent, and our servers take no more of what they hold: the network can only be read.
// Its person still takes out everything (decision 1501), and nothing that was there before the end is missing.
func TestJourneyTakesEverythingOutAfterThePlanEnded(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitOnline()
		app.AddApprovalKey()
		agent := app.takeoutBot()
		app.MakeRepository("kitchen")
		agent.writeVersions(app.RepositoryId("kitchen"), "bread.txt", "Flour, salt and water.")
		agent.AwaitIdle()

		app.EndPlan()
		app.Restart()
		app.AwaitOnline()
		app.AwaitPlan("the plan's end", isFree)
		if app.ur == nil {
			page := app.Open("Takeout")
			page.Await("that the network can only be read", func(page Snapshot) bool { return page.Bool("read_only") })
			page.Close()
		}
		drive := t.TempDir()
		if said := app.TakeOut(drive, true); app.ur != nil && !strings.Contains(said, "Your plan has ended.") {
			t.Errorf("ur doesn't say that the plan has ended: %s", said)
		}
		requireTaken(t, app, drive, "bread.txt", "Flour, salt and water.")
		requireTakenSession(t, app, drive, agent)
		if app.storesMore() {
			t.Error("the network wasn't read-only until the copy's end")
		}
	})
}

// An agent for one who has an account and a plan already: StartBot from the credit on.
func (self *App) takeoutBot() *bot {
	self.t.Helper()
	self.world.credit(self.t, self.NetworkId, 5*usd)
	self.AcceptTiers()
	return self.NewBot(privateModel)
}

// Copies everything into dir, to the end, and answers what ur said, "" in the other apps. agrees: the person says yes to the
// unlock, else the copy has to be refused.
func (self *App) TakeOut(dir string, agrees bool) (said string) {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(agrees)}, "takeout", dir)
		if (err == nil) != agrees {
			self.t.Fatalf("ur takeout ends with %v: %s", err, shown)
		}
		return shown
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
		return ""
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
	return ""
}

// The copy in dir has what the person and their agent said, each of whose messages carries the talk's word.
func requireTakenSession(t *testing.T, app *App, dir string, agent *bot) {
	t.Helper()
	for path, text := range takenOut(t, dir) {
		if strings.Contains(path, "/Sessions/") && strings.Contains(text, agent.talk) {
			return
		}
	}
	t.Errorf("%s's copy has nothing of the session %s", app.Name, agent.talk)
}
