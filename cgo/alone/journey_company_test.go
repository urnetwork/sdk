//go:build sidecar_alone

package alone

// journey_company_test.go -- journey F: a Team whose people sign in through their company, from each app (row team-sign-in of
// plan/w8/EVERY-APP.md; DESIGN-UI.md's TM8, DESIGN.md §7.6, plan/PORTING-TEAM-SSO.md). The company, its provider and its domain
// are the tests' own.

import (
	"strings"
	"testing"
)

func companyDomain(app *App) string {
	return "team-" + strings.ToLower(strings.ReplaceAll(app.t.Name()[strings.LastIndex(app.t.Name(), "/")+1:], "_", "-")) + "-" + strings.ReplaceAll(newHome(), ".", "-") + ".example"
}

// Somebody of the company signs in through it: they link their own account once, an admin lets them in, and from then on the
// company's page is all that they need. An address of no company is offered nothing.
func TestJourneySignsInThroughTheCompany(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		domain := companyDomain(app)
		owner := app.Beside(app.colleague())
		owner.StartCompany(domain)

		app.signUpAt(domain)
		app.GetIn()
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

		app.SignOut(true)
		if end := app.SignInThroughCompany(app.Address, name); end.state != "done" {
			t.Fatalf("%s doesn't sign somebody of the Team in through their company: %s", app.Name, end.state)
		}
		app.NetworkId = owner.NetworkId
		owner.LetIn(app, app.AwaitWaiting())
		app.AwaitOnline()
	})
}

// The Owner has everybody come in through the company, themselves too, and takes that back. Before they came in that way once
// themselves they can't, or they would shut themselves out.
func TestJourneyRequiresTheCompany(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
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
	forEachApp(t, func(t *testing.T, app *App) {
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
