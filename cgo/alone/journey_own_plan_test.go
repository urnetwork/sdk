//go:build sidecar_alone

package alone

// journey_own_plan_test.go -- a person who pays a company for a plan already lets their agents use it, from any one app
// (DESIGN-COMPUTE.md 30). It is red in every app until a release signs in to a plan at all: the owner's check of the companies'
// terms comes first (sidecar's PlanSettings.SignInOn, QD-1772), and no journey turns that on. What a person sees until then is
// TestJourneySeesThatNoPlanConnects'. ur.io can't connect ChatGPT by design: a page has no address that its sign-in returns to
// (30.12), so the browser stays red after that.

import (
	"testing"
	"time"
)

func TestJourneyUsesItsOwnPlan(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		app.AcceptTiers()

		app.requireNoPlan()
		app.ConnectPlan(false)
		app.requireNoPlan()
		app.ConnectPlan(true)

		bot := app.NewBot(app.modelNameOf(ownPlanModel))
		app.world.limitPlan(t, bot.talk, 0)
		bot.Script(turn{After: "say", Text: "Your plan opens this."})
		bot.Say("Who pays for you?")
		bot.AwaitReply("Your plan opens this.")
		bot.AwaitIdle()

		// nothing is asked of the company while its limit stands, and the task goes on by itself afterwards
		reset := app.world.limitPlan(t, bot.talk, 150)
		bot.Script(turn{After: "say", Text: "I am back."})
		bot.Say("And now?")
		bot.WaitForPlan(reset)
		if asks := bot.Heard().Asks; len(asks) != 1 && time.Now().UnixMilli() < reset {
			t.Errorf("%s asks a plan that is at its limit: %+v", app.Name, asks)
		}
		bot.AwaitReply("I am back.")
		bot.AwaitIdle()
		if time.Now().UnixMilli() < reset {
			t.Errorf("%s went on before the plan did", app.Name)
		}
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
