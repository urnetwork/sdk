//go:build sidecar_alone

package alone

// journey_share_test.go -- journey F: a share with another network, from each app on both sides (owner decision 1434,
// plan/PORTING-SHARE-NET.md; DESIGN.md §17.9). Not here: that the target is reached through the share, and a share that
// pauses because the key's device is away.

import "testing"

// Two people with networks of their own, each a Team: only a network whose storage is with us shares, and Pro's stays on its
// own devices (decisions 1365 and 1493).
func twoNetworks(giver *App, taker *App) {
	for _, app := range []*App{giver, taker} {
		app.StartTeam()
	}
}

// Invite, accept, turn on once the two numbers are compared, use on this device: each is somebody's yes, and a no before it
// leaves all as it was. At the end the one who is asked here ends it, for both.
func requireShare(t *testing.T, giver *App, taker *App, takerEnds bool) {
	t.Helper()
	twoNetworks(giver, taker)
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
		code, _ := app.InviteNetwork()
		app.ActOnShare("given", "withdraw", false)
		app.AwaitShare("given", "invited")
		app.ActOnShare("given", "withdraw", true)
		for _, useless := range []string{code, "not-a-code"} {
			taker.LookInVain(useless)
		}
	})
}
