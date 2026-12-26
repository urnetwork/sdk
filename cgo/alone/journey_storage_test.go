//go:build sidecar_alone

package alone

// journey_storage_test.go -- journey B: what is stored. Row storage-see (ST3) of plan/w8/EVERY-APP.md.

import (
	"testing"
)

// On Community the person sees that this device holds their data, and once they paid and moved it, that we do. A second device
// sees the same.
func TestJourneySeesWhatIsStored(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		app.AwaitStored("island", 1)
		app.Restart()
		app.AwaitOnline()
		app.AwaitStored("island", 1)
		app.Pay(Pro)
		app.MoveStorage()
		app.AwaitStored("hosted", 1)
		second := app.Beside(app.next())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()
		second.AwaitStored("hosted", 1)
	})
}
