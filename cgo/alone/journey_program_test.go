//go:build sidecar_alone

package alone

// journey_program_test.go -- journeys D and E, programs: what the Bot was once asked to do is kept, shared, taken over by
// somebody else, and done again by itself.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A person whose storage is with us, and their Bot. Where a network keeps its storage itself, as StartBot's does, their computer
// proves to our server whose link it is (DESIGN-COMPUTE.md QD-1984), and here the log that we hold says it.
func (self *App) startBotStoredWithUs() *bot {
	self.t.Helper()
	self.SignUp()
	self.Pay(Compute)
	self.SetUp()
	self.AwaitOnline()
	self.world.credit(self.t, self.NetworkId, 5*usd)
	self.AcceptTiers()
	return self.NewBot(privateModel)
}

// T13, T14, T16, kind 28: a link that anyone may open, refused once and then approved. The person's own computer answers it, and one
// alone is enough for that (decision 1423), wherever the network's storage is.
func TestJourneySharesAProgramOnOwnStorage(t *testing.T) {
	t.Parallel()
	journeySharesAProgram(t, (*App).StartBot)
}

func TestJourneySharesAProgramOnCompute(t *testing.T) {
	t.Parallel()
	journeySharesAProgram(t, (*App).startBotStoredWithUs)
}

func journeySharesAProgram(t *testing.T, start func(app *App) *bot) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := start(app)
		app.AddApprovalKey()
		bot.Script(turn{After: "say", Text: "Water them on Monday."})
		bot.Say("When do I water the plants?")
		bot.AwaitReply("Water them on Monday.")
		bot.AwaitIdle()
		program := bot.Program()
		refused := program.Share()
		app.Refuse("program_share")
		if link := refused.AwaitEnd(); link != "" {
			t.Fatalf("%s shares what the person refused: %s", app.Name, link)
		}
		approved := program.Share()
		app.Approve("program_share")
		link := approved.AwaitEnd()
		if !strings.HasPrefix(link, "https://") {
			t.Fatalf("%s has no link for the approved share: %q", app.Name, link)
		}
		app.requireNoRequest("program_share")
		if !app.hasPorts() {
			// a phone and a browser answer nobody, so the person reads that before they make the link
			if approved.warning != "none" {
				t.Fatalf("%s makes a link that nothing answers and says %q", app.Name, approved.warning)
			}
			return
		}
		stranger := app.Beside(app.colleague())
		app.Until("answering whoever opens the program's link", func() bool {
			seen := stranger.visit(link, "none")
			return seen.Status == 200 && strings.Contains(seen.Body, link[strings.LastIndex(link, "/"):]+"/graph")
		})
	})
}

// Decisions 1472 and 1277: on one computer alone its own unlock says yes to a link that lasts, since the person started it. It
// stands in the list of what lasts, where the same app ends it, and then the link answers nobody.
func TestJourneyTakesBackALinkOnOwnStorage(t *testing.T) {
	t.Parallel()
	journeyTakesBackALink(t, (*App).StartBot)
}

func TestJourneyTakesBackALinkOnCompute(t *testing.T) {
	t.Parallel()
	journeyTakesBackALink(t, (*App).startBotStoredWithUs)
}

func journeyTakesBackALink(t *testing.T, start func(app *App) *bot) {
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := start(app)
		app.AddApprovalKey()
		bot.Script(turn{After: "say", Text: "Water them on Monday."})
		bot.Say("When do I water the plants?")
		bot.AwaitReply("Water them on Monday.")
		bot.AwaitIdle()
		share := bot.Program().Share()
		app.Approve("program_share")
		link := share.AwaitEnd()
		if !strings.HasPrefix(link, "https://") {
			t.Fatalf("%s has no link for the approved share: %q", app.Name, link)
		}
		var stranger *App
		if app.hasPorts() {
			stranger = app.Beside(app.colleague())
			app.Until("answering whoever opens the link", func() bool { return stranger.visit(link, "none").Status == 200 })
		}
		app.TakeBack("program_share", false)
		app.TakeBack("program_share", true)
		app.requireNoRequest("program_share")
		if stranger != nil {
			app.Until("answering nobody at a link that was taken back", func() bool { return stranger.visit(link, "none").Status != 200 })
		}
	})
}

// T15, T17, T14: a second person gets the file, reads and trusts it, and runs it. A changed file is asked about again.
func TestJourneyTakesOverAProgram(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "Water them on Monday."})
		bot.Say("When do I water the plants?")
		bot.AwaitReply("Water them on Monday.")
		bot.AwaitIdle()
		program := bot.Program()

		other := app.Beside(app.kind)
		other.StartBot()
		give := func(name string) string {
			content, err := os.ReadFile(program.Export(name))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(other.directory, name)
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		}
		imported := other.ImportProgram(give("plants.agentx"))
		if imported.IsTrusted() {
			t.Fatalf("%s trusts a program that nobody has read", other.Name)
		}
		imported.Trust("When do I water the plants?")
		bot.Script(turn{After: "say", Text: "Monday it is, for you too."})
		imported.Run("Monday it is, for you too.")

		bot.Script(turn{After: "say", Has: "Friday", Text: "Then on Friday."})
		bot.Say("And if I am away until Friday?")
		bot.AwaitReply("Then on Friday.")
		bot.AwaitIdle()
		if changed := other.ImportProgram(give("plants2.agentx")); changed.IsTrusted() {
			t.Fatalf("%s trusts a changed program as it did the one before", other.Name)
		}
	})
}

// T18, kind 29: refused; approved and due while the app is open; approved and due while the app is closed, and then run
// once it is open again.
func TestJourneySchedulesAProgram(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		app.AddApprovalKey()
		bot.Script(turn{After: "say", Text: "Three letters came."})
		bot.Say("How many letters came?")
		bot.AwaitReply("Three letters came.")
		bot.AwaitIdle()
		program := bot.Program()
		soon := func(in time.Duration) time.Time { return time.Now().Add(in + time.Minute).Truncate(time.Minute) }

		refused := program.Schedule(soon(time.Hour))
		app.Refuse("program_schedule")
		if refused.AwaitEnd() {
			t.Fatalf("%s schedules what the person refused", app.Name)
		}

		bot.Script(turn{After: "say", Text: "Two letters came by the hour."})
		open := program.Schedule(soon(2 * time.Minute))
		app.Approve("program_schedule")
		if !open.AwaitEnd() {
			t.Fatalf("%s keeps no schedule that the person approved", app.Name)
		}
		bot.AwaitScriptEnd()

		at := soon(2 * time.Minute)
		closed := program.Schedule(at)
		app.Approve("program_schedule")
		if !closed.AwaitEnd() {
			t.Fatalf("%s keeps no second schedule that the person approved", app.Name)
		}
		bot.Close()
		app.Quit()
		bot.Script(turn{After: "say", Text: "One letter came while you were away."})
		time.Sleep(time.Until(at.Add(20 * time.Second)))
		if left := bot.Heard().Left; left != 1 {
			t.Fatalf("the model was asked while %s was closed", app.Name)
		}
		app.start()
		app.AwaitOnline()
		bot.AwaitScriptEnd()
	})
}
