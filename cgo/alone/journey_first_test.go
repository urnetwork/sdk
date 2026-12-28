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

// The connection ends before the server says whether the new account has Burner and Bot, and the person quits the app. At its
// next start they are there: Windows' and Linux's app then holds no sign-in to the account, and asks by its device's client.
func TestJourneyHasBurnerAndBotAfterALostAnswer(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.signUpWith("signup.example", func() { app.world.loseShell(t, app.NetworkId, true) })
		if app.ur == nil {
			// ur has no shell to ask for
			app.Until("asked for Burner and Bot", func() bool { return 0 < app.world.loseShell(t, app.NetworkId, true) })
			app.AwaitShell(false)
			app.Quit()
			app.world.loseShell(t, app.NetworkId, false)
			app.start()
			app.AwaitShell(true)
		}
		app.SetUp()
	})
}
