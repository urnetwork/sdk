//go:build sidecar_alone

package alone

// journey_publish_test.go -- journey F: a public name for a port, and who may come. Rows bridge-sign-in (BR5, NET-4) and
// connected-apps (A5) of plan/w8/EVERY-APP.md.

import (
	"strings"
	"testing"
)

// A name is up only after the person's yes. Whoever they invite signs in and gets in, somebody else with an account of ours
// doesn't, and nobody does once the name is stopped.
func TestJourneySignsPeopleInToAName(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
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

// The person sees in their app which site they signed in to with URnetwork, and has it forgotten.
func TestJourneyLeavesASite(t *testing.T) {
	forEachApp(t, func(t *testing.T, app *App) {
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
		app.AwaitSite(address, true)
		app.ForgetSite(address, true)
		app.AwaitSite(address, false)
	})
}
