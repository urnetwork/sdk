//go:build sidecar_alone

package alone

// journey_mail_autofill_test.go -- filling in other apps on an iPhone, an iPad and both Mac builds (DESIGN-UI.md B8): the person
// turns Burner on, and the system's AutoFill extension fills from a sealed copy that opens by their unlock alone. The extension's
// library is the released one, over the app's own folder and keys; the system around it is a stand-in (app/fill.go). Part of
// TestJourneyFillsASitesForm.

import (
	"encoding/json"
	"strings"
)

// What the extension's page showed last, and what it answered the system.
type autoFilled struct {
	StateId string   `json:"state_id"`
	EmptyId string   `json:"empty_id"`
	Rows    []string `json:"rows"`
	Outcome *struct {
		KindId            string
		ReasonId          string
		Username          string
		Password          string
		PasskeyId         []byte
		UserHandle        []byte
		Signature         []byte
		AttestationObject []byte
	} `json:"outcome"`
}

type autoFillSuggestion struct {
	KindId  string `json:"kind_id"`
	LoginId string `json:"login_id"`
	Origin  string `json:"origin"`
	Label   string `json:"label"`
}

func (self *App) autoFill(asks map[string]any) *autoFilled {
	self.t.Helper()
	answer := &autoFilled{}
	if err := json.Unmarshal(self.must(&request{Op: "fill", Args: []any{asks}}), answer); err != nil {
		self.t.Fatal(err)
	}
	return answer
}

func (self *App) autoFillSuggestions() []*autoFillSuggestion {
	self.t.Helper()
	suggestions := []*autoFillSuggestion{}
	if err := json.Unmarshal(self.must(&request{Op: "fill_suggestions"}), &suggestions); err != nil {
		self.t.Fatal(err)
	}
	return suggestions
}

// The page Fill in other apps, once it shows that all that Burner has fills: count logins or more, and nothing that waits.
func (self *App) awaitAutoFill(count int) {
	self.t.Helper()
	page := self.openOn("app", "FillSettings")
	defer page.Close()
	page.Await("Burner fills in other apps", func(page Snapshot) bool {
		return page.Text("state_id") == "on" && float64(count) <= page.Number("login_count") && page.Number("waiting_count") == 0 && 0 < page.Number("checked_at_millis")
	})
}

