//go:build sidecar_alone

package alone

// journey_team_own_keys_test.go -- whether a Team's members may use provider keys of their own (row team-own-keys of sidecar's
// EVERY-APP.md; owner decision 1210, decision 1554; DESIGN-THIRD-PASS 56.9). An Owner turns it off in each app, and a call with
// such a key stops there, the Owner's and a member's; they turn it on, and it goes on. A member can't.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What ur's person writes into the Team's rules, which have no command of their own for it.
const noOwnKeysLine = `  "compute": { "providers": ["*", "no-provider-keys"] },`

// The page with the Team's switch: the Team's own, and in the browser the one beside it, whose yes the key origin's sheet takes.
func (self *App) openOwnKeys() (page *View, now Snapshot) {
	self.t.Helper()
	name := "Team"
	if self.Name == "browser" {
		name = "TeamOwnKeys"
	}
	page = self.Open(name)
	return page, page.Await("whether members may use keys of their own", func(page Snapshot) bool {
		return page.at("own_keys") != nil && page.Text("own_keys.reason_id") != "unread"
	})
}

// The person turns the switch. With yes false they are asked and don't do it.
func (self *App) SwitchOwnKeys(allowed bool, yes bool) {
	self.t.Helper()
	if self.ur != nil {
		self.urOwnKeys(allowed, yes)
		return
	}
	page, now := self.openOwnKeys()
	defer page.Close()
	if reason := now.Text("own_keys.reason_id"); reason != "" || now.Bool("own_keys.allowed") == allowed {
		self.t.Fatalf("%s can't turn the members' own keys to %v: %s", self.Name, allowed, now)
	}
	if self.Name == "browser" {
		person := self.Person
		self.Person = func(ask Ask) bool { return yes && (person == nil || person(ask)) }
		defer func() { self.Person = person }()
	}
	page.Act("OpenOwnKeys", allowed)
	if self.Name != "browser" && !allowed {
		asked := page.Await("what turning it off does", func(page Snapshot) bool { return page.Text("own_keys.change.state_id") == "confirm" })
		id := int64(asked.Number("own_keys.change.id"))
		if !yes {
			page.Act("CloseOwnKeys", id)
			page.Await("the switch as it was", func(page Snapshot) bool { return page.at("own_keys.change") == nil && page.Bool("own_keys.allowed") })
			return
		}
		page.Act("ConfirmOwnKeys", id)
	}
	end := page.Await("the change of the switch", func(page Snapshot) bool {
		return page.at("own_keys.change") == nil && page.Bool("own_keys.allowed") == allowed || page.Text("own_keys.change.state_id") == "failed"
	})
	if failed := end.Text("own_keys.change.error_id"); (failed != "") == yes {
		self.t.Fatalf("%s's switch, answered %v, ended with %q: %s", self.Name, yes, failed, end)
	}
	if !yes {
		page.Act("CloseOwnKeys", int64(end.Number("own_keys.change.id")))
		page.Await("the switch as it was", func(page Snapshot) bool {
			return page.at("own_keys.change") == nil && page.Bool("own_keys.allowed") != allowed
		})
	}
}

// ur's person writes it into the Team's rules in a file, and saves them.
func (self *App) urOwnKeys(allowed bool, yes bool) {
	self.t.Helper()
	path := filepath.Join(self.directory, "rules.hujson")
	if err := os.WriteFile(path, []byte(self.urRulesWith(!allowed)), 0o600); err != nil {
		self.t.Fatal(err)
	}
	if !yes {
		if shown := self.UrAnswering([]typed{urNo}, "acl", "push", path); !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur saves rules after a no: %s", shown)
		}
		return
	}
	if shown := self.UrAnswering(self.signs(), "acl", "push", path); !strings.Contains(shown, "the policy is saved") {
		self.t.Fatalf("ur doesn't save the rules: %s", shown)
	}
}

// The Team's rules as they stand, with the line that takes the members' own keys away, or without it.
func (self *App) urRulesWith(noOwnKeys bool) string {
	self.t.Helper()
	lines, inside := []string{}, false
	for _, line := range strings.Split(strings.ReplaceAll(self.Ur("acl", "show", "--file"), "\r\n", "\n"), "\n") {
		if strings.Contains(line, `"no-provider-keys"`) {
			continue
		}
		lines = append(lines, line)
		if line == "{" && !inside {
			inside = true
			if noOwnKeys {
				lines = append(lines, noOwnKeysLine)
			}
		}
	}
	if !inside {
		self.t.Fatalf("ur shows no rules: %s", strings.Join(lines, "\n"))
	}
	return strings.Join(lines, "\n")
}

