//go:build sidecar_alone

package alone

// journey_team_test.go -- journey F: a Team, from its first Owner's payment to the last Owner's rule, each person in their own
// app. DESIGN-UI.md A4, TM1 to TM7; DESIGN.md §7.5 and §7.9.

import (
	"strings"
	"testing"
)

// A4: a network becomes a Team, is paid, and is set up with its first Owner. Every app sells one or says how.
func TestJourneyMakesATeam(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.BuyTeam()
		app.SetUp()
		app.Restart()
		app.AwaitOnline()
		app.AwaitRole(app, "owner")
	})
}

// TM2, TM3: somebody is invited, joins in each app, and an Owner's device lets theirs in. Before that they see nothing.
func TestJourneyJoinsATeam(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		owner := app.Beside(app.next())
		owner.StartTeam()
		app.SignUp()
		app.Join(owner.Invite(app.Address, "member"), owner)
		number := app.AwaitWaiting()
		app.Restart()
		app.AwaitWaiting()
		// two people compare the number, and the first time it isn't the same
		owner.TurnAway(app, number)
		app.AwaitWaiting()
		owner.LetIn(app, number)
		app.AwaitOnline()
		app.AwaitRole(owner, "owner")
		owner.AwaitRole(app, "member")
		app.Restart()
		app.AwaitOnline()
		if said := app.refusesInvite("someone@signup.example", "member"); said == "" {
			t.Errorf("%s invites somebody for a plain Member", app.Name)
		}
	})
}

// TM1, TM6: the Owner gives a colleague a role and takes it back, and the colleague's own app says what they are. The one
// Owner can't stop being it, and can be removed by nobody.
func TestJourneyChangesARole(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.StartTeam()
		member := app.Beside(app.next())
		app.TakeIn(member, "member")
		if changed := app.ChangeRole(member, "auditor"); changed.signature != "done" {
			t.Fatalf("%s doesn't make a colleague Auditor: %+v", app.Name, changed)
		}
		member.AwaitRole(member, "auditor")
		member.Restart()
		member.AwaitRole(member, "auditor")

		// the last Owner first names another
		if changed := app.ChangeRole(app, "member"); changed.error == "" {
			t.Fatalf("%s lets the Team's one Owner stop being it", app.Name)
		}
		if changed := app.ChangeRole(member, "member"); changed.signature != "done" {
			t.Fatalf("%s doesn't take the role back: %+v", app.Name, changed)
		}
		member.AddApprovalKey()
		if changed := app.ChangeRole(member, "owner"); changed.signature != "done" {
			t.Fatalf("%s names no second Owner: %+v", app.Name, changed)
		}
		member.AwaitRole(member, "owner")
		// from then on two sign: the other Owner sees what waits, and signs it
		if changed := app.ChangeRole(app, "member"); changed.signature != "proposed" {
			t.Fatalf("one Owner's signature ends their own role: %+v", changed)
		}
		member.Restart()
		member.SignWaiting("roles", app)
		app.AwaitRole(app, "member")
		if changed := app.ChangeRole(member, "member"); changed.error == "" {
			t.Fatalf("%s still changes roles for somebody who gave theirs up", app.Name)
		}
	})
}

// TM5, TM6: a role of the Team's own, whose holder may invite and see, and nothing more.
func TestJourneyMakesAnOwnRole(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.StartTeam()
		member := app.Beside(app.next())
		app.TakeIn(member, "member")
		member.AddApprovalKey()
		if said := member.refusesInvite("someone@signup.example", "member"); said == "" {
			t.Fatalf("%s invites before the person holds the role", member.Name)
		}
		app.MakeRole("Welcome desk", member, mayRead, mayInvite)
		member.Restart()
		member.AwaitOnline()
		member.Until("able to invite", func() bool { return member.refusesInvite("someone@signup.example", "member") == "" })

		// what the role doesn't have: an admin's invitation, anybody's role, and a colleague's removal who holds a right
		if said := member.refusesInvite("boss@signup.example", "admin"); said == "" {
			t.Errorf("%s invites an Admin for somebody whose role may invite Members", member.Name)
		}
		if changed := member.ChangeRole(app, "member"); changed.error == "" {
			t.Errorf("%s changes the Owner's role for somebody of an own role", member.Name)
		}
		if said := member.RemovePerson(app); said == "" {
			t.Errorf("%s removes the Owner for somebody of an own role", member.Name)
		}
	})
}

// DESIGN.md §7.9: a removed person's app loses the Team, and says so. A colleague can't remove anybody.
func TestJourneyRemovesAPerson(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.StartTeam()
		member := app.Beside(app.next())
		app.TakeIn(member, "member")
		if said := member.RemovePerson(app); said == "" {
			t.Fatalf("%s removes the Owner for a plain Member", member.Name)
		}
		if said := app.RemovePerson(member); said != "" {
			t.Fatalf("%s doesn't remove a colleague: %s", app.Name, said)
		}
		app.AwaitGone(member)
		member.AwaitRemoved()
		member.Restart()
		member.AwaitRemoved()
		app.Restart()
		app.AwaitGone(member)
	})
}

// §7.9, decisions 1406 and 1411: each person makes their own recovery code. A plain Member's and the Owner's count at once. Of
// somebody who administers, an admin says yes to it first, and until then their app says that it doesn't count.
func TestJourneyMakesCodesInATeam(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		owner := app.Beside(app.next())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		app.AddApprovalKey()
		first := app.CreateCode()
		app.requireNowhere(first)

		for _, role := range []string{"it_admin", "network_admin"} {
			if changed := owner.ChangeRole(app, role); changed.signature != "done" {
				t.Fatalf("%s makes nobody %s: %+v", owner.Name, role, changed)
			}
			app.AwaitRole(app, role)
			next := app.AskForCode()
			if strings.Join(next, " ") == strings.Join(first, " ") {
				t.Fatalf("%s gives the same words again", app.Name)
			}
			app.Restart()
			app.AwaitCode("approval")
			owner.SignWaiting("recovery_code", app)
			app.AwaitCode("on")
			first = next
			if changed := owner.ChangeRole(app, "member"); changed.signature != "done" {
				t.Fatalf("%s takes no role back: %+v", owner.Name, changed)
			}
		}

		// and the last words, which the Owner said yes to, let the person's next device in
		app.Lose()
		back := app.Beside(app.Name)
		back.SignInTo(owner, app)
		back.AwaitWaiting()
		back.comeBack(first)
		back.AwaitRole(back, "member")
	})
}
