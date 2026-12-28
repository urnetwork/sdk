//go:build sidecar_alone

package alone

// device_test.go -- a person's own devices side by side: two that each hold their own data are paired, and a sign-in that is
// open elsewhere is ended.

import (
	"encoding/json"
	"net/http"
	"regexp"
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

// Takes the offer of another device, which both show their number after. ur alone shows it as soon as it offered.
func (self *App) acceptPairing() {
	self.t.Helper()
	page := self.openPairings()
	defer page.Close()
	found := page.Await("the other device's offer", func(page Snapshot) bool { return pairingRow(page, "waiting").Text("action_id") == "offer" })
	page.Act("Offer", pairingRow(found, "waiting").Text("key"))
	page.Await("the number", func(page Snapshot) bool { return digits(page.Text("number.number_text")) != "" })
}

// Offers other the pairing, or takes its offer. The person reads the number here and says whether it is the one that other shows.
func (self *App) PairWith(other *App, same func(number string) bool) {
	self.t.Helper()
	if self.ur != nil {
		id, asked, matches := other.sidecarId(), false, false
		self.Until("the other device", func() bool { return strings.Contains(self.Ur("pair", "ls"), id) })
		// a match lets the other device in, so the computer's unlock comes after it
		unlock := self.unlocking(true)
		unlock.optional = true
		answers := []typed{{prompt: "[y/N] ", answer: "y"}, {}, unlock}
		answers[1].does = func(shown string) bool {
			_, text, _ := strings.Cut(shown, "pairing number with ")
			_, text, _ = strings.Cut(text, "\n")
			text, asks, _ := strings.Cut(text, "Does the other device show exactly this number?")
			if !strings.Contains(asks, "[y/N] ") {
				return false
			}
			text, _, _ = strings.Cut(text, "on the other device")
			asked, answers[1].answer = true, "n"
			if matches = same(digits(text)); matches {
				answers[1].answer = "y"
			}
			return true
		}
		// numbers that differ are no pairing, and ur ends as with every command that did nothing
		if shown, err := self.ur.enter(self.t.Context(), answers, "pair", "add", id); !asked || (err == nil) != matches {
			self.t.Fatalf("ur asked for the numbers %t, which were the same %t: %v: %s", asked, matches, err, shown)
		}
		return
	}
	page := self.openPairings()
	defer page.Close()
	found := page.Await("the other device", func(page Snapshot) bool { return pairingRow(page, "candidate", "waiting").Text("action_id") != "" })
	switch row := pairingRow(found, "candidate", "waiting"); {
	case row.Text("action_id") != "offer":
		page.Act("Compare", row.Text("key"))
	case row.Text("group_id") == "waiting":
		// the other one offered, and the number shows by itself from here on
		page.Act("Offer", row.Text("key"))
	default:
		page.Act("Offer", row.Text("key"))
		other.acceptPairing()
	}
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

// Ends every sign-in but this one, where the person sees count of them.
func (self *App) EndOtherSignIns(count int) {
	self.t.Helper()
	if self.ur != nil {
		if listed := self.UrAsPerson(nil, "account", "sessions"); strings.Count(listed, "signed in ") < count || !strings.Contains(listed, "(this computer)") {
			self.t.Fatalf("ur doesn't list the person's %d sign-ins: %s", count, listed)
		}
		if shown := self.UrAsPerson([]typed{urNo}, "account", "sessions", "end", "--others"); !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur ends sign-ins without the yes: %s", shown)
		}
		if shown := self.UrAsPerson([]typed{urYes}, "account", "sessions", "end", "--others"); !strings.Contains(shown, "This computer stays signed in.") {
			self.t.Errorf("ur doesn't say that this computer stays: %s", shown)
		}
		return
	}
	page := self.Open("ClientSession")
	defer page.Close()
	page.Act("SetVisible", true)
	page.Await("the person's sign-ins", func(page Snapshot) bool {
		return page.Bool("loaded") && int(page.Number("other_session_count")) == count-1
	})
	page.Act("RevokeOtherSessions")
	page.Await("that this one alone is left", func(page Snapshot) bool { return page.Bool("loaded") && page.Number("other_session_count") == 0 })
}

// Waits until this app knows that its sign-in was ended somewhere else.
func (self *App) AwaitSignedOut() {
	self.t.Helper()
	if self.ur != nil {
		self.ur.awaitStatus(self.t, "to be signed out", func(status *urStatus) bool {
			return len(status.Networks) == 1 && status.Networks[0].State != "online" && status.Networks[0].Reason == "session_ended"
		})
		return
	}
	self.awaitStanding("to be signed out", func(standing Snapshot) bool {
		if self.Name == "windows" || self.Name == "linux" {
			// its window asks our server for the plan now and then, which is how a computer hears of it. Refused once the sign-in ended
			self.process().send(&request{Op: "plan"})
		}
		if self.Name != "windows" && self.Name != "linux" && standing.Text("state_id") == "off" {
			// a phone's Sidecar closes with the sign-in, and its sign-in page says that another device ended it
			cause := ""
			if err := json.Unmarshal(self.must(&request{Op: "sign_in_ended"}), &cause); err != nil {
				self.t.Fatal(err)
			}
			return cause == "session_revoked"
		}
		// a desktop's host has the app sign out, and a phone's asks its person to sign in again
		return standing.Bool("signed_out") || standing.Text("state_id") == "not_signed_in" || standing.Text("sign_in_act_id") == "sign_in_again"
	})
}

var (
	urApiKeyPattern = regexp.MustCompile(`(?m)anyone who has it can use your account\.\n(\S+)$`)
	urApiKeyLine    = regexp.MustCompile(`(?m)^[0-9a-f-]{36}  (.+?)  made `)
)

// Makes an API key: the key, which is shown this once, and what it is known by from then on.
func (self *App) MakeApiKey(name string) (key string, id string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAsPerson([]typed{urNo}, "account", "api-keys", "create", name); !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur makes an API key without the yes: %s", shown)
		}
		shown := self.UrAsPerson([]typed{urYes}, "account", "api-keys", "create", name)
		key, made := urApiKeyPattern.FindStringSubmatch(shown), urMadePattern.FindStringSubmatch(shown)
		if key == nil || made == nil {
			self.t.Fatalf("ur makes no API key: %s", shown)
		}
		return key[1], made[1]
	}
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

// The API keys as the app lists them, by their names, and all that it holds of them.
func (self *App) apiKeys() (names []string, whole string) {
	self.t.Helper()
	if self.ur != nil {
		whole = self.UrAsPerson(nil, "account", "api-keys")
		for _, line := range urApiKeyLine.FindAllStringSubmatch(whole, -1) {
			names = append(names, line[1])
		}
		return names, whole
	}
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
	if self.ur != nil {
		self.UrAsPerson([]typed{urYes}, "account", "api-keys", "delete", id)
		return
	}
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
