//go:build sidecar_alone

package alone

// journey_network_test.go -- journey F: the network's name, and its ports. DESIGN-NAMES.md §1 (the name that people see);
// DESIGN-UI.md BR1 to BR3; DESIGN.md §17.7.1.

import (
	"fmt"
	"strings"
	"testing"
)

// The person gives their network another name. One that somebody has stays theirs.
func TestJourneyRenamesTheNetwork(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		before := app.NetworkName()
		other := app.Beside(app.next())
		other.SignUp()
		taken, _, _ := strings.Cut(other.Address, "@")
		if said := app.RenameNetwork(taken); said == "" {
			t.Fatalf("%s takes the name of another person's network", app.Name)
		}
		if now := app.NetworkName(); now != before {
			t.Fatalf("%s lost the network's name: %s", app.Name, now)
		}
		name := "harbor-" + strings.TrimPrefix(before, "dana")
		if said := app.RenameNetwork(name); said != "" {
			t.Fatalf("%s doesn't take %s: %s", app.Name, name, said)
		}
		app.Restart()
		if now := app.NetworkName(); now != name {
			t.Fatalf("%s shows %s, not %s", app.Name, now, name)
		}
	})
}

// A server on the person's computer is listed in Bridge on each of their devices, with the label they gave it, until they
// hide it. ur opens and closes a port at an address of the network itself.
func TestJourneyShowsAPort(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		if app.ur != nil {
			// ur asks only where a rule of the network wants the person's yes, which their own network has none of
			answers := app.signs()
			answers[0].optional = true
			shown := app.UrAnswering(answers, "bridge", "expose", "192.168.77.0/24")
			id := exposedPattern.FindStringSubmatch(shown)
			if id == nil || !strings.Contains(app.Ur("bridge"), "192.168.77.0/24") {
				t.Fatalf("ur opens nothing: %s", shown)
			}
			app.Restart()
			app.AwaitOnline()
			app.Ur("bridge", "close", id[1])
			app.Until("closed", func() bool { return !strings.Contains(app.Ur("bridge"), "192.168.77.0/24") })
		}
		computer, watcher := app, app.Beside(app.next())
		if !app.hasPorts() {
			// a phone and a browser have no server of their own: they see a computer's
			computer, watcher = app.Beside("linux"), app
		}
		other := watcher
		if other == app {
			other = computer
		}
		other.SignIn(app)
		app.LetIn(other, other.AwaitWaiting())
		other.AwaitOnline()
		port := computer.StartServer()
		computer.LabelPort(port, "the garden page")
		watcher.AwaitPort(port, true)
		computer.HidePort(port, true)
		watcher.AwaitPort(port, false)
		computer.Restart()
		computer.AwaitOnline()
		watcher.AwaitPort(port, false)
		computer.HidePort(port, false)
		watcher.AwaitPort(port, true)
	})
}

// BR4 and TM6: a colleague's server is closed to the Owner until they add the one rule that opens it, and closed again once
// they take it away. In each app the Owner reads which rule that is; ur names it itself.
func TestJourneyOpensAPort(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside("linux")
		app.TakeIn(member, "member")
		port := member.StartServer()
		member.LabelPort(port, "the garden page")
		app.StartRules()
		if app.ur != nil {
			rule := []string{"--src=" + app.Address, "--dst=" + member.Address, "--allow=dial", "--ports=" + fmt.Sprint(port)}
			app.UrAnswering(app.signs(), append([]string{"acl", "rule", "add", "--note=the garden page"}, rule...)...)
			id := app.urRule("the garden page")
			app.UrAnswering(app.signs(), "acl", "rule", "remove", id)
			app.Until("without the rule", func() bool { return !strings.Contains(app.Ur("acl", "show"), id) })
			return
		}
		before := app.rulesSince(nil)
		app.OpenPort(port)
		added := app.rulesSince(before)
		if len(added) != 1 {
			t.Fatalf("%s added %d rules for one port", app.Name, len(added))
		}
		app.AwaitEntry(port, "reachable", "listed")
		app.Restart()
		app.AwaitOnline()
		app.AwaitEntry(port, "reachable", "listed")
		app.RemoveRules(added)
		app.AwaitEntry(port, "blocked")
	})
}

// ST7 to ST13: a network whose device holds its storage pays for a plan with ours, and moves there. What it had is there after
// it, on this device and on the next.
func TestJourneyMovesItsStorage(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.MakeRepository("recipes")
		app.Pay(Compute)
		app.MoveStorage()
		app.AwaitRepository("recipes")
		app.MakeRepository("letters")
		app.Restart()
		app.AwaitOnline()
		second := app.Beside(app.next())
		second.SignIn(app)
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()
		for _, name := range []string{"recipes", "letters"} {
			second.AwaitRepository(name)
		}
	})
}
