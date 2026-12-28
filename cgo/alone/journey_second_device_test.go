//go:build sidecar_alone

package alone

// journey_second_device_test.go -- journey B: a second device of the same person's. Each kind of app lets the next kind in and
// is let in by the one before it, so each is on both sides once. DESIGN.md §5.6 (admission) and §7.9 (what a device's removal
// does); DESIGN-UI.md A3, TM6 (the number) and Your devices.

import (
	"testing"
)

func TestJourneyLetsASecondDeviceIn(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.MakeRepository("recipes")

		second := app.Beside(app.next())
		second.SignIn(app)
		number := second.AwaitWaiting()
		// it waits through a restart, with the same number
		second.Restart()
		if again := second.AwaitWaiting(); again != number {
			t.Errorf("%s shows the number %s after its restart, not %s", second.Name, again, number)
		}
		app.LetIn(second, number)
		second.AwaitOnline()
		second.AwaitRepository("recipes")

		// what one of them makes, the other has
		second.MakeRepository("letters")
		app.AwaitRepository("letters")
		app.Restart()
		app.AwaitOnline()
		second.Restart()
		second.AwaitOnline()
	})
}

// Any program can say yes in the person's place. It can't unlock their computer, so the device stays out (owner decision
// 1489), until the person themselves lets it in.
func TestJourneyLetsNobodyInWithoutTheComputersUnlock(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		if !app.letsInWithTheUnlock() {
			// a phone, a Mac's own app here and the browser answer with their key (TestJourneyLetsASecondDeviceIn)
			return
		}
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		second := app.Beside(app.next())
		second.SignIn(app)
		number := second.AwaitWaiting()
		app.LetInWithoutTheUnlock(second)
		second.Restart()
		if again := second.AwaitWaiting(); again != number {
			t.Errorf("%s shows the number %s after its restart, not %s", second.Name, again, number)
		}
		app.LetIn(second, number)
		second.AwaitOnline()
	})
}

// The number is another one: the person says so, and the device stays out.
func TestJourneyTurnsAStrangeDeviceAway(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		second := app.Beside(app.next())
		second.SignIn(app)
		app.TurnAway(second, second.AwaitWaiting())
		app.Restart()
		app.AwaitOnline()
		// it still waits, and nothing here let it in meanwhile
		second.Restart()
		second.AwaitWaiting()
	})
}

// A device that the person still has is taken away, and one that was stolen.
func TestJourneyRemovesADevice(t *testing.T) {
	t.Parallel()
	for _, stolen := range []bool{false, true} {
		name := "still here"
		if stolen {
			name = "stolen"
		}
		t.Run(name, func(t *testing.T) {
			forEachApp(t, func(t *testing.T, app *App) {
				t.Parallel()
				app.SignUp()
				app.Pay(Compute)
				app.SetUp()
				second := app.Beside(app.next())
				second.SignIn(app)
				app.LetIn(second, second.AwaitWaiting())
				second.AwaitOnline()

				app.RemoveOther(second, stolen)
				second.AwaitRemoved()
				app.Restart()
				app.AwaitOnline()
			})
		})
	}
}
