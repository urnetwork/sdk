//go:build sidecar_alone

package alone

// journey_deleted_from_team_test.go -- the end of a person's own account while they are signed in to somebody's Team (owner
// decisions 1170 and 1172): the network that ends isn't the one the app shows.

import (
	"testing"
)

// The device keeps nothing of the person's own network, and the Team, which isn't theirs to end, goes on.
func TestJourneyDeletesTheirAccountFromATeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		if app.ur == nil {
			// another device of the person's uses the storage here, so it can stay here as they go to the Team
			other := app.Beside(app.next())
			other.SignIn(app)
			app.LetIn(other, other.AwaitWaiting())
			other.AwaitOnline()
			other.AwaitRepository("recipes")
		}
		ownNetworkId := app.NetworkId
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		app.leavesStorage = true
		app.Join(owner.Invite(app.Address, "member"), owner)
		owner.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()

		app.deleteAccount()
		if app.isTaken() {
			t.Errorf("%s signs in to the deleted account", app.Name)
		}
		if left := app.world.deleted(t, ownNetworkId); left.Stands || !left.Queued {
			t.Errorf("our server keeps of the deleted account: %+v", left)
		}
		if !app.world.deleted(t, owner.NetworkId).Stands {
			t.Error("the Team went with one member's account")
		}
		app.requireNothingOf(ownNetworkId, "recipes")
		owner.Restart()
		owner.AwaitOnline()
	})
}
