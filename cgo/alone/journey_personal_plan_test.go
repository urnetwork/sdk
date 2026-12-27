//go:build sidecar_alone

package alone

// journey_personal_plan_test.go -- a ChatGPT or Grok plan of the person's own. No release signs in to one before the owner's
// check of the companies' terms is recorded (sidecar's PlanSettings.SignInOn, QD-1772), and no journey turns that on. So this
// one shows only what a person meets until then. The list's row of these plans is TestJourneyUsesItsOwnPlan's
// (journey_own_plan_test.go), which is red for as long.

import (
	"strings"
	"testing"
)

func TestJourneySeesThatNoPlanConnects(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		for _, plan := range []string{"chatgpt", "grok"} {
			if app.ur != nil {
				shown, err := app.ur.enter(t.Context(), []typed{{prompt: "[y/N] ", answer: "n", optional: true}}, "plan", "connect", plan)
				if err == nil || strings.Contains(shown, "[y/N]") {
					t.Errorf("ur asks for a yes to %s, which can't be connected: %v: %s", plan, err, shown)
				}
				if number := designNumberPattern.FindString(shown); number != "" || strings.Contains(shown, "owner's check") {
					t.Errorf("ur says why not in words of our papers: %s", shown)
				}
				continue
			}
			page := app.Open("PersonalPlans")
			row := page.Await("the plan "+plan, func(page Snapshot) bool {
				return page.Text("read.state") == "content" && page.Row("plans", "key", plan) != nil || page.Text("read.state") == "unavailable"
			}).Row("plans", "key", plan)
			// a plan that the release's policy doesn't name is off, and each app says so beside it
			if row.Bool("can_connect") || row != nil && row.Text("connect_error") == "" && row.Text("state") != "off" {
				t.Errorf("%s offers a plan that can't be connected, or doesn't say why not: %s", app.Name, row)
			}
			page.Act("Connect", plan)
			if after := page.Await("the page as it was", func(Snapshot) bool { return true }); after.Text("step.address") != "" || after.Text("step.code") != "" {
				t.Errorf("%s sends the person to the company: %s", app.Name, after)
			}
			page.Close()
		}
	})
}
