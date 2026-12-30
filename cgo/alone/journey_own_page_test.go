//go:build sidecar_alone

package alone

// journey_own_page_test.go -- a page at an address on the person's own domain (owner decisions 1532, 1544 and 1546; DESIGN-UI.md's BR6,
// plan/PORTING-OWN-DOMAIN-PAGE.md). Row page-own-domain of plan/w8/EVERY-APP.md. The certificate authority is the tests' own, at the
// real one's name, and looks at the domain's records as the real one does.

import (
	"slices"
	"strings"
	"testing"
)

// On the free plan and in the network's first week, which has one public address: the person's site at their own domain is that one,
// with the name of ours that it has too. The domain is offered once it is shown to be theirs. The person agrees to the authority's
// terms, says yes to the page, sets the records that the app names and no others, and adds the host. A stranger opens the page at the
// domain, and nobody does once it is stopped. Taken off the list, it leaves the network's zone as well.
func TestJourneyServesAPageAtTheirOwnDomain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		computer := app.computerAtHome()
		app.manages(computer)
		app.AddApprovalKey()
		stranger := app.Beside(app.colleague())
		port, domain := computer.StartServer(), "garden-"+app.kind+".example"
		host := "www." + domain
		opens := func(address string) bool {
			seen := stranger.visit(address, "none")
			return seen.Status == 200 && seen.Body == "the person's page"
		}

		app.RefusesOwnDomain(computer, port, host, domain)
		records := app.addDomain(domain)
		app.world.serveDomain(t, domain, records)
		app.verifyDomain(domain)

		address, also := app.PublishAtOwnDomain(computer, port, host, domain, records)
		if address != "https://"+host || also == address || !strings.HasPrefix(also, "https://") {
			t.Fatalf("%s publishes %s at %q and %q", app.Name, host, address, also)
		}
		if !opens(address) || !opens(also) {
			t.Fatalf("a stranger opens %s: %t, and %s: %t", address, opens(address), also, opens(also))
		}

		app.StopOwnPage(computer, host)
		app.Until("closing the page", func() bool { return !opens(address) && !opens(also) })
		app.ForgetOwnPage(computer, host)
	})
}

// A domain that nobody has shown to be theirs is no choice.
func (self *App) RefusesOwnDomain(computer *App, port int, host string, domain string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), self.personSigningIn(), urOwnPage(port, host, domain)...); err == nil || !strings.Contains(shown, "ur admin domains add "+domain) {
			self.t.Fatalf("ur publishes at a domain that isn't theirs (%v): %s", err, shown)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	names.Act("OpenForm", port)
	form := names.Await("whether there is a domain", func(page Snapshot) bool {
		return page.at("form") != nil && !page.Bool("form.reading") && !slices.Contains([]string{"", "reading"}, page.Text("form.domains_reason_id"))
	})
	if len(form.Texts("form.domains")) != 0 || form.Text("form.domains_reason_id") != "none" {
		self.t.Fatalf("%s offers a domain that isn't theirs, or doesn't say that there is none: %s", self.Name, form)
	}
	names.Act("CloseForm")
}

func (self *App) StopOwnPage(computer *App, host string) {
	self.t.Helper()
	if self.ur != nil {
		self.Ur("bridge", "public-tls", "--stop", host)
		return
	}
	self.StopName(computer, "https://"+host)
}

// Takes the page that has ended off the list, and its host out of the network's zone with it.
func (self *App) ForgetOwnPage(computer *App, host string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering(append(self.personSigningIn(), urYes), "bridge", "public-tls", "--remove", host); !strings.Contains(shown, host+" is out of your network's DNS") {
			self.t.Fatalf("ur leaves %s in the network: %s", host, shown)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	ended := names.Await("the page that ended", func(page Snapshot) bool { return page.Row("names", "host", host).Bool("can_forget") }).Row("names", "host", host)
	names.Act("ForgetName", ended.Text("key"))
	names.Await("the list without it", func(page Snapshot) bool {
		return page.Text("read.state") != "loading" && page.Row("names", "host", host) == nil
	})
}
