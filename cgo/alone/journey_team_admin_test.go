//go:build sidecar_alone

package alone

// journey_team_admin_test.go -- journey F: what an Owner does for the whole Team. Rows team-key (TM4, START-3), team-rules (TM7,
// TEAM-4), team-domain (TM9, TEAM-7), team-audit (TM1, TEAM-8) and team-delete (TEAM-9) of plan/w8/EVERY-APP.md.

import (
	"strings"
	"testing"
)

// A server joins with a key that works once. The used key lets no second one in, and one that was ended lets nobody in.
func TestJourneyBringsADeviceInByAKey(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		server, late := app.Beside("ur"), app.Beside("ur")
		ended, id := app.MakeAuthKey()
		app.EndAuthKey(id, false)
		app.Restart()
		app.AwaitOnline()
		app.EndAuthKey(id, true)
		if shown, err := late.ConnectWith(ended); err == nil {
			t.Fatalf("a key that was ended lets a device in: %s", shown)
		}

		key, _ := app.MakeAuthKey()
		if shown, err := server.ConnectWith(key); err != nil {
			t.Fatalf("the key lets no device in: %s", shown)
		}
		app.LetIn(server, server.AwaitWaiting())
		server.AwaitOnline()
		if shown, err := late.ConnectWith(key); err == nil {
			t.Fatalf("a key for one device lets a second one in: %s", shown)
		}
	})
}

// Nobody reaches a colleague's port before a rule says so. The rule that the Owner writes opens it for the one it names, and for
// nobody else, and nobody once it is gone.
func TestJourneyChangesTheRules(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		host, guest := app.Beside("linux"), app.Beside("android")
		app.TakeIn(host, "member")
		app.TakeIn(guest, "member")
		port := host.StartServer()
		host.LabelPort(port, "the garden page")
		app.StartRules()
		if app.ur != nil {
			app.AddRule(app, host, port, "the garden page")
			app.Restart()
			app.AwaitOnline()
			app.UrAnswering(app.signs(), "acl", "rule", "remove", app.urRule("the garden page"))
			return
		}
		if answer := app.CheckAccess(app, host, port); answer != "denied" {
			t.Fatalf("%s says %q of a port that no rule opens", app.Name, answer)
		}
		before := app.rulesSince(nil)
		app.AddRule(app, host, port, "the garden page")
		added := app.rulesSince(before)
		if len(added) != 1 {
			t.Fatalf("%s added %d rules", app.Name, len(added))
		}
		app.Restart()
		app.AwaitOnline()
		if answer := app.CheckAccess(app, host, port); answer != "allowed" {
			t.Errorf("%s says %q of the port that its rule opens", app.Name, answer)
		}
		if answer := app.CheckAccess(guest, host, port); answer != "denied" {
			t.Errorf("%s says %q of the port for somebody the rule doesn't name", app.Name, answer)
		}
		app.AwaitEntry(port, "reachable", "listed")
		app.RemoveRules(added)
		if answer := app.CheckAccess(app, host, port); answer != "denied" {
			t.Errorf("%s says %q once the rule is gone", app.Name, answer)
		}
	})
}

// The domain is theirs only once its record stands. A no keeps it, and nobody else can have it meanwhile.
func TestJourneyAddsTheTeamsDomain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		domain := strings.ToLower("team-" + app.kind + "-" + app.NetworkId[len(app.NetworkId)-8:] + ".example")
		records := app.addDomain(domain)
		app.CheckDomainInVain(domain)
		app.world.serveDomain(t, domain, records)
		app.verifyDomain(domain)
		app.RemoveDomain(domain, false)
		app.Restart()
		app.AwaitOnline()
		app.verifyDomain(domain)
		app.RemoveDomain(domain, true)
	})
}

// The record names what was done and who did it.
func TestJourneySeesWhatHappened(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		if actor := app.AwaitEvent("member.add"); actor == "" {
			t.Fatalf("%s doesn't say who took a person in", app.Name)
		}
		if said := app.RemovePerson(member); said != "" {
			t.Fatalf("%s doesn't remove a colleague: %s", app.Name, said)
		}
		app.AwaitEvent("member.remove")
		app.Restart()
		app.AwaitOnline()
		app.AwaitEvent("member.remove")
	})
}

// It is over for everybody in it, and each of them still has their own account.
func TestJourneyClosesATeam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		team, _, _ := strings.Cut(app.Address, "@")
		closed := app.NetworkId
		app.CloseTeam(team)
		member.AwaitRemoved()
		for _, person := range []*App{app, member} {
			person.ComeHome(closed)
			person.SetUp()
			person.AwaitOnline()
		}
	})
}
