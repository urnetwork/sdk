//go:build sidecar_alone

package alone

// journey_own_storage_test.go -- the network's storage in the network's own hands (DESIGN-UI.md ST16, ST18, ST21; DESIGN.md 11.13.1;
// owner decision 1593): a device that already has files joins it with all of them, a lost device's export comes back into it, and a
// full copy takes its place once the device that kept it is lost.

import (
	"strings"
	"testing"
)

// A device with files of its own comes to the network's storage on another computer. Both devices show everything afterwards, and two
// repositories of one name are two.
func TestJourneyBringsItsFilesIntoTheNetworksStorage(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		app.MakeRepository("garden")
		holder := app.StorageOnAComputer("recipes", "letters")
		app.BringFilesAlong(holder, "recipes")
		app.AwaitRepository("letters")
		app.AwaitRepository("garden")
		holder.AwaitRepository("garden")
		holder.Until("showing both recipes", func() bool { return strings.Count(holder.Ur("repo", "ls"), "recipes") == 2 })
		// what is made from here on goes there too, and it all is there without this device's own storage
		app.Restart()
		app.AwaitOnline()
		app.MakeRepository("photos")
		holder.AwaitRepository("photos")
		app.AwaitRepository("recipes")
	})
}

// A second device was lost with a storage of its own, of which there is an export. What was in it comes into the storage that the first
// device goes on using, and nothing there is overwritten.
func TestJourneyBringsAnExportBackIntoTheStorageInUse(t *testing.T) {
	// Alone on its server: days pass.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		lost := app.Beside(app.kind)
		lost.SignIn(app)
		words := lost.SetUpWithCode()
		lost.MakeRepository("letters")
		export := lost.NewExport()
		lost.Export(export)
		lost.Lose()

		app.BringExportBack(export, words)
		app.AwaitRepository("letters")
		app.AwaitRepository("recipes")
		app.requireNowhere(words)
		app.Restart()
		app.AwaitOnline()
		app.AwaitRepository("letters")
	})
}

// The computer that kept the network's storage is lost for good. A full copy on another computer takes its place, with everything that
// was copied, and every device goes on with it.
func TestJourneyGoesOnWithAFullCopyOfTheStorage(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.AddApprovalKey()
		holder := app.StorageOnAComputer("letters")
		app.JoinStorage(holder)
		copier := app.Beside("ur")
		copier.SignIn(app)
		copier.AwaitOnline()
		copier.JoinStorage(holder)
		app.MakeRepository("recipes")
		app.KeepCopyOn(copier)
		holder.Lose()

		app.UseCopy()
		app.AwaitRepository("letters")
		app.AwaitRepository("recipes")
		app.MakeRepository("garden")
		copier.AwaitRepository("garden")
		copier.AwaitRepository("letters")
		app.Restart()
		app.AwaitOnline()
		app.AwaitRepository("garden")
	})
}
