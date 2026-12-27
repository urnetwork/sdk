//go:build sidecar_alone

package alone

// journey_storage_home_test.go -- journey B: the network's storage goes to another of one's own devices, and comes back from our servers,
// and up again (owner decision 1593). Row storage-home of plan/w8/EVERY-APP.md.

import (
	"testing"
)

// A plan ran out, and the person brings everything back to the device in their hand with one button: it holds the folders, and
// goes on taking new ones after a restart. When they pay again it all goes to our servers a second time, with what came since.
func TestJourneyBringsItsStorageHomeAndUpAgain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		app.Pay(Compute)
		app.MoveStorage()
		app.AwaitStored("hosted", 1)

		app.PlanRunsOut()
		app.BringStorageHome()
		app.AwaitStoredHere(1)
		app.Restart()
		app.AwaitOnline()
		app.AwaitStoredHere(1)
		app.AwaitRepository("recipes")
		app.MakeRepository("plans")

		app.Pay(Compute)
		app.MoveStorage()
		app.AwaitStored("hosted", 1)
		app.Restart()
		app.AwaitOnline()
		app.AwaitRepository("recipes")
		app.AwaitRepository("plans")
	})
}

// What our servers held is on one device from now on, and the person's other device finds it there by itself.
func TestJourneyFollowsItsStorageHome(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.MakeRepository("recipes")
		app.AwaitStored("hosted", 1)
		second := app.Beside(app.next())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()

		app.PlanRunsOut()
		app.BringStorageHome()
		app.AwaitStoredHere(1)
		second.Restart()
		second.AwaitOnline()
		second.AwaitRepository("recipes")
	})
}

// With no plan the storage is on the device that made the network. The person moves it to their other device, which holds it from then
// on, also after both were started again and without the one that had it.
func TestJourneyMovesItsStorageToAnotherDevice(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		second := app.Beside(app.next())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()
		second.AwaitRepository("recipes")

		app.MoveStorageTo(second)
		second.AwaitStoredHere(1)
		app.Restart()
		app.AwaitOnline()
		app.MakeRepository("plans")
		second.AwaitRepository("plans")

		app.Quit()
		second.Restart()
		second.AwaitOnline()
		second.AwaitStoredHere(1)
		second.AwaitRepository("recipes")
		second.MakeRepository("songs")
	})
}
