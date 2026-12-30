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
		// with a storage of its own, as on Community, a second device waits for nobody
		app.Pay(Compute)
		app.SetUp()
		app.Second()
		app.FindDevice()
	})
}
