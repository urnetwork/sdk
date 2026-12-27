//go:build sidecar_alone

package alone

// company_key_test.go -- a Team's own key for its company's provider, in place of a secret (DESIGN-UI.md's TM8): the Owner makes
// it, and the provider's admin gives their page the public half that the Team's key address shows.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The public keys at a Team's key address, as anybody reads them there.
type teamKeys struct {
	address string
	set     string
	ids     []string
}

// What the company's admin reads on their provider's page, which signs the Team in by the keys of of.
func (self *World) companyWithKeys(t *testing.T, of teamKeys) company {
	t.Helper()
	return askWorld[company](t, self, "/company", url.Values{"keys": {of.set}})
}

// That admin gives the page those keys alone.
func (self *World) giveCompanyKeys(t *testing.T, of company, keys teamKeys) {
	t.Helper()
	self.ask(t, "/company/new-keys", url.Values{"client_id": {of.ClientId}, "keys": {keys.set}})
}

// Reads the keys at address, which has no private half of any.
func (self *App) keysAt(address string) teamKeys {
	self.t.Helper()
	at, err := url.Parse(address)
	if err != nil || at.Scheme != "https" || at.RawQuery != "" {
		self.t.Fatalf("%s shows no key address that a provider can read: %q", self.Name, address)
	}
	site := self.siteClient()
	defer site.CloseIdleConnections()
	response, err := site.Get(self.world.ApiUrl + at.Path)
	if err != nil {
		self.t.Fatal(err)
	}
	defer response.Body.Close()
	said, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK {
		self.t.Fatalf("the Team's key address answers %s: %v", response.Status, err)
	}
	set := struct {
		Keys []map[string]any `json:"keys"`
	}{}
	if err := json.Unmarshal(said, &set); err != nil {
		self.t.Fatal(err)
	}
	keys := teamKeys{address: address, set: string(said)}
	for _, key := range set.Keys {
		if key["d"] != nil {
			self.t.Fatal("the Team's key address shows a private key")
		}
		id, _ := key["kid"].(string)
		keys.ids = append(keys.ids, id)
	}
	return keys
}

// The key of of that before didn't have, alone.
func (self teamKeys) newSince(t *testing.T, before teamKeys) teamKeys {
	t.Helper()
	set := struct {
		Keys []map[string]any `json:"keys"`
	}{}
	if err := json.Unmarshal([]byte(self.set), &set); err != nil {
		t.Fatal(err)
	}
	set.Keys = slices.DeleteFunc(set.Keys, func(key map[string]any) bool {
		id, _ := key["kid"].(string)
		return slices.Contains(before.ids, id)
	})
	if len(set.Keys) != 1 {
		t.Fatalf("the key address has %d new keys", len(set.Keys))
	}
	one, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := set.Keys[0]["kid"].(string)
	return teamKeys{address: self.address, set: string(one), ids: []string{id}}
}

var (
	urKeyAddress = regexp.MustCompile(`(?m)^key address: (\S+)`)
	urNextKey    = regexp.MustCompile(`(?m)^(\S+)  new, not in use  `)
)

// The key address, as ur says it after a command of the key's.
func (self *App) urTeamKeys(shown string) teamKeys {
	self.t.Helper()
	if strings.Contains(shown, "PRIVATE KEY") {
		self.t.Fatal("ur shows the Team's private key")
	}
	said := urKeyAddress.FindStringSubmatch(shown)
	if said == nil {
		self.t.Fatalf("ur doesn't say where a provider reads the Team's key: %s", shown)
	}
	return self.keysAt(said[1])
}

