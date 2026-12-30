//go:build sidecar_alone

package alone

// journey_company_test.go -- journey F: a Team whose people sign in through their company, from each app (row team-sign-in of
// plan/w8/EVERY-APP.md; DESIGN-UI.md's TM8, DESIGN.md §7.6, plan/PORTING-TEAM-SSO.md). The company, its provider and its domain
// are the tests' own.

import (
	"fmt"
	"strings"
	"testing"
)

func companyDomain(app *App) string {
	return "team-" + strings.ToLower(strings.ReplaceAll(app.t.Name()[strings.LastIndex(app.t.Name(), "/")+1:], "_", "-")) + "-" + strings.ReplaceAll(newHome(), ".", "-") + ".example"
}

// Somebody of the company signs in through it: they link their own account once, an admin lets them in, and from then on the
// company's page is all that they need. An address of no company is offered nothing.
func TestJourneySignsInThroughTheCompany(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		domain := companyDomain(app)
		owner := app.Beside(app.colleague())
		owner.StartCompany(domain)

		app.signUpAt(domain)
		app.AwaitShell(true)
		name, _, _ := strings.Cut(app.Address, "@")
		app.world.hire(t, name, app.Address)
		// ur has no sign-in yet: it comes with a network
		if app.ur == nil {
			app.SignOut(true)
		}
		if end := app.SignInThroughCompany("somebody@signup.example", name); end.state != "none" {
			t.Fatalf("%s offers a company's sign-in to an address of none: %s", app.Name, end.state)
		}
		if end := app.SignInThroughCompany(app.Address, name); end.state != "pending" || end.network == "" {
			t.Fatalf("%s doesn't say that an admin of the Team lets them in first: %s", app.Name, end.state)
		}

		if app.ur == nil {
			app.SignIn(app)
		}
		app.Join(owner.Invite(app.Address, "member"), owner)
		owner.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
		owner.AwaitRole(app, "member")

		// the company's page signs their next device in, and they let it in themselves: nobody else can
		second := app.Beside(app.next())
		if end := second.SignInThroughCompany(app.Address, name); end.state != "done" {
			t.Fatalf("%s doesn't sign somebody of the Team in through their company: %s", second.Name, end.state)
		}
		second.NetworkId, second.Address, second.password = owner.NetworkId, app.Address, app.password
		app.LetIn(second, second.AwaitWaiting())
		second.AwaitOnline()

		app.SignOut(true)
		if end := app.SignInThroughCompany(app.Address, name); end.state != "done" {
			t.Fatalf("%s doesn't sign somebody of the Team in through their company: %s", app.Name, end.state)
		}
		app.NetworkId = owner.NetworkId
		second.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
	})
}

// The Owner has everybody come in through the company, themselves too, and takes that back. Before they came in that way once
// themselves they can't, or they would shut themselves out.
func TestJourneyRequiresTheCompany(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		domain := companyDomain(app)
		app.StartCompany(domain)
		name, _, _ := strings.Cut(app.Address, "@")
		app.world.hire(t, name, app.Address)
		other := app.Beside(app.colleague())
		other.Address, other.password = app.Address, app.password
		if end := other.SignInThroughCompany(app.Address, name); end.state != "done" {
			t.Fatalf("an Owner doesn't come in through the company: %s", end.state)
		}

		app.RequireCompany(true, false)
		if works, _ := app.OwnSignInWorks(); !works {
			t.Fatalf("%s's Owner said no, and their own sign-in ended", app.Name)
		}
		app.RequireCompany(true, true)
		if works, _ := app.OwnSignInWorks(); works {
			t.Fatalf("a Team takes its company alone, and %s's Owner signs in past it", app.Name)
		}
		app.Restart()
		app.AwaitOnline()
		app.RequireCompany(false, true)
		if works, _ := app.OwnSignInWorks(); !works {
			t.Fatalf("the own sign-in stays shut after %s's Owner opened it", app.Name)
		}
	})
}

