//go:build sidecar_alone

package alone

// journey_removed_settings_test.go -- journey B: a device that the person removes had set something for all their devices
// (rows device-remove and device-settings of plan/w8/EVERY-APP.md). A limit that it set never opens because the device is gone.

import "testing"

// Two devices of one person. The second keeps models in Europe, and the first has that choice too.
func startWithSettingsOfAnother(app *App) (second *App) {
	app.SignUp()
	app.Pay(Compute)
	app.SetUp()
	second = app.Beside(app.next())
	second.SignIn(app)
	app.LetIn(second, second.AwaitWaiting())
	second.AwaitOnline()
	second.KeepModelsInEurope()
	app.AwaitModelsInEurope()
	if app.Name == "browser" {
		// only this browser's passkey says that a setting is the person's own
		app.AddApprovalKey()
	}
	return second
}

// The person keeps what the device had set, as they are asked before it goes. ur.io can't keep it: there they confirm it after.
func TestJourneyKeepsWhatARemovedDeviceSet(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		second := startWithSettingsOfAnother(app)
		app.RemoveOtherWithSettings(second, "keep")
		second.AwaitRemoved()
		app.AwaitModelsInEurope()
		if app.Name == "browser" {
			app.ConfirmModelsInEurope()
		} else {
			app.ConfirmWhatTheRemovalReset()
		}
		app.AwaitNothingToConfirm()
		app.Restart()
		app.AwaitOnline()
		app.AwaitNothingToConfirm()
		app.AwaitModelsInEurope()
	})
}

// They leave it, or the device was stolen and nobody asks: the limit holds all the same, and waits for their word.
func TestJourneyConfirmsWhatARemovedDeviceSet(t *testing.T) {
	t.Parallel()
	for _, stolen := range []bool{false, true} {
		name := "left"
		if stolen {
			name = "stolen"
		}
		t.Run(name, func(t *testing.T) {
			forEachApp(t, func(t *testing.T, app *App) {
				t.Parallel()
				second := startWithSettingsOfAnother(app)
				if stolen {
					app.RemoveOther(second, true)
				} else {
					app.RemoveOtherWithSettings(second, "leave")
				}
				second.AwaitRemoved()
				app.AwaitModelsInEurope()
				app.Restart()
				app.AwaitOnline()
				app.AwaitModelsInEurope()
				app.ConfirmModelsInEurope()
				app.AwaitNothingToConfirm()
				app.AwaitModelsInEurope()
				app.Restart()
				app.AwaitOnline()
				app.AwaitNothingToConfirm()
				app.AwaitModelsInEurope()
			})
		})
	}
}
