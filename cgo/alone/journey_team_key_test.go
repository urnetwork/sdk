//go:build sidecar_alone

package alone

// journey_team_key_test.go -- a key whose devices nobody is asked about, from each app (row team-key-lets-in of
// plan/w8/EVERY-APP.md; DESIGN-UI.md's TM3 and TM4, DESIGN.md §7.8's Pre-approved keys and §7.9's Delegation).

import (
	"testing"
)

// Somebody who may change the access rules makes a key for a role's servers and signs that they come in. A server joins with it
// and is in at once, with the role, and the app says by which key. The used key lets no second one in, and one that was ended
// before anybody used it lets nobody in.
func TestJourneyLetsServersInWithoutAQuestion(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		app.MakeServerRole("Build servers")
		server, late := app.Beside("ur"), app.Beside("ur")
		ended, id := app.MakeKeyThatLetsIn("spare machines", "Build servers")
		app.EndAuthKey(id, true)
		if shown, err := late.ConnectWith(ended); err == nil {
			t.Fatalf("a key that was ended lets a device in: %s", shown)
		}

		key, _ := app.MakeKeyThatLetsIn("build machines", "Build servers")
		if shown, err := server.ConnectWith(key); err != nil {
			t.Fatalf("the key lets no device in: %s", shown)
		}
		server.NetworkId = app.NetworkId
		server.AwaitOnline()
		app.AwaitLetInByKey("Build servers", "build machines")
		if shown, err := late.ConnectWith(key); err == nil {
			t.Fatalf("a key for one device lets a second one in: %s", shown)
		}

		app.Restart()
		app.AwaitOnline()
		app.AwaitLetInByKey("Build servers", "build machines")
		server.Restart()
		server.AwaitOnline()
	})
}
