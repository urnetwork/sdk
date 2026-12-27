//go:build sidecar_alone

package alone

// journey_reach_test.go -- the person's own devices reach each other from any app, without the VPN: a server on a computer at
// home, by the network's private name for that computer, and the one switch that keeps the devices from connecting directly.

import "testing"

// The person's calendar is on a computer of theirs at home, which no name of the internet leads to. Each app links it at the
// computer's private name and shows its days, after a restart too (15-MAIL.md §23.6, DESIGN.md §12.9).
func TestJourneyLinksACalendarAtHome(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		home := app.Beside("ur")
		home.SignIn(app)
		app.LetIn(home, home.AwaitWaiting())
		home.AwaitOnline()

		calendar, day := app.world.addCalendar(t, "dana-"+app.NetworkId+"-home", "word-for-the-app"), soonDay()
		app.world.addEvent(t, calendar, "Piano lesson", day+"T15:00:00Z")
		atHome := app.world.serveAtHome(t, calendar, app.PrivateName(home))
		app.LinkCalendar("home", atHome)
		app.AwaitCalendarDay(day, "Piano lesson")
		app.world.addEvent(t, calendar, "Recital", day+"T18:00:00Z")
		app.Restart()
		app.AwaitOnline()
		app.AwaitCalendarDay(day, "Piano lesson", "Recital")
	})
}

// Devices of one network connect directly where they can. The person turns that off in one app, for all their devices, and on
// again in another (DESIGN.md §17.5, owner decision 296).
func TestJourneyTurnsDirectConnectionsOff(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AwaitDirectConnections(true)
		second := app.Beside(app.next())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()

		app.SetDirectConnections(false)
		second.AwaitDirectConnections(false)
		app.Restart()
		app.AwaitOnline()
		app.AwaitDirectConnections(false)
		second.SetDirectConnections(true)
		app.AwaitDirectConnections(true)
	})
}
