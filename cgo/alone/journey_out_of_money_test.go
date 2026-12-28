//go:build sidecar_alone

package alone

// journey_out_of_money_test.go -- the balance ends while an agent is at work: the task stands still and says why, the person
// adds credit in the same app, and the task goes on where it was.

import (
	"strings"
	"testing"
)

// The card that an agent shows when its model can't be paid, another one than answered. ur has it in the terminal.
func (self *bot) awaitOutOfMoney(answered string) (page *View, key string) {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await("insufficient_quota")
		self.terminal.Await("add credit")
		return nil, ""
	}
	page = self.app.Open("RunRequests")
	page.Act("SetAgent", self.agentId)
	page.Await("the card of the empty balance", func(page Snapshot) bool {
		for _, request := range page.List("requests") {
			if request.Text("purpose") != "model_failure" || request.Text("key") == answered {
				continue
			}
			if request.Text("reason") != "balance" || request.Row("options", "choice", "add_credit") == nil || request.Row("options", "choice", "retry") == nil {
				self.app.t.Fatalf("%s doesn't offer to add credit: %s", self.app.Name, request)
			}
			key = request.Text("key")
			return request.Bool("can_answer")
		}
		return false
	})
	return page, key
}

// The person taps one of the card's choices.
func (self *View) answerRequest(key string, choice string) {
	self.app.t.Helper()
	page := self.Await("the choice "+choice, func(page Snapshot) bool {
		request := page.Row("requests", "key", key)
		return request.Bool("can_answer") && request.Row("options", "choice", choice) != nil
	})
	self.Act("Choose", key, page.Row("requests", "key", key).Row("options", "choice", choice).Text("option"))
}

// DESIGN-COMPUTE 7.4: where the balance ran out, the person who may buy is offered to add credit, and the choice stands until
// they try again. Nothing is asked of the model meanwhile, nothing that was done is done twice, and only what they paid is
// charged.
func TestJourneyRunsOutOfMoneyAndGoesOn(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Text: "I begin with the list.\n", Hold: true, Calls: []call{{Name: "write", Arguments: map[string]any{"path": "guests.txt", "content": "Ada\nGrace\n"}}}},
			turn{After: "result", Text: "The list is written, and I was paid for."},
		)
		bot.Say("Write the guest list.")
		bot.AwaitReply("I begin with the list.")

		bar := app.OpenBalance()
		defer bar.Close()
		// what the call may still cost at most is set aside, and others spend the rest
		held := bar.Await("what the call set aside", func(now Snapshot) bool { return 0 < now.Number("set_aside_nano_usd") })
		app.othersSpend(int64(held.Number("available_nano_usd")))
		bar.Await("that nothing is left", func(now Snapshot) bool { return now.Number("available_nano_usd") == 0 })
		asked := len(bot.Heard().Asks)
		app.world.letGo(t, bot.talk)

		page, key := bot.awaitOutOfMoney("")
		if asks := bot.Heard().Asks; len(asks) != asked {
			t.Errorf("%s's agent asked a model that nobody pays: %+v", app.Name, asks)
		}
		// it is asked again after that choice, for when the credit is there
		if page == nil {
			bot.terminal.Type("add credit")
			bot.terminal.Await("add credit")
		} else {
			page.answerRequest(key, "add_credit")
			page.Close()
			page, key = bot.awaitOutOfMoney(key)
		}

		if app.sellsInStore() {
			app.BuyCompute("mini", 0)
		} else {
			app.BuyCompute("", 10)
		}
		bar.Await("the new credit", func(now Snapshot) bool { return float64(4*usd) < now.Number("available_nano_usd") })
		if asks := bot.Heard().Asks; len(asks) != asked {
			t.Errorf("%s's agent went on before its person said so: %+v", app.Name, asks)
		}
		if page == nil {
			bot.terminal.Type("retry")
		} else {
			page.answerRequest(key, "retry")
			page.Close()
		}
		bot.AwaitReply("The list is written, and I was paid for.")
		written := 0
		for _, ask := range bot.AwaitScriptEnd().Asks {
			if ask.Role == "tool" && strings.Contains(ask.Text, "guests.txt") {
				written++
			}
		}
		if written != 1 {
			t.Errorf("%s's agent did its step %d times", app.Name, written)
		}
		if !app.sellsInStore() {
			app.requireCharged(1, 1000)
		}
	})
}
