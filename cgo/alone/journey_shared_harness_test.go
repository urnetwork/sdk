//go:build sidecar_alone

package alone

// journey_shared_harness_test.go -- journey F with a session of another maker's harness: a person of a Team lets another use the
// Claude Code that is open on their computer, each side in every app. Row team-ask-harness of plan/w8/EVERY-APP.md;
// plan/finish/team-c-porting.md. Claude Code is a stand-in (claude_test.go), which says and writes what the real one does.

import "testing"

// A colleague's Claude Code is asked for, given and used like any session of theirs.
func TestJourneyAsksForATeammatesClaudeCode(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside("ur")
		owner.StartTeam()
		owner.TakeIn(app, "member")
		requireHarnessShared(t, owner, owner.ur, app)
	})
}

// The one whose Claude Code it is is here. It is open on their computer: this one, or for a phone, a Mac and a browser another of
// theirs with ur on it, where they show it.
func TestJourneyGivesATeammateTheirClaudeCode(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		computer, tool := app.computerWithUr()
		requireHarnessShared(t, computer, tool, member)
	})
}
