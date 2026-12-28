//go:build sidecar_alone

package alone

// journey_model_providers_test.go -- a company without verified hardware charges a call more than it was allowed to cost (row
// model-providers of sidecar's EVERY-APP.md; DESIGN-COMPUTE 44, T60). The person is told, stops using it, takes it up again
// and keeps it, all in the same app, and what the company was asked says where the calls went.

import (
	"strings"
	"testing"
)

// The company, as the pages and ur name it, and its one model (the server's alone_world_direct_test.go).
const (
	directCompany     = "engy"
	directCompanyName = "Engy"
	directModel       = "journey-70b"
)

// The company's model, as the picker and ur know it.
func (self *App) directModelName() string {
	self.t.Helper()
	if self.ur == nil {
		return directModel
	}
	listed := self.Ur("models", "--all")
	for _, field := range strings.Fields(listed) {
		if strings.HasPrefix(field, directCompany+"-"+directModel) {
			return field
		}
	}
	self.t.Fatalf("ur lists no %s: %s", directModel, listed)
	return ""
}

// The company's row, once is says so of it.
func (self *View) awaitCompany(what string, is func(row Snapshot) bool) (row Snapshot) {
	self.app.t.Helper()
	self.Await(what, func(page Snapshot) bool {
		if id := page.Text("error_id"); id != "" {
			self.app.t.Fatalf("%s doesn't take the person's answer: %s: %s", self.app.Name, id, page)
		}
		row = page.Row("rows", "key", directCompany)
		return row != nil && is(row)
	})
	return row
}

// The app says that the company charged past a budget, and asks its person whether to keep it.
func (self *App) awaitOvercharge() {
	self.t.Helper()
	if self.ur != nil {
		self.Until("told of the charge", func() bool {
			return strings.Contains(self.Ur("status"), directCompanyName+" charged past a budget: ur compute providers")
		})
		if shown := self.Ur("compute", "providers"); !strings.Contains(shown, "Keep using "+directCompanyName+"? Choose keep or stop.") {
			self.t.Fatalf("ur doesn't ask whether to keep the company: %s", shown)
		}
		return
	}
	page := self.Open("ModelProviders")
	defer page.Close()
	row := page.awaitCompany("the question whether to keep the company", func(row Snapshot) bool { return row.Bool("question") })
	if !row.Bool("can_keep") || !row.Bool("can_stop") || row.Number("overrun_nano_usd") <= 0 || row.Text("name") != directCompanyName {
		self.t.Fatalf("%s doesn't say what was charged, or takes no answer: %s", self.Name, row)
	}
}

// The person's answer about the company: keep, stop or resume. With yes false they look at what it does, and leave it.
func (self *App) answerCompany(answer string, yes bool) {
	self.t.Helper()
	state := map[string]string{"keep": "kept", "stop": "stopped", "resume": "in_use"}[answer]
	if self.ur != nil {
		said := urNo
		if yes {
			said = urYes
		}
		shown, err := self.ur.enter(self.t.Context(), []typed{said}, "compute", "providers", answer, directCompany)
		if (err == nil) != yes {
			self.t.Fatalf("ur compute providers %s, answered %v: %v: %s", answer, yes, err, shown)
		}
		if yes {
			self.awaitCompanyState(state)
		}
		return
	}
	page := self.Open("ModelProviders")
	defer page.Close()
	before := page.awaitCompany("that the company can be answered: "+answer, func(row Snapshot) bool { return row.Bool("can_" + answer) })
	page.Act("Ask", directCompany, answer)
	review := page.Await("what "+answer+" does", func(page Snapshot) bool { return page.Text("review.answer") == answer })
	if answer == "stop" && review.Number("review.stop_count")+review.Number("review.move_count") == 0 {
		self.t.Errorf("%s doesn't say what stops with the company: %s", self.Name, review)
	}
	if !yes {
		page.Act("CancelAnswer")
		page.Await("the page without the question", func(page Snapshot) bool { return page.at("review") == nil })
		page.awaitCompany("the company as it was", func(row Snapshot) bool { return row.Text("state") == before.Text("state") && !row.Bool("sending") })
		return
	}
	page.Act("Answer", review.Text("review.revision"))
	page.awaitCompany("the company "+state, func(row Snapshot) bool { return row.Text("state") == state && !row.Bool("sending") })
}

