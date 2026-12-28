//go:build sidecar_alone

package alone

// journey_compute_storage_test.go -- journey D, money: the storage that a plan includes is the first part of the compute
// balance, and is used before any of the balance is (owner decision 1426).

import "testing"

// A person who begins on the free plan takes a compute plan and moves their storage to us. What they store below the included amount
// makes the storage part grow, and an hour of it leaves the balance as it was. Above it, the hour takes from the balance what
// lies above alone, and the storage part stays full.
func TestJourneyUsesItsPlansStorageFirst(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.world.credit(t, app.NetworkId, 5*usd)
		bar := app.OpenBalance()
		defer bar.Close()
		if free := bar.Await("the credits", func(now Snapshot) bool { return now.Number("available_nano_usd") == float64(5*usd) }); free.Bool("storage_shown") {
			t.Errorf("%s shows included storage on a plan without any: %s", app.Name, free)
		}
		app.Pay(Compute)
		moves := bar.Await("the plan's storage before the move", func(now Snapshot) bool { return 0 < now.Number("storage_included_byte_count") })
		if moves.Number("storage_used_byte_count") != 0 {
			t.Errorf("%s says that storage on the person's own device uses the plan's: %s", app.Name, moves)
		}
		app.MoveStorage()

		app.AcceptTiers()
		bot := app.NewBot(privateModel)
		moved := bar.Await("the storage that moved", func(now Snapshot) bool { return 0 < now.Number("storage_used_byte_count") })
		bar.requireWhole(moved, 5*usd)
		bot.Script(turn{After: "say", Text: randomWords(400_000) + "That is the whole list."})
		bot.Say("Write the whole list.")
		bot.AwaitReply("That is the whole list.")
		bot.AwaitIdle()
		below := bar.Await("the list in the storage part and the talk's charge", func(now Snapshot) bool {
			return moved.Number("storage_used_byte_count")+200_000 < now.Number("storage_used_byte_count") && 0 < now.Number("used_nano_usd") && now.Number("set_aside_nano_usd") == 0
		})
		bar.requireWhole(below, 5*usd)
		if hour := app.world.storageHour(t, app.NetworkId); hour.AboveByteCount != 0 {
			t.Fatalf("%s's storage is charged below what the plan includes: %+v", app.Name, hour)
		}
		if after := bar.Await("the balance after the hour", func(Snapshot) bool { return true }); after.Number("available_nano_usd") != below.Number("available_nano_usd") ||
			after.Number("used_nano_usd") != below.Number("used_nano_usd") {
			t.Fatalf("%s's balance paid for included storage: %s, before it %s", app.Name, after, below)
		}

		app.world.includeStorage(t, app.NetworkId, int64(below.Number("storage_used_byte_count")*3/4))
		hour := app.world.storageHour(t, app.NetworkId)
		if hour.HourNanoUsd <= 0 || below.Number("storage_used_byte_count")/2 < float64(hour.AboveByteCount) {
			t.Fatalf("the hour isn't of what lies above the included amount alone: %+v, of %s", hour, below)
		}
		// what is set aside is the storage's reserve
		above := bar.Await("the hour's charge", func(now Snapshot) bool {
			return below.Number("used_nano_usd") < now.Number("used_nano_usd") && 0 < now.Number("set_aside_nano_usd")
		})
		bar.requireWhole(above, 5*usd)
		if paid := above.Number("used_nano_usd") - below.Number("used_nano_usd"); paid != float64(hour.HourNanoUsd) {
			t.Errorf("%s's balance paid %v for an hour that costs %d", app.Name, paid, hour.HourNanoUsd)
		}
		if above.Number("storage_used_byte_count") < above.Number("storage_included_byte_count") || above.Number("storage_left_points") != 0 ||
			bar.page != nil && above.Number("storage_used_points") <= 0 {
			t.Errorf("%s's storage part isn't full: %s", app.Name, above)
		}
	})
}
