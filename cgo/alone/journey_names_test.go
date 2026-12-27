//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// journey_names_test.go -- the network's name and an X account. DESIGN-NAMES.md sections 1 and 2; DESIGN-UI.md N2 to N4.

// The person claims the free name of their X account in their app: they read what X learns, sign in there in their browser,
// come back, see the name, and claim it. It is their network's name then, also after the app was closed.
func TestJourneyClaimsANameWithX(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		handle := "Heron_" + strings.ToLower(newTalk()[4:12])
		name := strings.ToLower(strings.ReplaceAll(handle, "_", "-"))
		app.ClaimNameWithX(handle, name)
		app.Restart()
		if now := app.shownName(); now != name {
			t.Fatalf("%s claimed %s, and its network is called %s", app.Name, name, now)
		}
	})
}

// Somebody with an X account of that name claims the name of the person's network. The app tells the person, who objects: it
// stays theirs while a person decides. Then they give it away after all, and their network has the name that they picked.
func TestJourneyAnswersAClaimOnItsName(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		name, _, _ := strings.Cut(app.Address, "@")
		if state := app.world.claimByAnother(t, name); state != "waiting" {
			t.Fatalf("a claim on the name that somebody has is %s", state)
		}
		app.ObjectToTheClaim(name)
		app.Restart()
		if now := app.shownName(); now != name {
			t.Fatalf("%s's network is called %s while a person decides about %s", app.Name, now, name)
		}
		picked := "quiet-" + strings.ToLower(newTalk()[4:12])
		app.HandNameOver(picked)
		app.Restart()
		if now := app.shownName(); now != picked {
			t.Fatalf("%s picked %s, and its network is called %s", app.Name, picked, now)
		}
	})
}
