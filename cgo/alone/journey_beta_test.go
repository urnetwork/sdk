//go:build sidecar_alone

package alone

// journey_beta_test.go -- journey A, before the set-up: an account gets Sidecar once it is in the beta, without a new start of
// the app, and loses the sight of it, and nothing else, as its person leaves.

import "testing"

// An account outside sees nothing of Sidecar and asks compute for nothing, before its person asked and while they wait. Once
// admitted it has Burner and Bot at once, and sets its device up. Another account, whose person didn't ask, stays outside.
func TestJourneyGetsIntoTheBeta(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUpOutside()
		app.requireOutside()
		other := app.Beside(app.Name)
		other.SignUpOutside()

		app.AskForBeta()
		app.BeAdmitted()
		app.Return()
		app.AwaitShell(true)
		app.SetUp()
		app.AwaitOnline()

		other.requireOutside()
	})
}

// The draw comes while the app isn't running: the next start has Burner and Bot.
func TestJourneyIsAdmittedWhileAway(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUpOutside()
		app.AskForBeta()
		app.away(app.BeAdmitted)
		app.AwaitShell(true)
		app.SetUp()
		app.AwaitOnline()
	})
}

// The person leaves: Burner and Bot go while the app runs. What they had is there again once they are back in.
func TestJourneyLeavesTheBeta(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AwaitOnline()
		app.LeaveBeta()
		app.awaitOutside()
		if app.ur == nil && isOnline(app.awaitStanding("to say how it stands", func(Snapshot) bool { return true })) {
			t.Errorf("%s runs its Sidecar on after its person left the beta", app.Name)
		}
		app.GetIn()
		app.AwaitOnline()
	})
}

// The beta builds of the phones and the Mac have the card in Account: it says that the person may ask, that they wait, and that
// they are in. Until then such a build opens nothing, whatever the server says.
func TestJourneyAsksInTheBetaBuild(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		if app.Name != "ios" && app.Name != "android" && app.Name != "mac" {
			// decided in mmm's SIDECAR-BETA.md, Q-SB-12: no beta build of these. TestJourneyGetsIntoTheBeta has their way in
			return
		}
		app.AsBetaBuild()
		app.SignUpOutside()
		if card := app.betaCard(); card.Text("view") != "request" {
			t.Fatalf("%s's card doesn't offer the beta: %s", app.Name, card)
		}
		app.requireOutside()
		app.AskForBeta()
		if card := app.betaCard(); card.Text("view") != "waiting" && card.Text("view") != "admitted" {
			t.Fatalf("%s's card doesn't say that the person waits: %s", app.Name, card)
		}
		app.BeAdmitted()
		app.Return()
		app.AwaitShell(true)
		if card := app.betaCard(); card.Text("view") != "admitted" {
			t.Fatalf("%s's card doesn't say that the person is in: %s", app.Name, card)
		}
		app.SetUp()
		app.AwaitOnline()
	})
}
