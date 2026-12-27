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
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "That was a short one."})
		bar := app.OpenBalance()
		defer bar.Close()
		before := bar.Await("the credits", func(now Snapshot) bool {
			return now.Bool("shown") && now.Number("available_nano_usd") == float64(5*usd)
		})
		if before.Number("used_nano_usd") != 0 {
			t.Errorf("%s draws a new balance as %s", app.Name, before)
		}
		bar.requireWhole(before, 5*usd)
		bot.Say("Say something short.")
		bot.AwaitReply("That was a short one.")
		bot.AwaitIdle()
		if app.ur != nil {
			// the server shows them to the person, not to a computer that a key added
			app.awaitUrAsPerson("the talk among the charges", func(shown string) bool { return strings.Contains(shown, "chutes") }, "compute", "charges")
			bar.requireWhole(bar.Await("the charge in the balance", func(now Snapshot) bool { return 0 < now.Number("used_nano_usd") }), 5*usd)
			return
		}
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
		bar.requireWhole(bar.Await("the charge in the bar", func(now Snapshot) bool { return 0 < now.Number("used_nano_usd") }), 5*usd)
	})
}

// The balance is there only while the beta is on for the account (decision 1429): it comes as the person is admitted and goes as
// they leave, while the app runs, and without it nothing is asked of compute.
func TestJourneySeesTheBalanceOnlyInTheBeta(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUpOutside()
		app.world.credit(t, app.NetworkId, 5*usd)
		app.requireOutside()
		bar := app.OpenBalance()
		defer bar.Close()
		if asked := bar.requireNone(); asked != 0 {
			t.Errorf("%s asked compute %d times for an account outside the beta", app.Name, asked)
		}

		app.GetIn()
		app.SetUp()
		app.AwaitOnline()
		bar.Await("the balance", func(now Snapshot) bool {
			return now.Bool("shown") && now.Number("available_nano_usd") == float64(5*usd)
		})
		if app.ur != nil {
			return
		}

		app.LeaveBeta()
		app.awaitOutside()
		asked := bar.requireNone()
		if more := bar.requireNone(); more != asked {
			t.Errorf("%s asks compute on after its person left the beta: %v", app.Name, app.world.computeAsked(t, app.NetworkId))
		}
	})
}

// Kind 21: an agent asks for a higher limit for the day. No changes nothing, and yes is what it then has. On its person's own
// device it is told where the money went too.
func TestJourneyRaisesASpendingLimit(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		app.AddApprovalKey()
		raise := []call{{Name: "compute_budget_raise", Arguments: map[string]any{"period": "day", "amount_usd": json.Number("7.50"), "reason": "The index is long."}}}
		bot.Script(
			turn{After: "say", Has: "the whole index", Calls: raise},
			waitsForYes(),
			turn{After: "say", Has: refusedByThem, Text: "Then I go slowly."},
			turn{After: "say", Has: "after all", Calls: raise},
			waitsForYes(),
			turn{After: "say", Has: approvedAndRan, Calls: []call{{Name: "compute_balance"}}},
			turn{After: "result", Has: "$7.50", Calls: []call{{Name: "compute_spend", Arguments: map[string]any{"by": "model"}}}},
			turn{After: "result", Has: "compute credits went", Text: "Then I read it today."},
		)
		bot.Say("Read the whole index.")
		app.Refuse("compute_budget_raise", "7.50")
		bot.AwaitReply("Then I go slowly.")
		bot.AwaitIdle()
		for _, ask := range bot.Heard().Asks {
			if strings.Contains(ask.Text, "now $7.50") {
				t.Fatalf("%s raised the limit that the person refused: %+v", app.Name, ask)
			}
		}
		bot.Say("Take the money after all.")
		app.Approve("compute_budget_raise", "7.50")
		bot.AwaitReply("Then I read it today.")
		bot.AwaitScriptEnd()
	})
}