// How the network stands to the company, as the app says it when it is opened anew.
func (self *App) awaitCompanyState(state string) (row Snapshot) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("saying that the company is "+state, func() bool {
			return strings.Contains(self.Ur("compute", "providers"), directCompanyName+" ("+directCompany+")  "+strings.ReplaceAll(state, "_", " "))
		})
		return nil
	}
	page := self.Open("ModelProviders")
	defer page.Close()
	return page.awaitCompany("the company "+state, func(row Snapshot) bool { return row.Text("state") == state })
}

// The card of a call that the network's own rules refuse, which ur has in the terminal. A call that fails for another
// reason is no pass.
func (self *bot) awaitRefusedModel() (page *View, key string) {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await("failed: model_refused")
		return nil, ""
	}
	page = self.app.Open("RunRequests")
	page.Act("SetAgent", self.agentId)
	page.Await("the card of the refused model", func(page Snapshot) bool {
		request := page.Row("requests", "purpose", "model_failure")
		if request == nil {
			return false
		}
		if code := request.Text("code"); code != "model_refused" {
			self.app.t.Fatalf("%s's call failed by %s, and not by the network's rules: %s", self.app.Name, code, request)
		}
		key = request.Text("key")
		return request.Bool("can_answer") && request.Row("options", "choice", "retry") != nil
	})
	return page, key
}

// The person tries the refused call again.
func (self *bot) retryRefused(page *View, key string) {
	self.app.t.Helper()
	if page == nil {
		self.terminal.Type("retry")
		return
	}
	page.answerRequest(key, "retry")
	page.Close()
}

func TestJourneyDecidesOnAProviderThatChargedMore(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		// ur.io takes no stop without the passkey
		app.AddApprovalKey()
		app.world.credit(t, app.NetworkId, 5*usd)
		app.AcceptTiers()
		app.CallModelsDirectly()

		bot := app.NewBot(app.directModelName())
		// by the company's own count a dear answer reached its limit, so the harness asks for the rest of it
		rest := turn{After: "say", Has: "Your answer was cut at the output token limit.", Text: "That was all."}
		bot.Script(
			turn{After: "say", Has: "What do you cost?", Text: "The first answer was dear."}, rest,
			turn{After: "say", Has: "what do you cost now?", Text: "You took me back."}, rest,
			turn{After: "say", Has: "Are you still here?", Text: "You kept me."}, rest,
		)
		app.world.overcharge(t, bot.talk)
		bot.Say("What do you cost?")
		bot.AwaitReply("The first answer was dear.")
		bot.AwaitIdle()
		app.awaitOvercharge()

		// what a stop does is looked at first, and nothing has stopped
		app.answerCompany("stop", false)
		app.answerCompany("stop", true)
		asked := len(bot.Heard().Asks)
		bot.Say("And what do you cost now?")
		page, card := bot.awaitRefusedModel()
		if asks := bot.Heard().Asks; len(asks) != asked {
			t.Fatalf("%s calls a company that its person stopped: %+v", app.Name, asks)
		}

		// taken up again, the next charge past a budget asks anew
		app.answerCompany("resume", true)
		app.world.overcharge(t, bot.talk)
		bot.retryRefused(page, card)
		bot.AwaitReply("You took me back.")
		bot.AwaitIdle()
		app.awaitOvercharge()
		app.answerCompany("keep", true)

		// a company that was kept goes on though it does it again, and is asked about no more
		app.world.overcharge(t, bot.talk)
		bot.Say("Are you still here?")
		bot.AwaitReply("You kept me.")
		bot.AwaitIdle()
		if asks := bot.AwaitScriptEnd().Asks; len(asks) != asked+4 {
			t.Errorf("%s asked the company %d times, not %d: %+v", app.Name, len(asks), asked+4, asks)
		}
		app.Restart()
		app.AwaitOnline()
		if row := app.awaitCompanyState("kept"); row.Bool("question") {
			t.Errorf("%s asks again about a company that its person kept: %s", app.Name, row)
		}
	})
}
