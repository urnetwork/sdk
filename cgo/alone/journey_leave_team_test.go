//go:build sidecar_alone

package alone

// journey_leave_team_test.go -- journey F: a person leaves a Team by themselves (owner decision 1431,
// plan/PORTING-LEAVE-TEAM.md).

import (
	"strings"
	"testing"
)

// Their access ends at once, their own account stays, and the Team's keys change once an admin's device signs it.
func TestJourneyLeavesATeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		team, _, _ := strings.Cut(owner.Address, "@")
		owner.TakeIn(app, "member")

		// a no changes nothing
		if refused := app.LeaveTeam(team, false); refused != "" {
			t.Fatalf("%s doesn't let a Member leave: %s", app.Name, refused)
		}
		app.Restart()
		app.AwaitOnline()
		owner.AwaitRole(app, "member")

		if refused := app.LeaveTeam(team, true); refused != "" {
			t.Fatalf("%s doesn't let a Member leave: %s", app.Name, refused)
		}
		owner.AwaitGone(app)
		owner.SignWaiting("member_remove", app)
		owner.Restart()
		owner.AwaitGone(app)

		// the next sign-in lands in the person's own network, which was never the Team's
		app.ComeHome(owner.NetworkId)
		app.SetUp()
		app.AwaitOnline()
	})
}

// Somebody else has to be an Owner first.
func TestJourneyCantLeaveAsTheLastOwner(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		team, _, _ := strings.Cut(app.Address, "@")
		refused := app.LeaveTeam(team, true)
		if refused == "" || app.ur == nil && refused != "last_owner" {
			t.Fatalf("%s lets the last Owner leave, or says something else: %q", app.Name, refused)
		}
		app.Restart()
		app.AwaitOnline()
		app.AwaitRole(app, "owner")
	})
}
