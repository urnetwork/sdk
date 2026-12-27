//go:build sidecar_alone

package alone

// journey_own_plan_test.go -- a person who pays OpenAI for ChatGPT already lets their agents use that plan, from any one app and
// on any plan of ours (DESIGN-COMPUTE.md 30; DESIGN-UI.md A6, T23, T61). They sign in on each device by itself, and the login
// stays there. ur.io can't connect ChatGPT by design (30.12): its row says to connect in an app, and that is its whole journey.

import (
	"testing"
)

// The person pays nothing for it here, reads what OpenAI gets to see before it is connected, and is told when the plan is at its
// limit, though OpenAI doesn't say until when. Nothing is asked meanwhile, and the task goes on once they have it tried again.
func TestJourneyUsesItsOwnPlan(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.AwaitOnline()
		if app.Name == "browser" {
			app.requirePlanElsewhere()
			return
		}
		app.AcceptTiers()

		app.requireNoPlan()
		app.ConnectPlan(false)
		app.requireNoPlan()
		app.ConnectPlan(true)

		bot := app.NewBot(app.modelNameOf(ownPlanModel))
		app.world.limitPlan(t, bot.talk, false)
		bot.Script(turn{After: "say", Text: "Your plan opens this."})
		bot.Say("Who pays for you?")
		bot.AwaitReply("Your plan opens this.")
		bot.AwaitIdle()

		// nothing is asked of the company while its limit stands, and the task goes on afterwards
		app.world.limitPlan(t, bot.talk, true)
		bot.Script(turn{After: "say", Text: "I am back."})
		bot.Say("And now?")
		bot.WaitForPlan()
		if asks := bot.Heard().Asks; len(asks) != 1 {
			t.Errorf("%s goes on with a plan that is at its limit: %+v", app.Name, asks)
		}
		app.world.limitPlan(t, bot.talk, false)
		app.TryPlanAgain()
		bot.AwaitReply("I am back.")
		bot.AwaitIdle()
		asks := bot.AwaitScriptEnd().Asks
		if len(asks) != 2 {
			t.Errorf("%s asked the plan %d times: %+v", app.Name, len(asks), asks)
		}
		for _, ask := range asks {
			if ask.Key != ownPlanKey || ask.Model != ownPlanModel {
				t.Errorf("%s asked something else than its person's plan: %+v", app.Name, ask)
			}
		}
		// the person had no credit here, so nothing but the plan could have paid
		app.requireCharged(0, 0)

		app.DisconnectPlan(false)
		if !app.world.planTakes(t, bot.talk) {
			t.Fatalf("%s ended a login that its person keeps", app.Name)
		}
		app.DisconnectPlan(true)
		app.requireNoPlan()
		app.requireModelGone(ownPlanModel)
		if app.world.planTakes(t, bot.talk) {
			t.Errorf("%s says that the login ended, and the company still takes it", app.Name)
		}
	})
}

// The login is the device's own: the person's second device has none until they sign in there too, what they allow on the one
// counts for that one, and ending it there leaves the other's. Runs that nobody started may use it only once they said so, and
// that is still so after a restart.
func TestJourneyKeepsAPlanOnItsDevice(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.AwaitOnline()
		if app.Name == "browser" {
			app.requirePlanElsewhere()
			return
		}
		app.ConnectPlan(true)
		app.requirePlan(false)
		app.SetPlanInBackground(true)
		app.Restart()
		app.AwaitOnline()
		app.requirePlan(true)

		second := app.Second()
		if second.Name == "browser" {
			second.requirePlanElsewhere()
		} else {
			second.requireNoPlan()
			second.ConnectPlan(true)
			second.requirePlan(false)
		}
		app.SetPlanInBackground(false)
		app.requirePlan(false)
		app.DisconnectPlan(true)
		app.requireNoPlan()
		if second.Name != "browser" {
			second.requirePlan(false)
		}
	})
}
