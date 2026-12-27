//go:build sidecar_alone

package alone

// journey_first_test.go -- journey A, before the set-up: a new account has Burner and Bot, with nobody asked and nothing to wait
// for.

import "testing"

// The person signs up, sees Burner and Bot while the app runs on, and sets this device up. So does the person beside them.
func TestJourneyHasBurnerAndBotAtOnce(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		other := app.Beside(app.kind)
		other.SignUp()
		app.SetUp()
		app.AwaitOnline()
		// they are there at the next start too
		app.Restart()
		app.AwaitShell(true)
		app.AwaitOnline()
	})
}
