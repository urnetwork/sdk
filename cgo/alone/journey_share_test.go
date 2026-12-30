//go:build sidecar_alone

package alone

// journey_share_test.go -- journey F: a share with another network, from each app on both sides (owner decision 1434,
// plan/PORTING-SHARE-NET.md; DESIGN.md §17.9), wherever each network's storage is (1593). Not here: that the target is
// reached through the share, and a share that pauses because the key's device is away.

import "testing"

// Two people with networks of their own, each a Team, whose storage is with us.
func twoNetworks(giver *App, taker *App) {
	for _, app := range []*App{giver, taker} {
		app.StartTeam()
	}
}

// A network on the free plan: this device holds its storage, and our servers never have it.
func startAtHome(app *App) {
	app.SignUp()
	app.SetUpWithCode()
	app.AddApprovalKey()
}

// The same for a person who gives something: that is a computer's, which for a phone is the one that has the storage then.
func giveFromHome(app *App) {
	app.SignUp()
	app.SetUpWithCode()
	computer := app.computerAtHome()
	app.AddApprovalKey()
	computer.TellTheOthers()
}

// Invite, accept, turn on once the two numbers are compared, use on this device: each is somebody's yes, and a no before it
// leaves all as it was. At the end the one who is asked here ends it, for both.
func requireShare(t *testing.T, giver *App, taker *App, takerEnds bool) {
	t.Helper()
	twoNetworks(giver, taker)
	giver.computerOfTheirs().TellTheOthers()
	requireShareBetween(t, giver, taker, takerEnds)
}

// requireShare between two networks that are set up.
func requireShareBetween(t *testing.T, giver *App, taker *App, takerEnds bool) {
	t.Helper()
	code, target := giver.InviteNetwork()
	taker.TurnShareDown(giver, code, target)
	giver.AwaitShare("given", "invited")
	giver.Restart()
	taker.AcceptShare(giver, code, target)

	accepted := giver.AwaitShare("given", "accepted")
	waiting := taker.AwaitShare("taken", "waiting")
	if number := accepted.Text("check_number"); number == "" || waiting.Text("check_number") != number {
		t.Fatalf("the two show different numbers: %s and %s", accepted, waiting)
	}
	giver.ActOnShare("given", "turn_on", false)
	taker.AwaitShare("taken", "waiting")
	giver.ActOnShare("given", "turn_on", true)
	giver.AwaitShare("given", "on")

	taker.AwaitShare("taken", "ready")
	taker.ActOnShare("taken", "use", false)
	taker.AwaitShare("taken", "ready")
	taker.ActOnShare("taken", "use", true)
	taker.Restart()
	used := taker.AwaitShare("taken", "on")
	if targets := used.List("targets"); len(targets) != 1 || targets[0].Text("here_address") == "" {
		t.Errorf("%s has no address for what is shared: %s", taker.Name, used)
	}

	ends, side := giver, "given"
	if takerEnds {
		ends, side = taker, "taken"
	}
	ends.ActOnShare(side, "end", false)
	giver.AwaitShare("given", "on")
	ends.ActOnShare(side, "end", true)
	giver.AwaitShare("given", "ended")
	taker.AwaitShare("taken", "ended")
}

func TestJourneyGivesAShare(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		requireShare(t, app, app.Beside(app.colleague()), false)
	})
}

func TestJourneyTakesAShare(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		requireShare(t, app.Beside(app.colleague()), app, true)
	})
}

// An invite that is withdrawn is worth nothing to who holds its code, and neither is a wrong one.
func TestJourneyWithdrawsAShare(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		taker := app.Beside(app.colleague())
		twoNetworks(app, taker)
		app.computerOfTheirs().TellTheOthers()
		code, _ := app.InviteNetwork()
		app.ActOnShare("given", "withdraw", false)
		app.AwaitShare("given", "invited")
		app.ActOnShare("given", "withdraw", true)
		for _, useless := range []string{code, "not-a-code"} {
			taker.LookInVain(useless)
		}
	})
}

// A person on the free plan shares from storage on their own device with a Team, whose storage is with us.
func TestJourneyGivesAShareFromHome(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		taker := app.Beside(app.colleague())
		giveFromHome(app)
		taker.StartTeam()
		requireShareBetween(t, app, taker, true)
	})
}

// A Team shares with a person on the free plan, who takes it with storage on their own device.
func TestJourneyTakesAShareAtHome(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		giver := app.Beside(app.colleague())
		giver.StartTeam()
		giver.computerOfTheirs().TellTheOthers()
		startAtHome(app)
		requireShareBetween(t, giver, app, false)
	})
}

// Two people on the free plan share with each other: our servers have the storage of neither.
func TestJourneySharesFromHomeToHome(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		taker := app.Beside(app.colleague())
		giveFromHome(app)
		startAtHome(taker)
		requireShareBetween(t, app, taker, false)
	})
}

// A share ends for both while the device that holds the giver's storage is off. The line stays until that device is back, and
// says which one it is; an invite needs that device, and says so.
func TestJourneyEndsAShareWithTheStorageAway(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		taker := app.Beside(app.colleague())
		app.SignUp()
		app.SetUpWithCode()
		holder := app.StorageOnAComputer()
		app.JoinStorage(holder)
		app.AddApprovalKey()
		holder.TellTheOthers()
		startAtHome(taker)

		code, target := app.InviteNetwork()
		taker.AcceptShare(app, code, target)
		app.AwaitShare("given", "accepted")
		app.ActOnShare("given", "turn_on", true)
		taker.AwaitShare("taken", "ready")

		holder.Quit()
		app.RequireShareNeedsTheStorage()
		app.ActOnShare("given", "end", true)
		if ended := app.AwaitShare("given", "ended"); ended.Text("reason_id") != "ended_here" || ended.Text("storage_device_name") == "" {
			t.Errorf("%s doesn't say what the ended share waits for: %s", app.Name, ended)
		}
		taker.AwaitShare("taken", "ended")
		holder.start()
		holder.AwaitOnline()
		app.AwaitNoShare("given")
	})
}
