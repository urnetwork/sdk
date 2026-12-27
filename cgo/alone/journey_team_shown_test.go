//go:build sidecar_alone

package alone

// journey_team_shown_test.go -- journey F: whose repositories a Team sees (row repo-for-team of sidecar's EVERY-APP.md;
// decisions 1487, 1522 and 1535). Who made one shows it, and takes it out again; one that was made "not for the team" is in no
// colleague's list. Asking for one that is shown is journey_team_repositories_test.go's.

import (
	"strings"
	"testing"
)

// Shows the person's own repository to their Team, or takes it out of what the Team sees, on the repository's own page. ur.io asks
// for it in the key origin's sheet, and ur in the terminal. With yes false the person thinks better of it.
func (self *App) ShowToTeam(name string, shown bool, yes bool) {
	self.t.Helper()
	repoId := self.RepositoryId(name)
	if self.ur != nil {
		args := []string{"directory", "revoke", repoId}
		if shown {
			args = []string{"directory", "announce", "repo", repoId}
		}
		if !yes {
			if said, err := self.ur.enter(self.t.Context(), []typed{urNo}, args...); err == nil {
				self.t.Fatalf("ur %s, though its person said no: %s", strings.Join(args, " "), said)
			}
			return
		}
		self.UrAnswering([]typed{urYes}, args...)
		return
	}
	page := self.openForTeam(repoId, name)
	defer page.Close()
	page.Await("that it can be changed", func(page Snapshot) bool { return page.Bool("page.can_show") && page.Bool("page.shown") != shown })
	if !yes {
		person := self.Person
		self.Person = func(ask Ask) bool { return false }
		defer func() { self.Person = person }()
	}
	page.Act("SetShown", shown)
	end := page.Await("what became of it", func(page Snapshot) bool { return !page.Bool("page.is_changing") && page.at("notice") != nil })
	if (end.Text("notice.error_id") == "") != yes || end.Bool("page.shown") != (shown == yes) {
		self.t.Fatalf("%s, answered %v, ends with: %s", self.Name, yes, end)
	}
	page.Act("DismissNotice")
}

// The repository's own page, for what the Team sees of it.
func (self *App) openForTeam(repoId string, name string) *View {
	self.t.Helper()
	page := self.Open("TeamProjects")
	page.Act("OpenPage", repoId, name)
	page.Await("the repository's page", func(page Snapshot) bool {
		return page.Text("page.key") == repoId && page.Text("page.read_id") == "content"
	})
	return page
}

func TestJourneyShowsARepositoryToTheTeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		app.MakeRepository("handbook")
		if member.SeesProject("handbook") {
			t.Fatalf("%s shows the Team a repository that nobody showed", app.Name)
		}

		if app.Name == "browser" || app.ur != nil {
			// the others ask nothing more: the switch is the yes
			app.ShowToTeam("handbook", true, false)
			if member.SeesProject("handbook") {
				t.Fatalf("%s shows the Team a repository after its person's no", app.Name)
			}
		}
		app.ShowToTeam("handbook", true, true)
		member.Until("shown the repository", func() bool { return member.SeesProject("handbook") })
		if member.HasRepository("handbook") {
			t.Errorf("a repository that %s showed is open to the Team, and only its name may be", app.Name)
		}
		app.Restart()
		app.AwaitOnline()
		app.ShowToTeam("handbook", false, true)
		member.Until("without the repository in the Team's list", func() bool { return !member.SeesProject("handbook") })
		app.AwaitRepository("handbook")
	})
}

func TestJourneyKeepsARepositoryNotForTheTeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		// one of each, so that the Team's list is known to have what it gets
		app.MakeRepository("diary")
		app.MakeTeamRepository("handbook")
		member.Until("shown the Team's repository", func() bool { return member.SeesProject("handbook") })
		requireKept := func(when string) {
			if member.SeesProject("diary") || member.HasRepository("diary") {
				t.Errorf("%s, a colleague finds what %s's person keeps from the Team", when, app.Name)
			}
			if app.ur == nil {
				page := app.openForTeam(app.RepositoryId("diary"), "diary")
				if now := page.Await("what the Team sees of it", func(page Snapshot) bool { return page.Text("page.read_id") == "content" }); now.Bool("page.shown") {
					t.Errorf("%s, %s says that the Team sees it: %s", when, app.Name, now)
				}
				page.Close()
			}
		}
		requireKept("after it was made")
		app.Restart()
		member.Restart()
		app.AwaitOnline()
		member.AwaitOnline()
		member.Until("shown the Team's repository again", func() bool { return member.SeesProject("handbook") })
		requireKept("after a new start")
		app.AwaitRepository("diary")
	})
}
