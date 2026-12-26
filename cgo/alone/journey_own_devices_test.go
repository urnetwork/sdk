//go:build sidecar_alone

package alone

// journey_own_devices_test.go -- journey B: a person's devices beside each other. Rows storage-pair (ST18, HOME-2; DESIGN.md §7.9's
// pair) and sessions (A1, START-4) of plan/w8/EVERY-APP.md. A browser's own storage pairs with none (DESIGN.md §18's D-SDK-40).

import "testing"

// Two devices on Community that each hold their own data reach each other once the person compared one number on both, and never
// after they said that the numbers differ. Either of them ends it for both.
func TestJourneyPairsTwoDevices(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.SetUp()
		second := app.Beside(app.colleague())
		second.SignIn(app)
		second.SetUp()

		pair := func(same bool) {
			t.Helper()
			app.OpenPairing()
			second.OpenPairing()
			app.PairWith(second, func(here string) bool {
				second.PairWith(app, func(there string) bool {
					if len(here) != 60 || there != here {
						t.Errorf("%s shows the number %s and %s %s", app.Name, here, second.Name, there)
					}
					return same
				})
				return same
			})
		}
		pair(false)
		app.AwaitPaired(false)
		second.AwaitPaired(false)
		pair(true)
		app.AwaitPaired(true)
		second.AwaitPaired(true)
		app.Restart()
		app.AwaitOnline()
		app.AwaitPaired(true)
		app.Unpair(second)
		app.AwaitPaired(false)
		second.AwaitPaired(false)
	})
}

// The person sees that they are signed in on two devices, and ends the other one from here.
func TestJourneyEndsASignIn(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		second := app.Beside(app.colleague())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()
		app.EndOtherSignIns(2)
		second.AwaitSignedOut()
		app.Restart()
		app.AwaitOnline()
	})
}
