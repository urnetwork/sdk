//go:build sidecar_alone

package alone

// journey_start_test.go -- journey A: a person signs up in the app, sets their only device up, writes the 12 words down, and
// goes on after the app has ended, in the middle and after.

import (
	"testing"
)

func TestJourneyStartOnCommunity(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		journeyStart(t, app, Community)
	})
}

func TestJourneyStartOnPro(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		journeyStart(t, app, Pro)
	})
}

func journeyStart(t *testing.T, app *App, plan Plan) {
	t.Parallel()
	app.SignUp()
	if plan != Community {
		app.Pay(plan)
	}
	if app.Name != "ur" {
		// the app ends while the words are on the screen, and the set-up begins again with others
		_, first := app.OpenWords()
		app.Crash()
		_, second := app.OpenWords()
		if first[0] == second[0] && first[1] == second[1] && first[2] == second[2] {
			t.Errorf("%s shows the words again that it had not kept", app.Name)
		}
		app.Restart()
	}
	words := app.SetUp()
	app.Restart()
	app.AwaitOnline()
	app.Crash()
	app.AwaitOnline()
	app.requireNowhere(words)
}
