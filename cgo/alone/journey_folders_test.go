//go:build sidecar_alone

package alone

// journey_folders_test.go -- journey F: who may change files in which folders of one repository (owner decisions 1593 and 1595;
// DESIGN.md §16.2, plan/PORTING-F-folders.md). Row repo-folders of plan/w8/EVERY-APP.md. What a changed device could do against a
// rule is the core's (evs_prefix_test.go, evs_git_reset_test.go): every app here keeps to it.

import (
	"strings"
	"testing"
)

// The one whose repository it is makes the rule here, and a colleague's app and agent keep to it.
func TestJourneyHoldsAColleagueToAFolder(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		requireHeldToAFolder(t, app, member)
	})
}

// The one who is held to a folder is here: they see where they may change files, and what they and their agent do elsewhere
// is refused with the reason.
func TestJourneyIsHeldToAFolder(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		requireHeldToAFolder(t, owner, app)
	})
}

func requireHeldToAFolder(t *testing.T, owner *App, member *App) {
	t.Helper()
	owner.MakeTeamRepository("website")
	member.TakeWriting(owner, "website", "for the pictures")
	repoId := member.RepositoryId("website")
	member.world.credit(t, member.NetworkId, 5*usd)
	member.AcceptTiers()
	agent := member.NewBot(privateModel)
	agent.writeVersions(repoId, "text/start.txt", "Hello.")
	owner.AwaitFolders("website", member)

	if owner.Name == "browser" || owner.ur != nil {
		// the others ask nothing more: Save is the yes
		owner.HoldToFolders("website", member, false, "pictures")
		owner.AwaitFolders("website", member)
	}
	owner.HoldToFolders("website", member, true, "pictures")
	member.AwaitFolders("website", member, "pictures")
	agent.writeVersions(repoId, "pictures/logo.txt", "A bird.")
	for _, path := range []string{"text/start.txt", "text/new.txt"} {
		before, version := agent.ReadRepository(repoId, path)
		if refused := agent.Hears(evsWrite(repoId, path, "Changed against the rule.", version)); !strings.Contains(refused, "EVS_PREFIX_RULE (refused)") {
			t.Fatalf("%s's agent writes %s against the rule: %s", member.Name, path, refused)
		}
		if after, now := agent.ReadRepository(repoId, path); now != version || strings.Contains(after, "against the rule") {
			t.Fatalf("%s holds %s, and before it held %s", path, after, before)
		}
	}
	// what they may not change they still read
	agent.requireFile(repoId, "text/start.txt", "Hello.")

	member.Restart()
	owner.Restart()
	member.AwaitOnline()
	owner.AwaitOnline()
	member.AwaitFolders("website", member, "pictures")
	owner.AwaitFolders("website", member, "pictures")
	owner.FreeFromFolders("website", member)
	member.AwaitFolders("website", member)
	agent.Reopen()
	agent.writeVersions(repoId, "text/start.txt", "Hello again.")
}
