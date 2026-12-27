//go:build sidecar_alone

package alone

// journey_storage_test.go -- journey B: what is stored. Rows storage-see (ST3) and storage-backup of plan/w8/EVERY-APP.md.

import (
	"testing"
)

// On Community the person sees that this device holds their data, and once they paid and moved it, that we do. A second device
// sees the same.
func TestJourneySeesWhatIsStored(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		app.AwaitStored("island", 1)
		app.Restart()
		app.AwaitOnline()
		app.AwaitStored("island", 1)
		app.Pay(Compute)
		app.MoveStorage()
		app.AwaitStored("hosted", 1)
		second := app.Beside(app.next())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()
		second.AwaitStored("hosted", 1)
	})
}

// No device's data goes into a phone's own backup in this release (decision 1122): on Community, where the device holds it all,
// no app offers one or says that there is one, also after it was opened again, so nobody relies on it.
func TestJourneyOffersNoBackupOfADevice(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		app.AwaitStored("island", 1)
		app.SeesNoBackup()
		app.Restart()
		app.AwaitOnline()
		app.AwaitStored("island", 1)
		app.SeesNoBackup()
	})
}
