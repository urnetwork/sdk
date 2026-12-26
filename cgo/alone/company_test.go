//go:build sidecar_alone

package alone

// company_test.go -- a Team's own sign-in provider (DESIGN-UI.md's TM8): the Owner connects it, and the company's people come in
// through it.

import (
	"net/url"
	"slices"
	"testing"
)

type company struct {
	Issuer   string `json:"issuer"`
	ClientId string `json:"client_id"`
	Secret   string `json:"secret"`
}

// What the company's admin reads on their provider's page.
func (self *World) company(t *testing.T) company {
	t.Helper()
	return askWorld[company](t, self, "/company", nil)
}

// The company gives somebody an account at its provider.
func (self *World) hire(t *testing.T, name string, address string) {
	t.Helper()
	self.ask(t, "/company/hire", url.Values{"name": {name}, "email": {address}})
}

// name signs in on the provider's page at address: where that sends their browser.
func (self *World) signInAtCompany(t *testing.T, address string, name string) (back string) {
	t.Helper()
	return self.ask(t, "/company/sign-in", url.Values{"url": {address}, "name": {name}})
}

// Connects the company's provider to the person's Team.
func (self *App) ConnectCompany(of company) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.UrTrySigningIn(nil, "admin", "idp", "add", "--issuer="+of.Issuer, "--client-id="+of.ClientId, "--client-auth=client_secret"); err != nil {
			self.t.Fatalf("ur connects no provider that gives a secret: %s", shown)
		}
		return
	}
	page := self.Open("TeamSignIn")
	defer page.Close()
	ready := page.Await("the Team's sign-in", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("read.state"))
	})
	if reason := ready.Text("change_reason_id"); reason != "" {
		self.t.Fatalf("%s can't connect a provider: %s", self.Name, reason)
	}
	page.Act("OpenConnect")
	form := page.Await("the form", func(page Snapshot) bool { return page.Text("form.state_id") == "edit" }).Number("form.id")
	page.Act("SetIssuer", form, of.Issuer)
	page.Act("SetClientId", form, of.ClientId)
	page.Act("SetAuth", form, "client_secret")
	page.Act("SetClientSecret", form, of.Secret)
	whole := page.Await("that it can be sent", func(page Snapshot) bool { return page.Bool("form.can_send") && page.Bool("form.has_secret") })
	if whole.shows(of.Secret) {
		self.t.Errorf("%s hands the secret back to its page", self.Name)
	}
	page.Act("Connect", form)
	end := page.Await("that it is connected", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("form.state_id"))
	})
	if end.Text("form.state_id") != "done" {
		self.t.Fatalf("%s doesn't connect the provider: %s", self.Name, end)
	}
	page.Await("the provider in the list", func(page Snapshot) bool { return page.Row("providers", "issuer", of.Issuer) != nil })
}
