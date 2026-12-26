//go:build sidecar_alone

package alone

// journey_spend_test.go -- journey D, money: the balance after a talk, the credits it came from, and an agent that asks for
// a higher limit.

import (
	"encoding/json"
	"strings"
	"testing"
)

// The compute balance under the transfer balance (decision 1424), and what it leads to (T7): the credits that came and what
// was spent.
func TestJourneySeesTheComputeBalance(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "That was a short one."})
		if app.ur != nil {
			bot.Say("Say something short.")
			bot.AwaitReply("That was a short one.")
			app.AwaitUr("the talk among the charges", func() bool { return strings.Contains(app.Ur("compute", "charges"), "chutes") })
			if status := app.Ur("compute", "status"); !strings.Contains(status, "$4.") && !strings.Contains(status, "$5.") {
				t.Fatalf("ur shows no balance: %s", status)
			}
			return
		}
		name := "SidecarComputeBar"
		if app.Name == "browser" {
			name = "ComputeBar"
		}
		bar := app.Open(name)
		defer bar.Close()
		before := bar.Await("the credits", func(page Snapshot) bool {
			return page.Bool("shown") && page.Number("available_nano_usd") == float64(5*usd)
		})
		if before.Number("used_nano_usd") != 0 || before.Number("used_points")+before.Number("set_aside_points")+before.Number("available_points") != 10_000 {
			t.Errorf("%s draws a new balance as %s", app.Name, before)
		}
		bot.Say("Say something short.")
		bot.AwaitReply("That was a short one.")
		bot.AwaitIdle()
		page := app.Open("Compute")
		defer page.Close()
		list := page.Await("the credits and the charge", func(shown Snapshot) bool {
			if len(shown.List("credit_rows")) == 1 && len(shown.List("charge_rows")) != 0 {
				return true
			}
			// a pull on the page
			page.Act("Refresh")
			return false
		})
		if amount := list.List("credit_rows")[0].Number("amount_nano_usd"); amount != float64(5*usd) {
			t.Errorf("%s shows credits of %v nano-USD", app.Name, amount)
		}
		after := bar.Await("the charge in the bar", func(page Snapshot) bool { return 0 < page.Number("used_nano_usd") })
		if sum := after.Number("used_nano_usd") + after.Number("set_aside_nano_usd") + after.Number("available_nano_usd"); sum != after.Number("total_nano_usd") || sum != float64(5*usd) {
			t.Errorf("%s's bar doesn't add up: %s", app.Name, after)
		}
	})
}

// Kind 21: an agent asks for a higher limit for the day. No changes nothing, and yes is what it then has.
func TestJourneyRaisesASpendingLimit(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		bot := app.StartBot()
		app.AddApprovalKey()
		raise := []call{{Name: "compute_budget_raise", Arguments: map[string]any{"period": "day", "amount_usd": json.Number("7.50"), "reason": "The index is long."}}}
		bot.Script(
			turn{After: "say", Calls: raise},
			turn{After: "result", Text: "Then I go slowly."},
			turn{After: "say", Has: "after all", Calls: raise},
			turn{After: "result", Has: "$7.50", Calls: []call{{Name: "compute_balance"}}},
			turn{After: "result", Has: "$7.50", Text: "Then I read it today."},
		)
		bot.Say("Read the whole index.")
		app.Refuse("compute_budget_raise", "7.50")
		bot.AwaitReply("Then I go slowly.")
		bot.AwaitIdle()
		for _, ask := range bot.Heard().Asks {
			if ask.Role == "tool" && strings.Contains(ask.Text, "now $7.50") {
				t.Fatalf("%s raised the limit that the person refused: %+v", app.Name, ask)
			}
		}
		bot.Say("Take the money after all.")
		app.Approve("compute_budget_raise", "7.50")
		bot.AwaitReply("Then I read it today.")
		bot.AwaitScriptEnd()
	})
}
