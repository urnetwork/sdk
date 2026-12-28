//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// "Tell me when it finishes" (DESIGN-UI.md T14, Q-UI-99): off until the person turns it on. An end that the system never got to
// show, for the app was closed first, is told after the next start, and one that was shown is not told again.
func TestJourneyIsToldWhenAProgramEnds(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "Three letters came."})
		bot.Say("How many letters came?")
		bot.AwaitReply("Three letters came.")
		bot.AwaitIdle()
		program := bot.Program()

		// stopped by the person, who hasn't asked to hear of it
		bot.Script(turn{After: "say", Text: "Nobody hears of this.\n", Hold: true})
		program.Run("Nobody hears of this.")
		program.Stop()

		if app.ur != nil {
			// under the person's next command, whichever it is, and in ur status
			if told := app.urTold(); len(told) != 0 {
				t.Fatalf("ur tells of what nobody asked for: %q", told)
			}
			for i, end := range []string{"stopped", "failed"} {
				program.TellMe(true)
				if end == "stopped" {
					bot.Script(turn{After: "say", Text: "Letter by letter.\n", Hold: true})
					program.Run("Letter by letter.")
					program.Stop()
				} else {
					bot.Script(turn{After: "say", Status: 400})
					program.begin()
				}
				app.awaitUr("the program's end", func() bool { return i < len(app.urTold()) })
				app.Restart()
				app.AwaitOnline()
				if told := app.urTold(); len(told) != i+1 || !strings.HasSuffix(told[i], " "+end) {
					t.Fatalf("ur tells of the program's ends with %q", told)
				}
			}
			return
		}
		program.TellMe(true)
		bot.Script(turn{After: "say", Text: "Letter by letter.\n", Hold: true})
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
	if self.app.ur != nil {
		if shown := self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "program", "stop", self.id); !strings.Contains(shown, "Stopped 1 agents") {
			self.app.t.Fatalf("ur program stop: %s", shown)
		}
		return
	}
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
		self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, args...)
		return
	}
	page := self.app.Open("Program", self.id)
	defer page.Close()
	page.Await("the switch", func(page Snapshot) bool { return page.Bool("can_notify") && page.Bool("notifies") != on })
	page.Act("SetNotifies", on)
	page.Await("the switch as the person set it", func(page Snapshot) bool { return page.Bool("notifies") == on && page.Text("making") == "" })
}

// Every end of a program's that ur told its person of, after one more look with ur status.
func (self *App) urTold() (told []string) {
	self.t.Helper()
	self.Ur("status")
	for _, line := range strings.Split(self.ur.shown, "\n") {
		if strings.HasPrefix(line, "ur: program ") || strings.HasPrefix(line, "programs:   program ") {
			told = append(told, strings.TrimSpace(line))
		}
	}
	return told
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