// The company's provider breaks, and the Team takes nothing else: an Owner whom that keeps out repairs it, and comes in.
func TestJourneyRepairsTheCompanysSignIn(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		domain := companyDomain(app)
		owner := app.Beside(app.colleague())
		of := owner.StartCompany(domain)
		name, _, _ := strings.Cut(owner.Address, "@")
		app.world.hire(t, name, owner.Address)
		app.Address, app.password = owner.Address, owner.password
		if end := app.SignInThroughCompany(app.Address, name); end.state != "done" {
			t.Fatalf("an Owner doesn't come in through the company: %s", end.state)
		}
		app.NetworkId = owner.NetworkId
		app.AwaitWaiting()
		owner.RequireCompany(true, true)

		app.SignOut(true)
		app.world.changeCompanySecret(t, &of)
		if end := app.SignInThroughCompany(app.Address, name); end.state == "done" || end.state == "none" {
			t.Fatalf("%s says %q of a provider that refuses the Team", app.Name, end.state)
		}
		app.RepairCompany(of)
		if end := app.SignInThroughCompany(app.Address, name); end.state != "done" {
			t.Fatalf("%s doesn't sign the Owner in after the repair: %s", app.Name, end.state)
		}
		number := app.AwaitWaiting()
		owner.LetIn(app, number)
		app.AwaitOnline()
	})
}

// The company's provider has another secret, and nobody comes in through it until an Owner, who is still signed in, gives it to
// the Team.
func TestJourneyGivesTheCompanysNewSecret(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		of := app.StartCompany(companyDomain(app))
		name, _, _ := strings.Cut(app.Address, "@")
		app.world.hire(t, name, app.Address)
		comesIn := func(when string, comes bool) {
			t.Helper()
			if end := app.signInThroughCompanyOnSite(app.Address, name); (end.state == "done") != comes || end.state == "none" {
				t.Fatalf("%s: a sign-in through %s's company ends with %q", when, app.Name, end.state)
			}
		}
		comesIn("with the first secret", true)
		app.world.changeCompanySecret(t, &of)
		comesIn("with a secret that has ended", false)
		app.RenewCompany(of, false)
		comesIn("after the Owner's no", false)
		app.RenewCompany(of, true)
		comesIn("with the new secret", true)
		app.Restart()
		app.AwaitOnline()
		comesIn("after a restart", true)
	})
}

// The Owner removes the provider that the Team took alone. Everybody signs in their own way again, and the company's sign-in is
// offered to nobody.
func TestJourneyRemovesTheCompany(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		of := app.StartCompany(companyDomain(app))
		name, _, _ := strings.Cut(app.Address, "@")
		app.world.hire(t, name, app.Address)
		if end := app.signInThroughCompanyOnSite(app.Address, name); end.state != "done" {
			t.Fatalf("an Owner doesn't come in through the company: %s", end.state)
		}
		app.RequireCompany(true, true)

		app.RemoveCompany(of, true, false)
		if works, _ := app.OwnSignInWorks(); works {
			t.Fatalf("%s's Owner said no, and their own sign-in is open", app.Name)
		}
		app.RemoveCompany(of, true, true)
		if works, _ := app.OwnSignInWorks(); !works {
			t.Fatalf("the own sign-in stays shut after %s's Owner removed the only provider", app.Name)
		}
		if end := app.signInThroughCompanyOnSite(app.Address, name); end.state != "none" {
			t.Fatalf("a provider that is gone is still offered: %s", end.state)
		}
		app.Restart()
		app.AwaitOnline()
		app.requireNoCompany()
	})
}

// Somebody doesn't come in through the company for longer than their access lasts, and it ends. Then the Team removes the
// provider: that lets nobody back in by itself. The Owner does, and their device works again.
func TestJourneyLetsSomebodyBackIn(t *testing.T) {
	// Alone on its server: days pass on this server, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		domain := companyDomain(app)
		of := app.StartCompany(domain)
		member := app.Beside(app.colleague())
		member.signUpAt(domain)
		member.AwaitShell(true)
		member.Join(app.Invite(member.Address, "member"), app)
		app.LetIn(member, member.AwaitWaiting())
		member.AwaitOnline()
		name, _, _ := strings.Cut(member.Address, "@")
		app.world.hire(t, name, member.Address)
		if end := member.signInThroughCompanyOnSite(member.Address, name); end.state != "done" {
			t.Fatalf("somebody of the Team doesn't come in through the company: %s", end.state)
		}
		stands := func(when string, reason string) {
			t.Helper()
			if closed := member.closedTo(app); closed != reason {
				t.Fatalf("%s: the Team is %q to them, not %q", when, closed, reason)
			}
		}
		stands("after they came in", "")

		days := app.CompanyDays()
		member.Quit()
		app.AfterDays(days + 1)
		app.AwaitOnline()
		stands(fmt.Sprintf("after %d days", days+1), "sign_in_due")
		app.RemoveCompany(of, false, true)
		stands("after the removal", "sign_in_due")
		app.LetBackIn(member, false)
		stands("after the Owner's no", "sign_in_due")
		app.LetBackIn(member, true)
		stands("after the Owner's yes", "")
		member.start()
		member.AwaitOnline()
		app.AwaitRole(member, "member")
	})
}
