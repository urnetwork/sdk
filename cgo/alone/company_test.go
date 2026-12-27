//go:build sidecar_alone

package alone

// company_test.go -- a Team's own sign-in provider (DESIGN-UI.md's TM8, plan/PORTING-TEAM-SSO.md): the Owner connects it, and the
// company's people come in through it. ur has no page of its own for that: its person signs in on our site, and allows ur there.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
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
		// it takes the secret on the terminal, and only then has the person allow the command
		shown, err := self.ur.enter(self.t.Context(), []typed{{prompt: "client secret (not shown): ", answer: of.Secret}, self.signingIn("admin")},
			"admin", "idp", "add", "--issuer="+of.Issuer, "--client-id="+of.ClientId, "--client-auth=client_secret", "--device")
		if strings.Contains(shown, of.Secret) {
			self.t.Error("ur shows the provider's secret")
		}
		if err != nil {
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

// The company has its provider make another secret: the Team's sign-in is broken until it has that one.
func (self *World) changeCompanySecret(t *testing.T, of *company) {
	t.Helper()
	of.Secret = self.ask(t, "/company/new-secret", url.Values{"client_id": {of.ClientId}})
}

// A Team of people with addresses of domain's, whose sign-in the Owner connects.
func (self *App) StartCompany(domain string) (of company) {
	self.t.Helper()
	self.signUpAt(domain)
	self.GetIn()
	self.makeTeam()
	self.world.serveDomain(self.t, domain, self.addDomain(domain))
	self.verifyDomain(domain)
	of = self.world.company(self.t)
	self.ConnectCompany(of)
	return of
}

// What a sign-in through the company came to: none, link, pending, done, or why it failed. network is the Team that it names.
type companySignIn struct {
	state   string
	network string
	byJwt   string
}

// The sign-in screen with address: name signs in at the company's own page in the person's browser. Where nobody knows that
// person here yet, they sign in to their own account once. Done, the app is in the Team.
func (self *App) SignInThroughCompany(address string, name string) companySignIn {
	self.t.Helper()
	platform, ok := map[string]string{"ios": "ios", "android": "android", "mac": "macos", "windows": "windows", "linux": "linux"}[self.Name]
	if !ok {
		end := self.signInThroughCompanyOnSite(address, name)
		if end.state == "done" {
			if self.ur != nil {
				self.allowUrOnSite(end.byJwt)
			} else {
				self.must(&request{Op: "enter", Args: []any{end.byJwt}})
			}
		}
		return end
	}
	page := self.openOn("api", "TeamLogin", platform)
	defer page.Close()
	page.Act("Look", address)
	if page.Await("whether the address has a Team", func(page Snapshot) bool {
		return slices.Contains([]string{"offered", "none", "failed"}, page.Text("state_id")) && page.Text("email") == address
	}).Text("state_id") == "none" {
		return companySignIn{state: "none"}
	}
	page.Act("Open")
	open := page.Await("the browser", func(page Snapshot) bool { return slices.Contains([]string{"browser", "failed"}, page.Text("state_id")) })
	if open.Text("state_id") == "failed" {
		return companySignIn{state: open.Text("error_id")}
	}
	back := self.comeBackFrom(self.world.signInAtCompany(self.t, open.Text("url"), name))
	if own := map[bool]string{true: "ur://oauth/sso", false: "urnetwork://oauth/sso"}[self.Name == "android"]; !strings.HasPrefix(back, own) {
		self.t.Fatalf("the browser doesn't open %s again: it goes to %s", self.Name, strings.SplitN(back, "?", 2)[0])
	}
	page.Act("Return", back)
	ended := func(page Snapshot) bool {
		return slices.Contains([]string{"link", "pending", "done", "failed"}, page.Text("state_id"))
	}
	shown := page.Await("what comes of it", ended)
	if shown.Text("state_id") == "link" {
		if shown.Text("network_name") == "" {
			self.t.Errorf("%s doesn't say which Team it links to: %s", self.Name, shown)
		}
		page.Act("Link", self.siteSignIn())
		shown = page.Await("what comes of the link", func(page Snapshot) bool { return ended(page) && page.Text("state_id") != "link" })
	}
	end := companySignIn{state: shown.Text("state_id"), network: shown.Text("network_name")}
	switch end.state {
	case "failed":
		end.state = shown.Text("error_id")
	case "done":
		page.Read("TakeByJwt", &end.byJwt)
		self.must(&request{Op: "enter", Args: []any{end.byJwt}})
	}
	return end
}

// The person's browser goes from the company's page to our server, and from there back to the app or our site.
func (self *App) comeBackFrom(callback string) (address string) {
	self.t.Helper()
	at, err := url.Parse(callback)
	if err != nil {
		self.t.Fatal(err)
	}
	site := self.siteClient()
	defer site.CloseIdleConnections()
	site.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := site.Get(self.world.ApiUrl + at.RequestURI())
	if err != nil {
		self.t.Fatal(err)
	}
	defer response.Body.Close()
	if address = response.Header.Get("Location"); response.StatusCode != http.StatusFound || address == "" {
		self.t.Fatalf("our server sends nobody back from the company's page: %s", response.Status)
	}
	return address
}

// ur.io's own sign-in through a Team, call by call (react/src/auth/teamSignIn.js).
func (self *App) signInThroughCompanyOnSite(address string, name string) companySignIn {
	self.t.Helper()
	verifier := rand.Text() + rand.Text()
	digest := sha256.Sum256([]byte(verifier))
	state := base64.RawURLEncoding.EncodeToString([]byte(`{"platform":"web","mode":"popup","token":"` + rand.Text() + `"}`))
	found := struct {
		Url   string `json:"authorization_url"`
		Error any    `json:"error"`
	}{}
	self.site("/auth/sso-discover", "", map[string]any{"email": address, "state": state, "code_challenge": base64.RawURLEncoding.EncodeToString(digest[:])}, &found)
	if found.Error != nil {
		return companySignIn{state: "provider_unavailable"}
	}
	if found.Url == "" {
		return companySignIn{state: "none"}
	}
	back := self.comeBackFrom(self.world.signInAtCompany(self.t, found.Url, name))
	fragment, ours := strings.CutPrefix(back, "https://ur.io/auth/sso/callback#")
	given, err := url.ParseQuery(fragment)
	if err != nil || !ours || given.Get("state") != state {
		self.t.Fatalf("the browser doesn't come back to our site: %s", strings.SplitN(back, "#", 2)[0])
	}
	if refused := given.Get("error"); refused != "" {
		return companySignIn{state: refused}
	}
	redeem := func(code string, own string) (answer struct {
		ByJwt    string `json:"by_jwt"`
		Network  string `json:"network_name"`
		Pending  bool   `json:"pending"`
		Link     bool   `json:"link_required"`
		LinkCode string `json:"link_code"`
		Error    *struct {
			Code string `json:"code"`
		} `json:"error"`
	}) {
		self.site("/auth/sso-sign-in", own, map[string]any{"code": code, "code_verifier": verifier, "link": own != ""}, &answer)
		return answer
	}
	answer := redeem(given.Get("code"), "")
	if answer.Link {
		if answer.Network == "" {
			self.t.Error("our site isn't told which Team it links to")
		}
		answer = redeem(answer.LinkCode, self.siteSignIn())
	}
	switch {
	case answer.Error != nil:
		return companySignIn{state: answer.Error.Code}
	case answer.Pending:
		return companySignIn{state: "pending", network: answer.Network}
	case answer.ByJwt == "":
		return companySignIn{state: "failed"}
	}
	return companySignIn{state: "done", network: answer.Network, byJwt: answer.ByJwt}
}

// ur login, which the person allows on our site, where they are signed in with credential. The page shows the code that ur shows.
func (self *App) allowUrOnSite(credential string) {
	self.t.Helper()
	if shown, err := self.ur.enter(self.t.Context(), []typed{self.allowingOnSite(credential)}, "login", "--device"); err != nil {
		self.t.Fatalf("ur login, allowed by somebody of the company: %v: %s", err, shown)
	}
	self.ur.network = ""
}

// The code that a command of ur's shows, and the person's yes to it on our site.
func (self *App) allowingOnSite(credential string) typed {
	self.t.Helper()
	return typed{prompt: "a code for our site", does: func(shown string) bool {
		codes := urSignInPrompt.FindStringSubmatch(shown)
		if codes == nil {
			return false
		}
		consent := struct {
			Command struct {
				Code    string `json:"consent_code"`
				Receipt string `json:"consent_receipt"`
			} `json:"admin_command"`
		}{}
		self.site("/oauth/device_consent", credential, map[string]any{"user_code": codes[1]}, &consent)
		if consent.Command.Code != codes[2] {
			self.t.Errorf("our site shows another code than ur: %q and %q", consent.Command.Code, codes[2])
		}
		self.site("/oauth/device_approve", credential, map[string]any{"user_code": codes[1], "approve": true, "consent_receipt": consent.Command.Receipt}, &json.RawMessage{})
		return true
	}}
}

// Whether the person's own address and password still sign them in. An Owner whom that shuts out gets the word that opens the
// repair of the Team's sign-in.
func (self *App) OwnSignInWorks() (works bool, repair string) {
	self.t.Helper()
	answer := struct {
		siteSignIn
		Code   string `json:"code"`
		Repair struct {
			Token string `json:"token"`
		} `json:"repair"`
	}{}
	status, said := self.siteAnswer("/auth/login-with-password", "", map[string]any{"user_auth": self.Address, "password": self.password, "verify_otp_numeric": true}, &answer)
	if status == http.StatusOK && answer.Network.ByJwt != "" {
		return true, ""
	}
	if err := json.Unmarshal([]byte(said), &answer); err != nil || status != http.StatusForbidden || answer.Code != "team_sso_required" {
		self.t.Fatalf("the own sign-in is refused with something else: %d: %s", status, said)
	}
	return false, answer.Repair.Token
}

// Everybody has to come in through the company from now on, or no longer. The person's no leaves it.
func (self *App) RequireCompany(required bool, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		state, answers := "off", []typed{urNo}
		if required {
			state = "on"
		}
		if answer && required {
			answers = []typed{urYes, self.signingIn("admin")}
		} else if answer {
			// the Owner's own sign-in is shut, on another terminal too: they allow it on our site, where the company let them in
			name, _, _ := strings.Cut(self.Address, "@")
			end := self.signInThroughCompanyOnSite(self.Address, name)
			if end.state != "done" {
				self.t.Fatalf("the Owner doesn't come in to our site through the company: %s", end.state)
			}
			answers = []typed{urYes, self.allowingOnSite(end.byJwt)}
		}
		shown, err := self.ur.enter(self.t.Context(), answers, "admin", "idp", "require", state, "--device")
		if err != nil || strings.Contains(shown, "nothing changed") == answer {
			self.t.Fatalf("ur admin idp require %s, answered %t: %v: %s", state, answer, err, shown)
		}
		return
	}
	page := self.Open("TeamSignIn")
	defer page.Close()
	page.Await("the Team's sign-in as it is", func(page Snapshot) bool { return page.Bool("required_known") && page.Bool("required") == !required })
	page.Act("OpenRequire", required)
	asks := page.Await("the question", func(page Snapshot) bool { return page.Text("change.state_id") == "confirm" })
	if !answer {
		page.Act("CloseChange", asks.Number("change.id"))
		page.Await("no question", func(page Snapshot) bool { return page.at("change") == nil && page.Bool("required") == !required })
		return
	}
	page.Act("ConfirmChange", asks.Number("change.id"))
	end := page.Await("that it holds", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("change.state_id"))
	})
	if end.Text("change.state_id") != "done" {
		self.t.Fatalf("%s doesn't change it: %s", self.Name, end)
	}
	page.Await("the Team's sign-in as it is now", func(page Snapshot) bool { return page.Bool("required") == required })
}

