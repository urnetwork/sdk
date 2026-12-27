//go:build sidecar_alone

package alone

// journey_terminal_sign_in_test.go -- one command of ur's that asks for the person's own sign-in, on a computer without a
// browser (DESIGN.md §5.7, §18.7).

import (
	"strings"
	"testing"
)

// Who signs in with Google, Apple, X or a wallet has no password to type at a terminal. They sign in on our site, on the
// device in their hand, compare the code there with the terminal's, and the one command is theirs: it reads the account's
// name and changes it. The next command asks again, the account lists no sign-in of a terminal's afterwards, and a no on
// our site changes nothing.
func TestJourneySignsInToATerminalOnOurSite(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		terminal := app.UrBeside()
		// their browser, signed in to our site
		credential := terminal.siteSignIn()

		name := terminal.UrOnOurSite(credential, nil, "account", "name")
		if !strings.Contains(name, "Signed in to ") {
			t.Fatalf("ur says of no network that the person signed in to it: %s", name)
		}
		renamed := "renamed" + accountNameSuffix()
		if shown := terminal.UrOnOurSite(credential, []typed{urYes}, "account", "name", renamed); !strings.Contains(shown, "Network name changed to "+renamed) {
			t.Fatalf("ur doesn't change the account's name: %s", shown)
		}
		// the sign-in names the account as it is called now
		credential = terminal.siteSignIn()
		if shown := terminal.UrOnOurSite(credential, nil, "account", "name"); !strings.Contains(shown, "Signed in to "+renamed) {
			t.Fatalf("the account's new name isn't there for the next command: %s", shown)
		}
		terminal.requireNoTerminalSignIn(credential)
		terminal.requireRefusedOnOurSite(credential, "account", "name")
	})
}