// address and password are the login of shop.example.
func (self *App) fillsByItsExtension(address string, password string) {
	self.t.Helper()
	page := self.openOn("app", "FillSettings")
	page.Await("the way to the system's switch", func(page Snapshot) bool { return page.Text("state_id") == "off" && page.Bool("can_turn_on") })
	if held := self.autoFillSuggestions(); len(held) != 0 {
		self.t.Fatalf("%s gives the system %d suggestions before the person turned Burner on", self.Name, len(held))
	}
	page.Act("TurnOn")
	page.Close()
	self.awaitAutoFill(1)

	suggested := ""
	for _, each := range self.autoFillSuggestions() {
		if each.Origin == "https://shop.example" && each.KindId == "password" {
			suggested = each.LoginId
		}
		if strings.Contains(each.LoginId+each.Label, "@") {
			self.t.Errorf("%s tells the system an account before the unlock: %+v", self.Name, each)
		}
	}
	for name, asks := range map[string]map[string]any{
		"the list":                   {"kind_id": "logins", "url": "https://shop.example/sign-in", "account": address},
		"the one above the keyboard": {"kind_id": "login", "url": "https://shop.example/sign-in", "login_id": suggested, "fill_id": "password"},
	} {
		if given := self.autoFill(asks); given.Outcome == nil || given.Outcome.KindId != "password" || given.Outcome.Username != address || given.Outcome.Password != password {
			self.t.Fatalf("%s doesn't fill shop.example's form from %s: %s %s", self.Name, name, given.StateId, given.EmptyId)
		}
	}
	for _, site := range []string{"https://inn.example", "https://shop.example.inn.example", "https://sh0p.example", "http://shop.example"} {
		for _, asks := range []map[string]any{{"kind_id": "logins", "url": site}, {"kind_id": "login", "url": site, "login_id": suggested, "fill_id": "password"}} {
			if stolen := self.autoFill(asks); 0 < len(stolen.Rows) || stolen.Outcome != nil && stolen.Outcome.KindId != "canceled" {
				self.t.Fatalf("%s gives %s the login of shop.example", self.Name, site)
			}
		}
	}
	self.Person = func(ask Ask) bool { return ask.Kind != "unlock" }
	if refused := self.autoFill(map[string]any{"kind_id": "logins", "url": "https://shop.example"}); refused.StateId != "locked" || 0 < len(refused.Rows) || refused.Outcome != nil {
		self.t.Fatalf("%s shows a login that the person didn't unlock: %s %v", self.Name, refused.StateId, refused.Rows)
	}
	self.Person = func(ask Ask) bool { return true }

	// a new account at another site, made where its form is, and a passkey for it: both go into Burner
	made := self.autoFill(map[string]any{"kind_id": "logins", "url": "https://inn.example/join", "sign_up": true})
	if made.Outcome == nil || made.Outcome.KindId != "password" || !strings.Contains(made.Outcome.Username, "@") || len(made.Outcome.Password) < 12 {
		self.t.Fatalf("%s makes no login for inn.example: %s", self.Name, made.StateId)
	}
	room, hash := made.Outcome.Username, []byte(strings.Repeat("h", 32))
	key := self.autoFill(map[string]any{"kind_id": "passkey", "rp_id": "inn.example", "client_data_hash": hash, "user_handle": []byte("dana"), "user_name": room, "account": room})
	if key.Outcome == nil || key.Outcome.KindId != "registered" || len(key.Outcome.PasskeyId) == 0 || len(key.Outcome.AttestationObject) == 0 {
		self.t.Fatalf("%s makes no passkey for inn.example: %s", self.Name, key.StateId)
	}
	self.awaitAutoFill(2)

	self.Restart()
	self.AwaitOnline()
	self.awaitAutoFill(2)
	if known := self.autoFill(map[string]any{"kind_id": "logins", "url": "https://inn.example", "account": room}); known.Outcome == nil ||
		known.Outcome.Username != room || known.Outcome.Password != made.Outcome.Password {
		self.t.Fatalf("%s lost the login that was made in inn.example's form: %s %v", self.Name, known.StateId, known.Rows)
	}
	signs := func(rpId string) *autoFilled {
		return self.autoFill(map[string]any{"kind_id": "logins", "rp_id": rpId, "client_data_hash": hash, "allow_passkeys": [][]byte{key.Outcome.PasskeyId}})
	}
	if signed := signs("inn.example"); signed.Outcome == nil || signed.Outcome.KindId != "passkey" || string(signed.Outcome.PasskeyId) != string(key.Outcome.PasskeyId) ||
		string(signed.Outcome.UserHandle) != "dana" || len(signed.Outcome.Signature) == 0 {
		self.t.Fatalf("%s doesn't sign in at inn.example with the passkey: %s", self.Name, signed.StateId)
	}
	if stolen := signs("shop.example"); 0 < len(stolen.Rows) || stolen.Outcome != nil && stolen.Outcome.KindId != "canceled" {
		self.t.Fatalf("%s signs in at shop.example with inn.example's passkey", self.Name)
	}

	// signed out, nothing of theirs fills on this device
	self.SignOut(false)
	if left := self.autoFill(map[string]any{"kind_id": "logins", "url": "https://shop.example"}); left.StateId != "not_set_up" || left.Outcome != nil {
		self.t.Fatalf("%s still fills after the sign-out: %s", self.Name, left.StateId)
	}
	if held := self.autoFillSuggestions(); len(held) != 0 {
		self.t.Fatalf("%s leaves the system %d suggestions after the sign-out", self.Name, len(held))
	}
}
