//go:build sidecar_alone

package alone

// journey_account_sign_in_test.go -- journey A, after a start: the first page of the account asks for the sign-in, once, where
// the app keeps none on its disk (HOME-12; DESIGN.md §18.7, D-SDK-11).

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"testing"
)

// The person quits the app and starts it again. Burner takes an address and the Bot answers, and nothing has asked for
// anything. Windows' and Linux's app then ask for the sign-in before the first page of the account, and before no other one
// until they end. Their files never hold it, and a Mac's don't show it to another program.
func TestJourneyAsksForTheAccountOnceAStart(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		asks := 0
		if app.Name == "windows" || app.Name == "linux" {
			asks = 1
		}
		requireAsks := func(when string, count int) {
			t.Helper()
			if app.accountAsks != count {
				t.Errorf("%s has asked for the sign-in to the account %d times %s, not %d", app.Name, app.accountAsks, when, count)
			}
			app.requireAccountOnNoFile(when)
		}
		bot := app.StartBot()
		bot.Script(turn{After: "say", Text: "Good morning."})
		bot.Say("Hello.")
		bot.AwaitReply("Good morning.")
		bot.AwaitIdle()
		bot.Close()
		app.requireAccountOnNoFile("after the sign-up")

		app.Restart()
		app.AwaitOnline()
		app.MakeAddress("garden")
		bot.Reopen()
		bot.Script(turn{After: "say", Has: "And now", Text: "Good evening."})
		bot.Say("And now?")
		bot.AwaitReply("Good evening.")
		bot.AwaitIdle()
		requireAsks("before a page of the account", 0)

		_, id := app.MakeApiKey("the shop's script")
		requireAsks("by the first page of the account", asks)
		app.EndApiKey(id)
		app.apiKeys()
		if app.ur == nil {
			app.NetworkName()
			app.Open("ConnectedApps").Close()
			app.Leave()
			app.Return()
			app.NetworkName()
		}
		requireAsks("by the pages after it", asks)

		app.Restart()
		app.AwaitOnline()
		requireAsks("after another start", 0)
		app.apiKeys()
		requireAsks("by that start's first page of the account", asks)
	})
}

var signInPattern = regexp.MustCompile(`eyJ[\w-]+\.(eyJ[\w-]+)\.[\w-]+`)

// Windows' and Linux's app has its device's own sign-in on its disk, and never the one to the account: that would name no
// device. The Mac's app seals both. A phone, a browser and ur keep the account's in a place of their own (§18.7).
func (self *App) requireAccountOnNoFile(when string) {
	self.t.Helper()
	switch self.Name {
	case "windows", "linux", "mac":
	default:
		return
	}
	devices := 0
	self.eachFile(func(name string, content []byte) {
		for _, found := range signInPattern.FindAllSubmatch(content, -1) {
			claims := struct {
				NetworkId string `json:"network_id"`
				ClientId  string `json:"client_id"`
			}{}
			if payload, err := base64.RawURLEncoding.DecodeString(string(found[1])); err != nil || json.Unmarshal(payload, &claims) != nil || claims.NetworkId == "" {
				continue
			}
			switch {
			case claims.ClientId == "":
				self.t.Errorf("%s has a sign-in to the account in %s %s", self.Name, name, when)
			case self.Name == "mac":
				self.t.Errorf("%s shows its device's sign-in to every program, in %s %s", self.Name, name, when)
			default:
				devices += 1
			}
		}
	})
	if devices == 0 && self.Name != "mac" {
		self.t.Errorf("%s has no sign-in of its device on its disk %s: nothing was read", self.Name, when)
	}
}
