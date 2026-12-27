//go:build sidecar_alone

package alone

// journey_new_code_test.go -- journey B: the person's 12 words are made anew. The old ones count for nothing from then on, and
// the new ones bring a device back. DESIGN.md §5.9 (the recovery code) and §7.9 (Recovery); DESIGN-UI.md's Recovery code
// (D-UI-96). A plain Team member's are in journey_team_recovery_test.go.

import (
	"slices"
	"strings"
	"testing"
)

func TestJourneyMakesANewCode(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Compute)
		first := app.SetUp()
		if app.ur == nil {
			// a person who leaves before "I wrote them down" changed nothing
			page := app.Open("SetUp")
			page.Await("the code that counts", func(page Snapshot) bool { return page.Text("code_id") == "on" && page.Bool("can_create_code") })
			page.Act("CreateCode")
			page.Await("other words", func(page Snapshot) bool { return page.Text("state_id") == "words" && page.Bool("replaces") })
			page.Close()
			app.Restart()
			app.AwaitOnline()
		}
		second := app.CreateCode()
		if strings.Join(first, " ") == strings.Join(second, " ") {
			t.Fatalf("%s gives the same words again", app.Name)
		}
		app.requireNowhere(second)
		app.Lose()

		back := app.Beside(app.kind)
		back.SignIn(app)
		back.AwaitWaiting()
		if back.ur != nil {
			if shown, err := back.ur.enter(t.Context(), urWords(first), "login", "--recover"); err == nil {
				t.Errorf("ur takes the words that the person replaced: %s", shown)
			}
		} else {
			page := back.openWaiting()
			page.Await("that a code can be entered", func(page Snapshot) bool { return page.Bool("can_enter_code") })
			page.EnterWords(first)
			refused := page.Await("what comes of the old words", func(page Snapshot) bool {
				return page.Text("error_id") != "" || page.Text("code_id") != "" && page.Text("code_id") != "trying"
			})
			if !slices.Contains([]string{"other_code", "not_active"}, refused.Text("error_id")) {
				t.Errorf("%s takes the words that the person replaced: %s", back.Name, refused)
			}
			page.Close()
		}
		back.comeBack(second)
	})
}
