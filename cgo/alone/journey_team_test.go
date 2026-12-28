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
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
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
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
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

// TM2, §7.5 and §7.9: each app invites a person and removes them, ur.io's page too. An invitation is for one address, and a no
// to the removal leaves the person where they are.
func TestJourneyInvitesAndRemovesAPerson(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member, stranger := app.Beside(app.colleague()), app.Beside(app.colleague())
		member.SignUp()
		stranger.SignUp()
		invitation := app.Invite(member.Address, "member")
		stranger.JoinInVain(invitation)
		member.Join(invitation, app)
		app.LetIn(member, member.AwaitWaiting())
		member.AwaitOnline()

		app.KeepPerson(member)
		member.Restart()
		member.AwaitOnline()
		app.AwaitRole(member, "member")

		if said := app.RemovePerson(member); said != "" {
			t.Fatalf("%s doesn't remove a colleague: %s", app.Name, said)
		}
		member.AwaitRemoved()
		app.AwaitGone(member)
	})
}

// TM2 and decision 1452: an invitation that nobody took yet is listed in each app and can be taken back, and its link lets nobody
// in from then on. A no leaves it. The same person joins by the next one, which is then no longer open.
func TestJourneyTakesAnInvitationBack(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		member.SignUp()
		first := app.Invite(member.Address, "member")
		app.TakeInvitationBack(member.Address, "member", first, false)
		app.Restart()
		app.AwaitOnline()
		app.TakeInvitationBack(member.Address, "member", first, true)
		app.AwaitNoInvitation(member.Address)
		member.JoinInVain(first)

		member.Join(app.Invite(member.Address, "member"), app)
		app.AwaitNoInvitation(member.Address)
		app.LetIn(member, member.AwaitWaiting())
		member.AwaitOnline()
		app.AwaitRole(member, "member")
	})
}

// TM1, TM6: the Owner gives a colleague a role and takes it back, and the colleague's own app says what they are. The one
// Owner can't stop being it, and can be removed by nobody.
func TestJourneyChangesARole(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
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

// TM5, TM6: a role of the Team's own, whose holder may invite and see, and nothing more: made in each app, and held in each.
func TestJourneyMakesAnOwnRole(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		requireOwnRole(t, app, member)
	})
}

func TestJourneyHoldsAnOwnRole(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		requireOwnRole(t, owner, app)
	})
}

func requireOwnRole(t *testing.T, owner *App, holder *App) {
	t.Helper()
	holder.AddApprovalKey()
	if said := holder.refusesInvite("someone@signup.example", "member"); said == "" {
		t.Fatalf("%s invites before the person holds the role", holder.Name)
	}
	owner.MakeRole("Welcome desk", holder, mayRead, mayInvite)
	holder.Restart()
	holder.AwaitOnline()
	holder.Until("able to invite", func() bool { return holder.refusesInvite("someone@signup.example", "member") == "" })

	// what the role doesn't have: an admin's invitation, somebody's role, and a colleague's removal
	if said := holder.refusesInvite("boss@signup.example", "admin"); said == "" {
		t.Errorf("%s invites an Admin for somebody whose role may invite Members", holder.Name)
	}
	if changed := holder.ChangeRole(owner, "member"); changed.error == "" {
		t.Errorf("%s changes the Owner's role for somebody of an own role", holder.Name)
	}
	if said := holder.RemovePerson(owner); said == "" {
		t.Errorf("%s removes the Owner for somebody of an own role", holder.Name)
	}
}

// DESIGN.md §7.9: a removed person's app loses the Team, and says so. A colleague can't remove anybody.
func TestJourneyRemovesAPerson(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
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
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		owner := app.Beside(app.colleague())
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
		back := app.Beside(app.kind)
		back.SignInTo(owner, app)
		back.AwaitWaiting()
		back.comeBack(first)
		back.AwaitRole(back, "member")
	})
}
