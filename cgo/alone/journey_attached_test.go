//go:build sidecar_alone

package alone

// journey_attached_test.go -- an agent that works on another computer of the person's, seen from this app (DESIGN-UI.md T2;
// INTEGRATION.md BOT-5), and a task for a session that is open in the person's own harness (T19 to T22, BOT-6) while none is.

import (
	"slices"
	"strings"
	"testing"
)

// The person's Bot works on their computer with ur. This app shows the computer, the agent there by its name, and whether it
// works, without the app having begun any of it.
func TestJourneySeesAnAgentOnAnotherComputer(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitOnline()
		app.world.credit(t, app.NetworkId, 5*usd)
		app.AcceptTiers()
		computer := app.Beside("ur")
		computer.SignIn(app)
		app.LetIn(computer, computer.AwaitWaiting())
		computer.AwaitOnline()

		bot := computer.NewBot(privateModel)
		app.manages(computer)
		bot.Script(turn{After: "say", Text: "The tests pass.", Hold: true})
		bot.Say("Run the tests.")
		app.awaitAgentThere(computer, bot.name, "working")
		app.world.letGo(t, bot.talk)
		bot.AwaitReply("The tests pass.")
		bot.AwaitIdle()
		app.awaitAgentThere(computer, bot.name, "idle")
	})
}

// At this device, its person has the key of its harness stand in the network: under Harnesses, once the Bot was opened here. The
// person's other devices list it from then on, and it can manage theirs.
func (self *App) registerHarnessKey() {
	self.t.Helper()
	if self.ur != nil {
		unlocking := self.unlocking(true)
		unlocking.optional = true
		self.UrAnswering([]typed{urYes, unlocking}, "harness", "register-key")
		return
	}
	screen := self.openBotScreen()
	defer screen.Close()
	screen.Await("the Bot", func(page Snapshot) bool { return page.Text("read.state") == "content" })
	page := self.Open("Harnesses")
	defer page.Close()
	page.Act("ReviewKey")
	review := page.Await("this device's key", func(page Snapshot) bool { return slices.Contains([]string{"review", "failed"}, page.Text("key.state")) })
	if review.Text("key.state") != "review" || review.Text("key.device_id") == "" || !strings.HasPrefix(review.Text("key.fingerprint"), "SHA256:") {
		self.t.Fatalf("%s doesn't show its own key: %s", self.Name, review)
	}
	page.Act("DecideKey", int64(review.Number("key.review")), true)
	end := page.Await("that the key stands", func(page Snapshot) bool {
		return slices.Contains([]string{"registered", "failed"}, page.Text("key.state"))
	})
	if end.Text("key.state") != "registered" {
		self.t.Fatalf("%s doesn't register its key: %s", self.Name, end)
	}
}

// Has this device manage what computer, another of the person's, has open: both keys stand. Nothing where they are one.
func (self *App) manages(computer *App) {
	self.t.Helper()
	if computer == self {
		return
	}
	computer.registerHarnessKey()
	if self.Name != "browser" {
		// ur.io's page has its key registered by its harness's page, not by this list
		self.registerHarnessKey()
	}
}

// Harnesses: the agent name on computer, once it is as status says.
func (self *App) awaitAgentThere(computer *App, name string, status string) {
	self.t.Helper()
	if self.ur != nil {
		self.awaitUr("the agent "+name+" "+status, func() bool {
			shown, err := self.ur.enter(self.t.Context(), nil, "harness", "ls", "--device="+computer.sidecarId(), "--live")
			return err == nil && strings.Contains(shown, name) && strings.Contains(shown, status)
		})
		return
	}
	page := self.Open("Harnesses")
	defer page.Close()
	page.Await("the agent "+name+" "+status, func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if agent := row.Row("agents", "name", name); row.Text("kind") == "device" && agent != nil {
				return agent.Text("status") == status
			}
		}
		return false
	})
}

// With no session open anywhere, a task for one goes nowhere, and the app says why.
func TestJourneySendsATaskWithNoSessionOpen(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		app.AcceptTiers()
		if app.ur != nil {
			if shown, err := app.ur.enter(t.Context(), nil, "run", "--model=opus", "Fix the flaky test."); err == nil {
				t.Errorf("ur sends a task to a session that nobody opened: %s", shown)
			}
			return
		}
		page := app.Open("AttachedRuns")
		defer page.Close()
		page.Await("the runs", func(page Snapshot) bool {
			return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
		})
		page.Act("Send", "", "opus", "", "auto", "Fix the flaky test.")
		page.Await("that no session is open", func(page Snapshot) bool { return page.Text("send.step") == "no_session" })
		page.Act("CancelSend")
		if shown := page.Await("an end of it", func(page Snapshot) bool { return page.Text("send.step") == "" }); shown.Number("run_count") != 0 {
			t.Errorf("%s has a run of a task that went nowhere: %s", app.Name, shown)
		}
	})
}
