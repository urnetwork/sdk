//go:build sidecar_alone

package alone

// device_test.go -- a person's own devices side by side: two that each hold their own data are paired, and a sign-in that is
// open elsewhere is ended.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

func (self *App) openPairings() (page *View) {
	self.t.Helper()
	page = self.Open("StoragePairing")
	shown := page.Await("the paired devices", func(page Snapshot) bool { return page.Bool("can_pair") || page.Text("reason_id") != "" })
	if !shown.Bool("can_pair") {
		self.t.Fatalf("%s pairs with no device: %s", self.Name, shown)
	}
	return page
}

// The one row in the group, or nil.
func pairingRow(page Snapshot, groups ...string) Snapshot {
	for _, row := range page.List("rows") {
		if slices.Contains(groups, row.Text("group_id")) {
			return row
		}
	}
	return nil
}

// Lets the person's other devices find this one for a few minutes.
func (self *App) OpenPairing() {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "pair", "add")
		return
	}
	page := self.openPairings()
	defer page.Close()
	page.Act("OpenPairing")
	page.Await("that pairing is open", func(page Snapshot) bool { return page.Bool("open") })
}

// Offers other the pairing, or takes its offer. The person reads the number here and says whether it is the one that other shows.
func (self *App) PairWith(other *App, same func(number string) bool) {
	self.t.Helper()
	if self.ur != nil {
		answers := []typed{{prompt: "[y/N] ", answer: "y"}, {}}
		answers[1].does = func(shown string) bool {
			_, text, _ := strings.Cut(shown, "pairing number with ")
			_, text, _ = strings.Cut(text, "\n")
			text, asks, _ := strings.Cut(text, "Does the other device show exactly this number?")
			if !strings.Contains(asks, "[y/N] ") {
				return false
			}
			text, _, _ = strings.Cut(text, "on the other device")
			answers[1].answer = "n"
			if same(digits(text)) {
				answers[1].answer = "y"
			}
			return true
		}
		self.UrAnswering(answers, "pair", "add", other.sidecarId())
		return
	}
	page := self.openPairings()
	defer page.Close()
	found := page.Await("the other device", func(page Snapshot) bool { return pairingRow(page, "candidate", "waiting") != nil })
	if row := pairingRow(found, "candidate", "waiting"); row.Text("action_id") == "offer" {
		page.Act("Offer", row.Text("key"))
	}
	found = page.Await("the number to compare", func(page Snapshot) bool { return pairingRow(page, "waiting").Text("action_id") == "compare" })
	page.Act("Compare", pairingRow(found, "waiting").Text("key"))
	shown := page.Await("the number", func(page Snapshot) bool { return digits(page.Text("number.number_text")) != "" })
	page.Act("Confirm", shown.Number("number.version"), same(digits(shown.Text("number.number_text"))))
	page.Await("that the answer counts", func(page Snapshot) bool { return page.at("number") == nil && page.Text("acting_key") == "" })
}

// Waits until this device is paired, or no longer is.
func (self *App) AwaitPaired(paired bool) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("the pairing", func() bool { return strings.Contains(self.Ur("pair", "ls"), "\n    paired") == paired })
		return
	}
	page := self.openPairings()
	defer page.Close()
	page.Await("the pairing", func(page Snapshot) bool { return (pairingRow(page, "paired") != nil) == paired })
}

func (self *App) Unpair(other *App) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "pair", "rm", other.sidecarId())
		return
	}
	page := self.openPairings()
	defer page.Close()
	found := page.Await("the paired device", func(page Snapshot) bool { return pairingRow(page, "paired").Text("action_id") == "unpair" })
	page.Act("Unpair", pairingRow(found, "paired").Text("key"))
}

// "Where you are signed in", as "ClientSession" shows it, once it has as many sign-ins as count.
func (self *App) openSignIns(count int) (page *View, shown Snapshot) {
	self.t.Helper()
	if self.ur != nil {
		self.t.Fatal("ur names ur.io's page for this and does nothing itself (ur account)")
	}
	page = self.Open("ClientSession")
	page.Act("SetVisible", true)
	return page, page.Await("the person's sign-ins", func(page Snapshot) bool {
		return page.Bool("loaded") && int(page.Number("other_session_count")) == count-1
	})
}

// Ends every sign-in but this one.
func (self *App) EndOtherSignIns(count int) {
	self.t.Helper()
	page, _ := self.openSignIns(count)
	defer page.Close()
	page.Act("RevokeOtherSessions")
	page.Await("that this one alone is left", func(page Snapshot) bool { return page.Bool("loaded") && page.Number("other_session_count") == 0 })
}

// Waits until this app knows that its sign-in was ended somewhere else.
func (self *App) AwaitSignedOut() {
	self.t.Helper()
	self.awaitStanding("to be signed out", func(standing Snapshot) bool {
		return standing.Bool("signed_out") || standing.Text("reason") == "signed_out" || standing.Text("sign_in_act_id") == "sign_in_again"
	})
}

// Makes an API key: the key, which is shown this once, and what it is known by from then on.
func (self *App) MakeApiKey(name string) (key string, id string) {
	self.t.Helper()
	self.requireKeysPage()
	made := struct {
		Id     string    `json:"id"`
		ApiKey string    `json:"api_key"`
		Error  *struct{} `json:"error"`
	}{}
	if err := json.Unmarshal(self.must(&request{Op: "create_api_key", Args: []any{name}}), &made); err != nil || made.ApiKey == "" || made.Error != nil {
		self.t.Fatalf("%s makes no API key (%v)", self.Name, err)
	}
	return made.ApiKey, made.Id
}

func (self *App) requireKeysPage() {
	self.t.Helper()
	if self.ur != nil {
		self.t.Fatal("ur names ur.io's page for API keys and does nothing itself (ur account)")
	}
}

// The API keys as the app lists them, by their names, and all that it holds of them.
func (self *App) apiKeys() (names []string, whole string) {
	self.t.Helper()
	listed := struct {
		ApiKeys []struct {
			Name string `json:"name"`
		} `json:"api_keys"`
	}{}
	read := self.must(&request{Op: "api_keys"})
	if err := json.Unmarshal(read, &listed); err != nil {
		self.t.Fatal(err)
	}
	for _, key := range listed.ApiKeys {
		names = append(names, key.Name)
	}
	return names, string(read)
}

func (self *App) EndApiKey(id string) {
	self.t.Helper()
	self.must(&request{Op: "delete_api_key", Args: []any{id}})
}

// Whether a program of the person's gets in with key.
func (self *App) keyWorks(key string) bool {
	self.t.Helper()
	site := self.siteClient()
	defer site.CloseIdleConnections()
	request, err := http.NewRequestWithContext(self.t.Context(), http.MethodGet, self.world.ApiUrl+"/network/clients", nil)
	if err != nil {
		self.t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := site.Do(request)
	if err != nil {
		self.t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}
