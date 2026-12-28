//go:build sidecar_alone

package alone

import (
	"encoding/json"
	"strings"
	"testing"
)

// What the app answers the system's sheet with, on a site's form.
type filled struct {
	Ok       bool   `json:"ok"`
	Code     string `json:"code"`
	Accounts struct {
		Logins []struct {
			EntryId      string `json:"entry_id"`
			Username     string `json:"username"`
			HasPassword  bool   `json:"has_password"`
			CredentialId string `json:"credential_id"`
		} `json:"logins"`
	} `json:"accounts"`
	Credential struct {
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"credential"`
	Registration *passkeyAnswer `json:"registration"`
	Assertion    *passkeyAnswer `json:"assertion"`
}

type passkeyAnswer struct {
	Id       string         `json:"id"`
	Response map[string]any `json:"response"`
}

// The person signs in on a site's form with the app as the system's password manager, and makes a passkey there (DESIGN-UI.md B8,
// 15-MAIL.md §15.8, owner decision 917): the site gets its own login and no other site gets anything, whatever it calls itself.
// The passkey signs in after a restart too. Android asks the app itself for that, and an iPhone, an iPad and a Mac its AutoFill
// extension (journey_mail_autofill_test.go): from the others the person copies the login's password, behind the device's unlock.
func TestJourneyFillsASitesForm(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		app.MakeAddress("dana")
		label, address := app.MakeCategory("shop.example")
		password := app.NewLoginPassword(label)
		if app.Name == "ios" || app.Name == "mac" {
			app.fillsByItsExtension(address, password)
			return
		}
		if app.Name != "android" {
			if shown := app.SeePassword(label); shown != password {
				t.Fatalf("%s gives its person no password to copy into shop.example's form", app.Name)
			}
			return
		}
		_, room := app.MakeCategory("inn.example")

		shop := app.fill("FillLogins", map[string]any{"origin": "https://shop.example", "max": 8})
		if !shop.Ok || len(shop.Accounts.Logins) != 1 || shop.Accounts.Logins[0].Username != address || !shop.Accounts.Logins[0].HasPassword {
			t.Fatalf("%s offers shop.example's form %+v", app.Name, shop.Accounts)
		}
		login := shop.Accounts.Logins[0].EntryId
		given := app.fill("FillCredential", map[string]any{"entry_id": login, "origin": "https://shop.example"})
		if !given.Ok || given.Credential.Username != address || given.Credential.Password != password {
			t.Fatalf("%s fills shop.example's form with another login than its own: %t %s", app.Name, given.Ok, given.Code)
		}
		for _, site := range []string{"https://inn.example", "https://shop.example.inn.example", "https://sh0p.example", "http://shop.example"} {
			offered := app.fill("FillLogins", map[string]any{"origin": site, "max": 8})
			for _, each := range offered.Accounts.Logins {
				if each.EntryId == login {
					t.Errorf("%s offers %s the login of shop.example", app.Name, site)
				}
			}
			if stolen := app.fill("FillCredential", map[string]any{"entry_id": login, "origin": site}); stolen.Ok || stolen.Credential.Password != "" {
				t.Fatalf("%s gives %s the password of shop.example", app.Name, site)
			}
		}

		inn := app.fill("FillLogins", map[string]any{"origin": "https://inn.example", "max": 8})
		if len(inn.Accounts.Logins) != 1 || inn.Accounts.Logins[0].Username != room {
			t.Fatalf("%s offers inn.example's form %+v", app.Name, inn.Accounts)
		}
		entry, challenge := inn.Accounts.Logins[0].EntryId, strings.Repeat("A", 43)
		made := app.fill("CreatePasskey", map[string]any{"entry_id": entry, "rp_id": "inn.example", "user_handle": "ZGFuYQ", "user_name": room,
			"challenge": challenge, "origin": "https://inn.example", "user_verified": true})
		if !made.Ok || made.Registration == nil || made.Registration.Id == "" {
			t.Fatalf("%s makes no passkey for inn.example: %s", app.Name, made.Code)
		}
		if other := app.fill("CreatePasskey", map[string]any{"entry_id": entry, "rp_id": "shop.example", "user_handle": "ZGFuYQ", "user_name": room,
			"challenge": challenge, "origin": "https://shop.example", "user_verified": true}); other.Ok {
			t.Fatalf("%s makes a passkey for shop.example in inn.example's login", app.Name)
		}

		app.Restart()
		app.AwaitOnline()
		known := app.fill("FillLogins", map[string]any{"rp_id": "inn.example", "max": 8})
		if len(known.Accounts.Logins) != 1 || known.Accounts.Logins[0].CredentialId != made.Registration.Id {
			t.Fatalf("%s offers inn.example no passkey after a restart: %+v", app.Name, known.Accounts)
		}
		asks := map[string]any{"entry_id": entry, "rp_id": "inn.example", "challenge": challenge, "origin": "https://inn.example", "user_verified": true,
			"allow_credentials": []string{made.Registration.Id}}
		signed := app.fill("GetPasskeyAssertion", asks)
		if !signed.Ok || signed.Assertion == nil || signed.Assertion.Id != made.Registration.Id || signed.Assertion.Response["signature"] == "" {
			t.Fatalf("%s doesn't sign in at inn.example with the passkey: %s", app.Name, signed.Code)
		}
		asks["rp_id"], asks["origin"] = "shop.example", "https://shop.example"
		if stolen := app.fill("GetPasskeyAssertion", asks); stolen.Ok || stolen.Assertion != nil {
			t.Fatalf("%s signs in at shop.example with inn.example's passkey", app.Name)
		}
	})
}

// One call that the system makes for a site's form. Its refusal is an answer too.
func (self *App) fill(method string, asks map[string]any) *filled {
	self.t.Helper()
	encoded, err := json.Marshal(asks)
	if err != nil {
		self.t.Fatal(err)
	}
	text, answer := "", &filled{}
	if err := json.Unmarshal(self.must(&request{Op: "act", On: "book", Name: method, Args: []any{string(encoded)}}), &text); err != nil {
		self.t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(text), answer); err != nil {
		self.t.Fatalf("%s: %s: %v", self.Name, method, err)
	}
	return answer
}
