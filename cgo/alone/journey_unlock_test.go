//go:build sidecar_alone

package alone

// journey_unlock_test.go -- journey B: an app that nobody used for a while has locked its keys, and opens them again when its
// person comes back, with what this app alone has for it. DESIGN.md §5.9 (auto-lock, owner decision 284).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Ten minutes in every app, and one more.
const idleTime = 11 * time.Minute

// All apps at once, since each waits.
func TestJourneyUnlocksAfterAWhile(t *testing.T) {
	apps := map[string]*App{}
	for _, kind := range appKinds {
		t.Run("before/"+kind.name, func(sub *testing.T) {
			app := &App{t: sub, Name: kind.name, world: openWorld(sub), directory: t.TempDir(),
				home: newHome(), program: filepath.Join(os.Getenv(programsEnv), kind.program), Person: func(ask Ask) bool { return true }}
			app.start()
			t.Cleanup(func() { app.t = t; app.end() })
			app.SignUp()
			app.Pay(Pro)
			app.SetUp()
			app.MakeRepository("recipes")
			app.Leave()
			apps[kind.name] = app
		})
	}
	time.Sleep(idleTime)
	for _, kind := range appKinds {
		t.Run(kind.name, func(sub *testing.T) {
			app := apps[kind.name]
			if app == nil {
				sub.Fatal("it was never set up")
			}
			app.t = sub
			app.Return()
			app.AwaitOnline()
			app.MakeRepository("letters")
			app.AwaitRepository("recipes")
		})
	}
}

// Its keys are locked as it starts, and ur has a command to lock them at once.
func TestJourneyUnlocksAtItsStart(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.MakeRepository("recipes")
		if app.ur != nil {
			app.Ur("lock")
			if shown, err := app.ur.enter(t.Context(), nil, "status"); err != nil || !strings.Contains(shown, "locked") {
				t.Fatalf("ur doesn't say that it is locked: %s (%v)", shown, err)
			}
			app.Ur("unlock")
		} else {
			// an app has no such button: it locks with the end of its process
			app.Crash()
		}
		app.AwaitOnline()
		app.MakeRepository("letters")
	})
}
