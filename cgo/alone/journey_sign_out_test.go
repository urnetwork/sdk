//go:build sidecar_alone

package alone

// journey_sign_out_test.go -- journey B: a person signs a device out and in again. DESIGN.md §5.6 (owner decisions 1177 and
// 1187); DESIGN-UI.md D-UI-142 and D-UI-151.

import (
	"strings"
	"testing"
)

// The device has the person's network again once another of their devices let it in, as a new one.
func TestJourneySignsOutAndInAgain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.MakeRepository("recipes")
		other := app.Beside(app.next())
		other.SignIn(app)
		app.LetIn(other, other.AwaitWaiting())
		other.AwaitOnline()

		if app.ur == nil && app.Name != "browser" {
			// first the person thinks better of it
			page := app.Open("SignOut")
			page.Act("Ask")
			asks := page.Await("its question", func(page Snapshot) bool { return page.Text("step_id") == "ask" })
			if asks.Bool("last_device") {
				t.Errorf("%s calls itself the person's last device: %s", app.Name, asks)
			}
			page.Act("Cancel")
			page.Await("that nothing is asked", func(page Snapshot) bool { return page.Text("step_id") == "" })
			page.Close()
			app.AwaitOnline()
		}
		app.SignOut(false)
		other.MakeRepository("letters")

		app.SignIn(app)
		number := app.AwaitWaiting()
		app.Restart()
		app.AwaitWaiting()
		other.LetIn(app, number)
		app.AwaitOnline()
		app.AwaitRepository("recipes")
		app.AwaitRepository("letters")
		app.Restart()
		app.AwaitOnline()
	})
}

// The person's only device: signing out says first that nobody could open the storage afterwards but with the words, and the
// words bring it back.
func TestJourneySignsTheOnlyDeviceOut(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Compute)
		words := app.SetUp()
		app.MakeRepository("recipes")
		app.SignOut(false)
		app.requireNowhere(words)
		app.SignIn(app)
		app.AwaitWaiting()
		app.comeBack(words)
		app.AwaitRepository("recipes")
	})
}

// On the free plan the storage is on this device alone, and goes with the sign-out only once the person said so apart.
func TestJourneySignsOutWithItsOwnStorage(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		switch {
		case app.ur != nil:
			if shown := app.UrAnswering([]typed{{prompt: urDeletesStorage, answer: "n"}}, "logout"); !strings.Contains(shown, "nothing changed") {
				t.Fatalf("ur doesn't say that the sign-out waits for a yes to the storage's end: %s", shown)
			}
			app.AwaitRepository("recipes")
		case app.Name != "browser":
			page := app.Open("SignOut")
			page.Act("Ask")
			asks := page.Await("its question", func(page Snapshot) bool { return page.Text("step_id") == "ask" })
			page.Act("SignOut", asks.Number("version"))
			// the storage has a question of its own, and the person keeps it
			page.Await("the question about the storage", func(page Snapshot) bool { return page.Text("step_id") == "storage" })
			page.Act("Cancel")
			page.Await("that nothing is asked", func(page Snapshot) bool { return page.Text("step_id") == "" })
			page.Close()
			app.AwaitRepository("recipes")
		}
		app.SignOut(true)

		// a sign-in begins anew, and nothing of the storage is left
		app.SignIn(app)
		app.SetUpWithCode()
		app.MakeRepository("plans")
		if app.HasRepository("recipes") {
			t.Errorf("%s still has the storage that the person deleted", app.Name)
		}
	})
}
