//go:build sidecar_alone

package alone

import (
	"testing"
)

// TM8: the Team's Owner turns the directory sync on and gives the company's directory its token. Somebody leaves the company,
// and is out of the Team at once. The Owner's app says that the removal waits for a signature, and they sign it. A new token ends
// the one before it, and once the sync is off no token opens the Team.
func TestJourneyEndsAccessByTheDirectory(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		key := app.awaitPerson(member.Address, member.Address, func(row Snapshot) bool { return row.Text("key") != "" }).Text("key")
		opens := func(of companyDirectory, when string, opens bool) {
			t.Helper()
			if _, _, status := app.directoryFinds(of, app.Address); (status == 200) != opens || !opens && status != 401 {
				t.Fatalf("%s: the directory is answered %d", when, status)
			}
		}

		app.LeaveDirectoryOff()
		first := app.StartDirectory(false)
		opens(first, "with its token", true)
		of := app.StartDirectory(true)
		opens(first, "with a token that a new one replaced", false)
		opens(of, "with the new token", true)

		app.TurnOffInDirectory(of, member)
		app.AwaitGone(member)
		member.AwaitRemoved()
		app.Restart()
		app.AwaitOnline()
		app.SignOwedRemoval(key)

		app.EndDirectory(false)
		opens(of, "after the Owner's no", true)
		app.EndDirectory(true)
		opens(of, "after the sync ended", false)
		app.Restart()
		app.AwaitGone(member)
		app.requireNothingOwed()
		opens(of, "after a restart", false)
	})
}
