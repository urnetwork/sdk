//go:build sidecar_alone

package alone

// journey_network_devices_test.go -- the network's devices from each app (row device-remove of plan/w8/EVERY-APP.md; DESIGN-UI.md
// D2): Manage devices, and ur devices list.

import "testing"

// A person finds one device among the network's by its name, sees how many there are, and has the whole list again.
func TestJourneyFindsADevice(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUpWithCode()
		app.Second()
		app.FindDevice()
	})
}
