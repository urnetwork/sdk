//go:build sidecar_alone

package alone

// journey_second_device_test.go -- journey B: a second device of the same person's. Each kind of app lets the next kind in and
// is let in by the one before it, so each is on both sides once. DESIGN.md §5.6 (admission) and §7.9 (what a device's removal
// does); DESIGN-UI.md A3, TM6 (the number) and Your devices.

import (
	"slices"
	"strings"
	"testing"
)

func TestJourneyLetsASecondDeviceIn(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.MakeRepository("recipes")

		second := app.Beside(app.next())
		second.SignIn(app)
		number := second.AwaitWaiting()
		// it waits through a restart, with the same number
		second.Restart()
		if again := second.AwaitWaiting(); again != number {
			t.Errorf("%s shows the number %s after its restart, not %s", second.Name, again, number)
		}
		app.LetIn(second, number)
		second.AwaitOnline()
		second.AwaitRepository("recipes")

		// what one of them makes, the other has
		second.MakeRepository("letters")
		app.AwaitRepository("letters")
		app.Restart()
		app.AwaitOnline()
		second.Restart()
		second.AwaitOnline()
	})
}

// The number is another one: the person says so, and the device stays out.
func TestJourneyTurnsAStrangeDeviceAway(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		second := app.Beside(app.next())
		second.SignIn(app)
		app.TurnAway(second, second.AwaitWaiting())
		app.Restart()
		app.AwaitOnline()
		// it still waits, and nothing here let it in meanwhile
		second.Restart()
		second.AwaitWaiting()
	})
}

// A device that the person still has is taken away, and one that was stolen.
func TestJourneyRemovesADevice(t *testing.T) {
	for _, stolen := range []bool{false, true} {
		name := "still here"
		if stolen {
			name = "stolen"
		}
		t.Run(name, func(t *testing.T) {
			forEachApp(t, func(t *testing.T, app *App) {
				app.SignUp()
				app.Pay(Pro)
				app.SetUp()
				second := app.Beside(app.next())
				second.SignIn(app)
				app.LetIn(second, second.AwaitWaiting())
				second.AwaitOnline()

				app.RemoveOther(second, stolen)
				second.AwaitRemoved()
				app.Restart()
				app.AwaitOnline()
			})
		})
	}
}

// Takes the person's one other device away, on the page of their other devices.
func (self *App) RemoveOther(other *App, stolen bool) {
	self.t.Helper()
	if self.ur != nil {
		status, err := other.sidecarId()
		if err != nil {
			self.t.Fatal(err)
		}
		args := []string{"devices", "revoke", status, "--still-have"}
		if stolen {
			args = []string{"devices", "revoke", status, "--compromise"}
		}
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, args...); !strings.Contains(strings.ToLower(shown), "revoked") {
			self.t.Fatalf("ur doesn't remove the device: %s", shown)
		}
		return
	}
	page := self.Open("OtherDevices")
	defer page.Close()
	shown := page.Await("the other device", func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool { return row.Bool("can_revoke") })
	})
	at := slices.IndexFunc(shown.List("rows"), func(row Snapshot) bool { return row.Bool("can_revoke") })
	page.Act("Choose", shown.List("rows")[at].Text("key"))
	asks := page.Await("whether the person still has it", func(page Snapshot) bool { return page.Text("revocation.step_id") == "reason" })
	if asks.Text("revocation.reason_id") != "" || asks.Bool("revocation.can_revoke") {
		self.t.Errorf("%s has an answer of its own to whether the device is still there: %s", self.Name, asks)
	}
	reason := "lost"
	if stolen {
		reason = "compromise"
	}
	page.Act("Answer", reason)
	if stolen {
		asks = page.Await("since when it is gone", func(page Snapshot) bool { return page.Text("revocation.reason_id") == reason })
		page.Act("SetHeldAt", int64(asks.Number("revocation.since_at_millis")))
	}
	page.Await("that it can say what goes", func(page Snapshot) bool { return page.Bool("revocation.can_preview") })
	page.Act("Preview", 0)
	plan := page.Await("what goes with it", func(page Snapshot) bool {
		return page.Bool("revocation.can_revoke") || page.Text("revocation.refusal_id") != ""
	})
	if !plan.Bool("revocation.can_revoke") {
		self.t.Fatalf("%s can't take the device away: %s", self.Name, plan)
	}
	page.Act("Revoke", plan.Number("revocation.version"))
	end := page.Await("that it is gone", func(page Snapshot) bool {
		return page.Text("outcome_id") != "" || page.Text("revocation.refusal_id") != ""
	})
	if end.Text("outcome_id") != "done" {
		self.t.Fatalf("%s doesn't take the device away: %s", self.Name, end)
	}
}
