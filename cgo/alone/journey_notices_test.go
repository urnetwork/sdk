//go:build sidecar_alone

package alone

import (
	"testing"
)

// "Tell me when it finishes" (DESIGN-UI.md T14, Q-UI-99): off until the person turns it on. An end that the system never got to
// show, for the app was closed first, is told after the next start, and one that was shown is not told again.
func TestJourneyIsToldWhenAProgramEnds(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "Three letters came."})
		bot.Say("How many letters came?")
		bot.AwaitReply("Three letters came.")
		bot.AwaitIdle()
		program := bot.Program()

		// stopped by the person, who hasn't asked to hear of it
		bot.Script(turn{After: "say", Text: "Nobody hears of this. ", Hold: true})
		program.Run("Nobody hears of this.")
		program.Stop()

		program.TellMe(true)
		bot.Script(turn{After: "say", Text: "Letter by letter. ", Hold: true})
		program.Run("Letter by letter.")
		program.Stop()
		stopped := app.AwaitNotice(program)
		if stopped.Text("reason") != "stopped" || stopped.Text("run_id") == "" {
			t.Fatalf("%s tells of a run that its person stopped with %s", app.Name, stopped)
		}
		app.Restart()
		app.AwaitOnline()
		if again := app.AwaitNotice(program); again.Text("key") != stopped.Text("key") {
			t.Fatalf("%s tells of one end twice: %s and %s", app.Name, stopped, again)
		}
		app.Tell(stopped.Text("key"))
		app.Restart()
		app.AwaitOnline()

		// the model fails, and the run with it
		bot.Script(turn{After: "say", Status: 400})
		program.begin()
		failed := app.AwaitNotice(program)
		if failed.Text("reason") != "failed" || failed.Text("key") == stopped.Text("key") {
			t.Fatalf("%s tells of a run that failed with %s", app.Name, failed)
		}
	})
}

// Stop on the program's page: what runs of it on this device ends.
func (self *program) Stop() {
	self.app.t.Helper()
	page := self.app.Open("Program", self.id)
	defer page.Close()
	page.Await("a program to stop", func(page Snapshot) bool { return page.Bool("page.can_stop") })
	page.Act("StopProgram")
	page.Await("that nothing of it runs", func(page Snapshot) bool { return !page.Bool("page.can_stop") && page.Text("making") == "" })
}

// The program's switch on its page.
func (self *program) TellMe(on bool) {
	self.app.t.Helper()
	if self.app.ur != nil {
		args := []string{"program", "notify", self.id}
		if !on {
			args = append(args, "--off")
		}
		self.app.t.Fatalf("ur takes the wish and tells nobody when a program ends: %s", self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, args...))
	}
	page := self.app.Open("Program", self.id)
	defer page.Close()
	page.Await("the switch", func(page Snapshot) bool { return page.Bool("can_notify") && page.Bool("notifies") != on })
	page.Act("SetNotifies", on)
	page.Await("the switch as the person set it", func(page Snapshot) bool { return page.Bool("notifies") == on && page.Text("making") == "" })
}

// The one end of the program's that the app would have the system show now.
func (self *App) AwaitNotice(program *program) (told Snapshot) {
	self.t.Helper()
	page := self.Open("ProgramNotices")
	defer page.Close()
	notices := page.Await("that the program ended", func(page Snapshot) bool { return page.Row("notices", "program_id", program.id) != nil }).List("notices")
	if len(notices) != 1 {
		self.t.Fatalf("%s tells of %d ends, and should of one: %v", self.Name, len(notices), notices)
	}
	return notices[0]
}

// The system has shown the notification of key.
func (self *App) Tell(key string) {
	self.t.Helper()
	page := self.Open("ProgramNotices")
	defer page.Close()
	page.Await("the notice", func(page Snapshot) bool { return page.Row("notices", "key", key) != nil })
	page.Act("Told", key)
	page.Await("that it was told", func(page Snapshot) bool { return page.Row("notices", "key", key) == nil })
}