// A member sees the switch, or is told of it, and can't turn it.
func (self *App) requireOthersSwitch(team *App) {
	self.t.Helper()
	if self.ur != nil {
		path := filepath.Join(self.directory, "rules.hujson")
		if err := os.WriteFile(path, []byte("{\n"+noOwnKeysLine+"\n}\n"), 0o600); err != nil {
			self.t.Fatal(err)
		}
		if shown, err := self.ur.enter(self.t.Context(), self.signs(), "acl", "push", path); err == nil {
			self.t.Fatalf("a member saves the Team's rules with ur: %s", shown)
		}
		return
	}
	page, now := self.openOwnKeys()
	defer page.Close()
	if reason := now.Text("own_keys.reason_id"); reason != "role" {
		self.t.Fatalf("%s tells a member %q of the Team's switch: %s", self.Name, reason, now)
	}
	page.Act("OpenOwnKeys", !now.Bool("own_keys.allowed"))
	// the page has taken the act once it has read again
	page.Act("Refresh")
	if now := page.Await("the switch after it", func(page Snapshot) bool { return page.at("own_keys") != nil }); now.at("own_keys.change") != nil {
		self.t.Fatalf("%s lets a member turn the Team's switch: %s", self.Name, now)
	}
}

// A session on a key of the person's own, which has answered once.
func (self *App) startOwnKeyBot() *bot {
	self.t.Helper()
	self.AcceptTiers()
	self.CallModelsDirectly()
	key, host := self.world.providerKey(self.t, self.Address)
	self.AddOwnKey("work", "https://"+host+"/v1", key)
	bot := self.NewBot(self.ownKeyModelName())
	bot.Script(turn{After: "say", Text: "Your own key opens this."}, turn{After: "say", Text: "Your own key opens this again."})
	bot.Say("Who pays for this talk?")
	bot.AwaitReply("Your own key opens this.")
	bot.AwaitIdle()
	return bot
}

func TestJourneySwitchesTheMembersOwnKeys(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.StartTeam()
		app.StartRules()
		member := app.Beside(app.colleague())
		app.TakeIn(member, "member")
		bots := []*bot{app.startOwnKeyBot(), member.startOwnKeyBot()}

		app.SwitchOwnKeys(false, false)
		app.SwitchOwnKeys(false, true)
		member.requireOthersSwitch(app)
		cards, pages := make([]string, len(bots)), make([]*View, len(bots))
		for i, bot := range bots {
			// a run that uses a key stops at its next call, once the Team's rules have reached its device
			bot.app.awaitOwnKeyModel(false)
			asked := len(bot.Heard().Asks)
			bot.Say("And now?")
			pages[i], cards[i] = bot.awaitRefusedModel()
			if asks := bot.Heard().Asks; len(asks) != asked {
				t.Fatalf("%s uses a key that the Team doesn't allow: %+v", bot.app.Name, asks)
			}
		}

		app.SwitchOwnKeys(true, true)
		for i, bot := range bots {
			bot.app.awaitOwnKeyModel(true)
			bot.retryRefused(pages[i], cards[i])
			bot.AwaitReply("Your own key opens this again.")
			for _, ask := range bot.AwaitScriptEnd().Asks {
				if ask.Key != bot.app.Address {
					t.Errorf("%s asked the company with another key: %+v", bot.app.Name, ask)
				}
			}
		}
	})
}

// The key's model can be picked, or can't by the Team's word, which the picker says.
func (self *App) awaitOwnKeyModel(allowed bool) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("offering the key's model as the Team says", func() bool {
			for _, field := range strings.Fields(self.Ur("models")) {
				if strings.Contains(field, "-"+ownKeyModel+"-") {
					return allowed
				}
			}
			return !allowed
		})
		return
	}
	picker := self.Open("ModelPicker", "choice", "", "", "", "")
	defer picker.Close()
	picker.Act("SetShowAll", true)
	picker.Await("the key's model as the Team says", func(page Snapshot) bool {
		row := page.Row("rows", "name", ownKeyModel)
		return row != nil && row.Bool("can_pick") == allowed && (allowed || strings.Contains(row.Text("reason"), "provider keys of their own"))
	})
}
