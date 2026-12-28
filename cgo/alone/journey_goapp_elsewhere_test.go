//go:build sidecar_alone

package alone

// journey_goapp_elsewhere_test.go -- journey E, Go apps on another device: a program goes on where the person isn't.

import (
	"strings"
	"testing"
)

// It says a line and goes on until somebody stops it.
const ticker = `package main

import (
	"fmt"
	"time"
)

func main() {
	fmt.Println("the watering starts")
	for {
		time.Sleep(time.Minute)
	}
}
`

// T76, T77: from every app the person starts a Go app on another computer of theirs, reads there what it may do, reads its log
// from here while it runs and once that computer is off, and stops it from here. On ur.io the start takes the passkey.
func TestJourneyRunsAGoAppOnAnotherDevice(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitOnline()
		app.AddApprovalKey()
		computer := app.computerForGoApps()
		if app.ur != nil {
			// ur builds what lies in a clone: this one the person made in the app on their laptop
			laptop := app.Beside("linux")
			laptop.SignIn(app)
			app.LetIn(laptop, laptop.AwaitWaiting())
			laptop.AwaitOnline()
			made := laptop.MakeGoApp("watering")
			made.Change("main.go", ticker)
			made.Build()
			there := computer.sidecarId()
			app.Until("the computer among the places", func() bool {
				shown, err := app.ur.enter(t.Context(), nil, "go", "run-on", "watering")
				return err == nil && strings.Contains(shown, there+"  online")
			})
			start := app.Terminal("go", "run-on", "watering", there)
			start.Await("? [y/N] ")
			start.Type("y")
			start.Await("watering runs on")
			start.AwaitEnd()
			if shown := app.Ur("go", "log", "watering", "--device="+there); !strings.Contains(shown, "the watering starts") {
				t.Fatalf("ur doesn't show the other computer's log: %s", shown)
			}
			app.Ur("go", "stop", "watering")
			app.Until("its end there", func() bool { return strings.Contains(app.Ur("go", "ls"), "stopped on") })
			computer.Quit()
			app.Until("the log it left", func() bool {
				shown, err := app.ur.enter(t.Context(), nil, "go", "log", "watering", "--device="+there)
				return err == nil && strings.Contains(shown, "the watering starts")
			})
			return
		}
		watering := app.MakeGoApp("watering")
		watering.Change("main.go", ticker)
		watering.Build()
		watering.RunOn(computer)
		watering.AwaitLogOn(computer, "the watering starts", false)
		watering.StopOn(computer)
		computer.Quit()
		watering.AwaitLogOn(computer, "the watering starts", true)
	})
}
