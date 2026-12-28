//go:build sidecar_alone

package alone

// journey_plan_not_offered_test.go -- a plan of another company that nobody can connect yet: xAI has given us no way for a person to
// sign in to Grok under our own name, so the signed list that every app reads has no line for it (DESIGN-COMPUTE.md 30.3).

import (
	"strings"
	"testing"
)

// No app offers it, asks a yes for it or sends anybody to the company, and none says why in words of our papers.
func TestJourneySeesThatNoPlanConnects(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		const plan = "grok"
		app.SignUp()
		app.SetUpWithCode()
		app.AwaitOnline()
		if app.ur != nil {
			shown, err := app.ur.enter(t.Context(), []typed{{prompt: "[y/N] ", answer: "n", optional: true}}, "plan", "connect", plan)
			if err == nil || strings.Contains(shown, "[y/N]") {
				t.Errorf("ur asks for a yes to %s, which can't be connected: %v: %s", plan, err, shown)
			}
			if number := designNumberPattern.FindString(shown); number != "" || !strings.Contains(shown, "can't be connected now") {
				t.Errorf("ur doesn't say in a person's words that %s can't be connected: %s", plan, shown)
			}
			if listed := app.Ur("plan", "ls"); strings.Contains(listed, plan) {
				t.Errorf("ur lists a plan that can't be connected: %s", listed)
			}
			return
		}
		page, _ := app.openPlansOfOthers()
		defer page.Close()
		none := func(page Snapshot) bool { return page.Row("plans", "key", plan) == nil }
		if shown := page.Await("the plans", planShown); !none(shown) {
			t.Errorf("%s shows a plan that can't be connected: %s", app.Name, shown)
		}
		page.Act("Connect", plan)
		if after := page.Await("the page as it was", planShown); !none(after) || after.at("step") != nil {
			t.Errorf("%s starts a sign-in to a plan that can't be connected: %s", app.Name, after)
		}
	})
}

func planShown(page Snapshot) bool { return planOn(page) != nil }
