//go:build sidecar_alone

package alone

// journey_team_groups_test.go -- a role that follows a group at the company's provider, from each app (row team-group-roles of
// plan/w8/EVERY-APP.md; DESIGN-UI.md's TM8, DESIGN.md §7.5's "Roles that follow a group").

import (
	"testing"
)

// The company's directory tells our server who is in its group for audits. The Owner lets the Auditor's role follow it, which
// gives it to nobody: they give it by name. Whoever leaves the group loses the role with nobody asked, and somebody whom the
// directory puts back waits for the Owner's word again.
func TestJourneyLetsARoleFollowAGroup(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		app.StartRules()
		of := app.StartDirectory(false)
		group := app.MakeGroupInDirectory(of, "Audits", member)

		app.FollowGroup("auditor", "Audits")
		app.AwaitWaitingForRole(member, "Audits")
		app.AwaitRole(member, "member")
		app.GiveGroupRole(member)
		app.AwaitRole(member, "auditor")

		app.PutInGroup(of, group, member, false)
		app.Restart()
		app.AwaitOnline()
		app.AwaitLeftGroup(member)

		app.PutInGroup(of, group, member, true)
		app.AwaitWaitingForRole(member, "Audits")
		app.AwaitRole(member, "member")
	})
}
