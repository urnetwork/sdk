//go:build sidecar_alone

package alone

// journey_team_repositories_test.go -- journey F: git repositories in a Team, each side in every app: kept to oneself, shown to
// the others, asked for, answered and ended. Rows share-repo and team-ask of plan/w8/EVERY-APP.md,
// plan/PORTING-AGENT-ACCESS.md. All but the first needs members' requests for access
// (SidecarDirectorySettings.AccessRequests): while the core has them off, no app shows a repository to a Team, and these fail.

import "testing"

// A person of a Team makes a repository of their own, an Owner as well as a plain Member, and nobody else sees it.
func TestJourneyKeepsARepositoryInATeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		app.MakeRepository("my-notes")
		owner.MakeRepository("their-notes")
		app.Restart()
		app.AwaitRepository("my-notes")
		owner.AwaitRepository("their-notes")
		if app.HasRepository("their-notes") || owner.HasRepository("my-notes") {
			t.Errorf("a repository that a person of the Team keeps shows at %s and %s: %t, %t", app.Name, owner.Name,
				app.HasRepository("their-notes"), owner.HasRepository("my-notes"))
		}
	})
}

// The one who shows a repository answers here. Its name is all that the Team has until then: a no gives nothing, a yes lets the
// one who asked read it, and nothing is left once it is ended.
func TestJourneySharesARepository(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		requireSharing(t, app, member)
	})
}

// The one who asks is here. They take a request back too, and one that waits is still there after a restart.
func TestJourneyAsksForARepository(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		owner.MakeTeamRepository("minutes")
		app.AskForRepository(owner, "minutes", "to look something up")
		app.TakeBackAsking("minutes")
		owner.AwaitNoAsking(app)
		requireSharing(t, owner, app)
	})
}

func requireSharing(t *testing.T, giver *App, asker *App) {
	t.Helper()
	giver.MakeRepository("private-notes")
	giver.MakeTeamRepository("handbook")

	asker.AskForRepository(giver, "handbook", "for the first draft")
	asker.Restart()
	asker.AwaitAsking("handbook", "waiting")
	giver.AnswerAsking(asker, "handbook", "for the first draft", no)
	asker.AwaitAsking("handbook", "denied")
	for _, name := range []string{"handbook", "private-notes"} {
		if asker.HasRepository(name) {
			t.Fatalf("%s has %s, which nobody gave them", asker.Name, name)
		}
	}
	if asker.SeesProject("private-notes") {
		t.Errorf("%s shows a repository that a colleague keeps", asker.Name)
	}

	asker.AskForRepository(giver, "handbook", "for the second draft")
	giver.AnswerAsking(asker, "handbook", "for the second draft", yes)
	asker.AwaitAsking("handbook", "allowed")
	asker.AwaitRepository("handbook")
	giver.Restart()
	giver.EndAsking(asker, "handbook")
	asker.Until("without the repository", func() bool { return !asker.HasRepository("handbook") })
}