// An Owner whom the broken provider keeps out gives the Team its new secret, on the one page that is open to them.
func (self *App) RepairCompany(of company) {
	self.t.Helper()
	works, token := self.OwnSignInWorks()
	if works || token == "" {
		self.t.Fatalf("an Owner who is kept out gets no repair: %t", works)
	}
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), append(self.personSigningIn(), typed{prompt: "client secret (not shown): ", answer: of.Secret}),
			"admin", "idp", "repair", "secret")
		if err != nil || !strings.Contains(shown, "now sign in through your Team again") {
			self.t.Fatalf("ur doesn't give the Team its new secret: %v: %s", err, shown)
		}
		if strings.Contains(shown, of.Secret) || strings.Contains(shown, self.password) {
			self.t.Error("ur shows the provider's secret, or the person's password")
		}
		return
	}
	if self.Name == "browser" {
		self.repairCompanyOnSite(token, of)
		return
	}
	// the app's own sign-in is refused, and leaves it the repair
	if _, err := self.process.send(&request{Op: "sign_in", Args: []any{map[string]string{"address": self.Address, "password": self.password}}}); err == nil {
		self.t.Fatalf("%s signs an Owner in past the company", self.Name)
	}
	page := self.openOn("api", "TeamRepair")
	defer page.Close()
	open := page.Await("the provider", func(page Snapshot) bool {
		return page.Bool("can_renew") && page.Row("providers", "client_id", of.ClientId) != nil
	})
	page.Act("OpenRenew", open.Row("providers", "client_id", of.ClientId).Text("id"))
	id := page.Await("the field", func(page Snapshot) bool { return page.Bool("change.needs_secret") }).Number("change.id")
	page.Act("SetNewSecret", id, of.Secret)
	if whole := page.Await("that it can be sent", func(page Snapshot) bool { return page.Bool("change.can_send") }); whole.shows(of.Secret) {
		self.t.Errorf("%s hands the secret back to its page", self.Name)
	}
	page.Act("ConfirmChange", id)
	page.Await("that the company's sign-in is next", func(page Snapshot) bool { return page.Text("next_id") == "team" })
}

// components/TeamSignIn.jsx, TeamRepairView: the repair's word stays in that page's memory.
func (self *App) repairCompanyOnSite(token string, of company) {
	self.t.Helper()
	answer := struct {
		Idp struct {
			Providers []struct {
				Id       string `json:"idp_id"`
				ClientId string `json:"client_id"`
			} `json:"providers"`
		} `json:"idp"`
		Open  []string `json:"open"`
		Done  []string `json:"done"`
		Error any      `json:"error"`
	}{}
	self.site("/auth/team-repair", "", map[string]any{"token": token, "action": "read"}, &answer)
	if len(answer.Idp.Providers) != 1 || answer.Idp.Providers[0].ClientId != of.ClientId || !slices.Contains(answer.Open, "secret") {
		self.t.Fatalf("the repair doesn't show the company's provider: %+v", answer)
	}
	self.site("/auth/team-repair", "", map[string]any{"token": token, "action": "secret", "idp_id": answer.Idp.Providers[0].Id, "client_secret": of.Secret}, &answer)
	if answer.Error != nil || !slices.Contains(answer.Done, "secret") {
		self.t.Fatalf("the repair doesn't take the new secret: %+v", answer)
	}
}