// Connects the company's provider by a key that the Owner makes for it. The provider's page takes the key before it gives a
// client id, so the key is made while the form waits.
func (self *App) ConnectCompanyByKey() (of company, keys teamKeys) {
	self.t.Helper()
	if self.ur != nil {
		keys = self.urTeamKeys(self.UrAnswering([]typed{urYes, self.signingIn("admin")}, "admin", "idp", "key", "make", "--device"))
		of = self.world.companyWithKeys(self.t, keys)
		self.UrAnswering([]typed{self.signingIn("admin")}, "admin", "idp", "add", "--issuer="+of.Issuer, "--client-id="+of.ClientId, "--device")
		return of, keys
	}
	page := self.Open("TeamSignIn")
	defer page.Close()
	page.Await("the Team's sign-in", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("read.state")) && page.Text("change_reason_id") == ""
	})
	page.Act("OpenConnect")
	form := page.Await("the form", func(page Snapshot) bool { return page.Text("form.state_id") == "edit" }).Number("form.id")
	page.Act("SetAuth", form, "private_key_jwt")
	page.Await("that it needs a key", func(page Snapshot) bool { return page.Bool("form.needs_key") && page.Bool("keys.can_make") })
	page.Act("MakeKey")
	made := page.Await("the key", func(page Snapshot) bool {
		return page.Text("keys.url") != "" && page.Row("keys.keys", "state_id", "used") != nil
	})
	if made.shows("PRIVATE KEY") {
		self.t.Fatalf("%s shows the Team's private key", self.Name)
	}
	keys = self.keysAt(made.Text("keys.url"))
	of = self.world.companyWithKeys(self.t, keys)
	page.Act("SetIssuer", form, of.Issuer)
	page.Act("SetClientId", form, of.ClientId)
	page.Await("that it can be sent", func(page Snapshot) bool { return page.Bool("form.can_send") })
	page.Act("Connect", form)
	end := page.Await("that it is connected", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("form.state_id"))
	})
	if end.Text("form.state_id") != "done" {
		self.t.Fatalf("%s doesn't connect the provider: %s", self.Name, end)
	}
	return of, keys
}

// Publishes a new key beside the one in use.
func (self *App) NewTeamKey(before teamKeys) (added teamKeys) {
	self.t.Helper()
	if self.ur != nil {
		return self.urTeamKeys(self.UrAnswering([]typed{urYes, self.signingIn("admin")}, "admin", "idp", "key", "new", "--device")).newSince(self.t, before)
	}
	page := self.Open("TeamSignIn")
	defer page.Close()
	page.Await("that a new key can be made", func(page Snapshot) bool { return page.Bool("keys.can_new") })
	page.Act("OpenNewKey")
	self.confirmOfCompany(page, page.Await("the question", func(page Snapshot) bool {
		return page.Text("change.act_id") == "new_key" && page.Text("change.state_id") == "confirm"
	}))
	shown := page.Await("the new key beside the one in use", func(page Snapshot) bool {
		return page.Row("keys.keys", "state_id", "used") != nil && page.Row("keys.keys", "state_id", "next") != nil
	})
	return self.keysAt(shown.Text("keys.url")).newSince(self.t, before)
}

// The Team signs in with the new key from now on, once the person said yes.
func (self *App) UseTeamKey(answer bool) {
	self.t.Helper()
	if self.ur != nil {
		next := urNextKey.FindStringSubmatch(self.UrAnswering([]typed{self.signingIn("admin")}, "admin", "idp", "key", "--device"))
		if next == nil {
			self.t.Fatal("ur lists no new key")
		}
		answers, says := []typed{urNo}, "nothing changed"
		if answer {
			answers, says = []typed{urYes, self.signingIn("admin")}, "sign-ins use the new key"
		}
		if shown := self.UrAnswering(answers, "admin", "idp", "key", "use", next[1], "--device"); !strings.Contains(shown, says) {
			self.t.Fatalf("ur admin idp key use, answered %t: %s", answer, shown)
		}
		return
	}
	page := self.Open("TeamSignIn")
	defer page.Close()
	next := page.Await("the new key", func(page Snapshot) bool {
		key := page.Row("keys.keys", "state_id", "next")
		return key != nil && key.Bool("can_use")
	}).Row("keys.keys", "state_id", "next")
	page.Act("OpenUseKey", next.Text("id"))
	asks := page.Await("the question", func(page Snapshot) bool {
		return page.Text("change.act_id") == "use_key" && page.Text("change.state_id") == "confirm"
	})
	if !answer {
		self.leaveOfCompany(page, asks)
		return
	}
	self.confirmOfCompany(page, asks)
	page.Await("the new key in use, and the old one that ends", func(page Snapshot) bool {
		used, past := page.Row("keys.keys", "state_id", "used"), page.Row("keys.keys", "state_id", "past")
		return used != nil && used.Text("id") == next.Text("id") && past != nil && 0 < past.Number("end_millis")
	})
}
