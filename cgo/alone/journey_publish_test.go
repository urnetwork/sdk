//go:build sidecar_alone

package alone

// journey_publish_test.go -- journey F: a public name for a port, and who may come. Rows bridge-publish
// (BR2, BR3), bridge-sign-in (BR5, NET-4) and connected-apps (A5) of plan/w8/EVERY-APP.md.

import (
	"strings"
	"testing"
)

// A port of the person's computer gets an address that everybody can open, from whichever app they have. A port where nothing
// answers gets none, nor does a name that is given already. The name ends as the computer starts anew, and is given again.
func TestJourneyGivesAPortAName(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
		app.manages(computer)
		stranger := app.Beside(app.colleague())
		port, other := computer.StartServer(), computer.StartServer()

		if reason := app.RefusesName(computer, 1, "nothing"); reason == "" || app.ur == nil && reason != "port_closed" {
			t.Fatalf("%s publishes a port where nothing answers, or says %q", app.Name, reason)
		}
		address := app.PublishPort(computer, port, "garden", "public")
		if seen := stranger.visit(address, "none"); seen.Status != 200 || seen.Body != "the person's page" {
			t.Fatalf("a stranger opens %s and sees %+v", address, seen)
		}
		if reason := app.RefusesName(computer, other, "garden"); reason == "" || app.ur == nil && reason != "taken" {
			t.Errorf("%s gives a name twice, or says %q", app.Name, reason)
		}

		computer.Restart()
		computer.AwaitOnline()
		app.Until("closing the name with its computer's restart", func() bool { return stranger.visit(address, "none").Status != 200 })
		app.PublishAgain(computer, port, "garden", address)
		app.Until("opening the name again", func() bool { return stranger.visit(address, "none").Status == 200 })
	})
}

// A name is up only after the person's yes. Whoever they invite signs in and gets in, somebody else with an account of ours
// doesn't, and nobody does once the name is stopped.
func TestJourneySignsPeopleInToAName(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
		app.manages(computer)
		guest, stranger := app.Beside(app.colleague()), app.Beside(app.colleague())
		guest.SignUp()
		stranger.SignUp()
		port := computer.StartServer()

		app.PublishInVain(computer, port, "shed", "invited")
		address := app.PublishPort(computer, port, "garden", "invited")
		if _, refused := guest.Visit(address); refused == "" {
			t.Fatalf("somebody whom nobody invited gets in to %s", address)
		}
		app.InviteToName("garden", guest.Address)
		app.Until("letting the guest in", func() bool {
			seen, refused := guest.Visit(address)
			return refused == "" && strings.Contains(seen.Body, "the person's page")
		})
		if seen, refused := stranger.Visit(address); refused == "" {
			t.Fatalf("a stranger gets in to %s: %+v", address, seen)
		}

		app.StopName(computer, address)
		app.Until("closing the name", func() bool {
			seen, _ := guest.Visit(address)
			return seen.Refused != "" || seen.Status != 200
		})
	})
}

// The rules of a name that is up are changed from any app (BR5). Whoever is invited no more is out, and the others still get in.
// One path is opened to everybody by a yes of its own, a no leaves it shut, and the rest of the name asks as before. The name
// stays up through all of it, and with the last invitation gone nobody gets in.
func TestJourneyChangesANamesRules(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
		app.manages(computer)
		guest, other, stranger := app.Beside(app.colleague()), app.Beside(app.colleague()), app.Beside(app.colleague())
		guest.SignUp()
		other.SignUp()
		getsIn := func(visitor *App, address string) bool {
			seen, refused := visitor.Visit(address)
			return refused == "" && strings.Contains(seen.Body, "the person's page")
		}
		isOpen := func(address string) bool { return stranger.visit(address, "none").Status == 200 }

		address := app.PublishPort(computer, computer.StartServer(), "garden", "invited")
		app.InviteToName("garden", guest.Address, other.Address)
		app.Until("letting both guests in", func() bool { return getsIn(guest, address) && getsIn(other, address) })
		app.WithdrawFromName("garden", guest.Address, other.Address)
		app.Until("keeping the one out who is invited no more", func() bool { return !getsIn(guest, address) })
		if !getsIn(other, address) {
			t.Fatalf("%s took one invitation back, and the other guest is out too", app.Name)
		}

		app.OpenPathOfName(address, "/open", false)
		if isOpen(address + "/open") {
			t.Fatalf("%s opened a path on a no", app.Name)
		}
		app.OpenPathOfName(address, "/open", true)
		app.Until("opening the path", func() bool { return isOpen(address + "/open") })
		if isOpen(address) || isOpen(address+"/opened") || getsIn(guest, address) {
			t.Fatalf("%s opened more of %s than its one path", app.Name, address)
		}
		if !getsIn(other, address) {
			t.Fatalf("%s opened a path, and who is invited gets in to %s no more", app.Name, address)
		}
		app.ClosePathOfName(address, "/open")
		app.Until("closing the path", func() bool { return !isOpen(address + "/open") })

		app.WithdrawFromName("garden", other.Address)
		app.Until("keeping everybody out once nobody is invited", func() bool { return !getsIn(other, address) })
	})
}

// A name for whoever has the link: the address alone lets nobody in, the link does, a new link ends the one before with whoever
// came by it, and with the name's end none is worth anything.
func TestJourneyGivesALinkToAName(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Compute)
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
		app.manages(computer)
		friend, stranger := app.Beside(app.colleague()), app.Beside(app.colleague())
		getsIn := func(visitor *App, address string) bool {
			seen := visitor.visit(address, "none")
			if seen.Status == 302 || seen.Status == 303 {
				seen = visitor.visit("https://"+strings.Split(address, "/")[2]+"/", "none")
			}
			return seen.Status == 200 && strings.Contains(seen.Body, "the person's page")
		}

		address, link := app.PublishByLink(computer, computer.StartServer(), "garden")
		if !strings.HasPrefix(link, address+"/.well-known/ur/link?t=") {
			t.Fatalf("%s's link isn't one of %s", app.Name, address)
		}
		if getsIn(stranger, address) {
			t.Fatalf("a stranger gets in to %s without the link", address)
		}
		if !getsIn(friend, link) {
			t.Fatalf("%s's link lets nobody in", app.Name)
		}

		next := app.NewNameLink(computer, address, link)
		if getsIn(friend, address) || getsIn(stranger, link) {
			t.Fatalf("%s's old link is worth something after a new one", app.Name)
		}
		if !getsIn(friend, next) {
			t.Fatalf("%s's new link lets nobody in", app.Name)
		}

		app.StopName(computer, address)
		app.Until("closing the name", func() bool { return !getsIn(friend, next) && !getsIn(friend, address) })
	})
}

// The person sees in their app which site they signed in to with URnetwork, and has it forgotten.
func TestJourneyLeavesASite(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		host := app.Beside("linux")
		host.SignUp()
		host.Pay(Pro)
		host.SetUp()
		host.AddApprovalKey()
		address := host.PublishPort(host, host.StartServer(), "garden", "accounts")
		if seen, refused := app.Visit(address); refused != "" || !strings.Contains(seen.Body, "the person's page") {
			t.Fatalf("the name lets nobody in who has an account: %+v %s", seen, refused)
		}
		app.AwaitSite(address, true)
		app.ForgetSite(address, false)
		app.Restart()
		app.AwaitOnline()
		app.AwaitSite(address, true)
		app.ForgetSite(address, true)
		app.AwaitSite(address, false)
	})
}
