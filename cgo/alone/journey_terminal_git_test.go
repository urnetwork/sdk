//go:build sidecar_alone

package alone

// journey_terminal_git_test.go -- the git server of a computer that has only ur (DESIGN.md §11.11; owner decisions 84 and 130).

import (
	"testing"
)

// The person mounts a folder on their server, and any git there clones the repository over http and pushes to it; the app has
// it too. They keep git's ports on that computer alone, which holds after a restart, and git there still reads and writes.
func TestJourneyServesARepositoryToAnyGit(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		terminal := app.TerminalOfTheNetwork()

		terminal.MountANewRepository("letters")
		app.AwaitRepository("letters")
		terminal.PushByGit("letters", "hello.txt", "Hello.")
		terminal.requireByGit("letters", "hello.txt", "Hello.")

		terminal.KeepGitOnThisComputer("letters")
		terminal.requireByGit("letters", "hello.txt", "Hello.")
		terminal.Restart()
		terminal.AwaitOnline()
		terminal.requireGitOnThisComputer("letters")
		terminal.PushByGit("letters", "second.txt", "Again.")
		terminal.requireByGit("letters", "second.txt", "Again.")
	})
}
