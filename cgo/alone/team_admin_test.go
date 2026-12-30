//go:build sidecar_alone

package alone

// team_admin_test.go -- what an Owner does for the whole Team in their app: a key that brings devices in, the Team's domain, the
// record of what happened, and closing it.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Makes a key for one device, shown once: the key and what it is known by from then on.
func (self *App) MakeAuthKey() (secret string, id string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAsPerson([]typed{urYes}, "admin", "auth-keys", "create", "--expires=1h", "--network="+self.NetworkId)
		key, made := urKeyPattern.FindStringSubmatch(shown), urMadePattern.FindStringSubmatch(shown)
		if key == nil || made == nil {
			self.t.Fatalf("ur makes no key for a device: %s", shown)
		}
		if listed := self.UrAsPerson(nil, "admin", "auth-keys", "--network="+self.NetworkId); !strings.Contains(listed, made[1]) || strings.Contains(listed, key[1]) {
			self.t.Errorf("ur doesn't list the key, or shows it again: %s", listed)
		}
		return key[1], made[1]
	}
	page := self.openWays("auth_key")
	defer page.Close()
	page.Act("OpenForm", "auth_key")
	opened := page.Await("the form", func(page Snapshot) bool { return page.Text("form.state_id") == "edit" })
	form := opened.Number("form.id")
	page.Act("SetUses", form, 1)
	page.Await("that it can be made", func(page Snapshot) bool { return page.Bool("form.can_send") && page.Number("form.uses") == 1 })
	page.Act("Send", form)
	made := page.Await("the key", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("form.state_id"))
	})
	if secret = made.Text("form.secret"); secret == "" {
		self.t.Fatalf("%s makes no key: %s", self.Name, made)
	}
	page.Act("CloseForm", form)
	// one that was ended before may leave the list at the same time
	listed := page.Await("the key in the list", func(page Snapshot) bool {
		id = ""
		for _, key := range page.List("auth_keys") {
			if opened.Row("auth_keys", "id", key.Text("id")) == nil {
				id = key.Text("id")
			}
		}
		return page.at("form") == nil && id != ""
	})
	if listed.shows(secret) {
		self.t.Errorf("%s still shows the key once it is closed", self.Name)
	}
	return secret, id
}

func (self *App) openWays(way string) (page *View) {
	self.t.Helper()
	page = self.Open("TeamAdd")
	ways := page.Await("the ways into the Team", func(page Snapshot) bool { return len(page.List("ways")) != 0 })
	if row := ways.Row("ways", "id", way); row == nil || row.Text("reason_id") != "" {
		self.t.Fatalf("%s can't use %s: %s", self.Name, way, ways)
	}
	return page
}

// Ends the key, or with a no leaves it as it is.
func (self *App) EndAuthKey(id string, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		// a key that lets devices in takes the computer's unlock too
		says, does := []typed{urNo}, "nothing changed"
		if answer {
			says, does = self.signs(), "ended "+id
		}
		if shown := self.UrAsPerson(says, "admin", "auth-keys", "revoke", id, "--network="+self.NetworkId); !strings.Contains(shown, does) {
			self.t.Fatalf("ur admin auth-keys revoke, answered %t: %s", answer, shown)
		}
		return
	}
	if answer && self.Name == "browser" {
		self.endLettingIn(id)
	}
	page := self.openWays("auth_key")
	defer page.Close()
	page.Await("the key", func(page Snapshot) bool { return page.Row("auth_keys", "id", id) != nil })
	page.Act("OpenEnd", "auth_key", id)
	end := page.Await("the question", func(page Snapshot) bool { return page.Text("end.state_id") == "confirm" }).Number("end.id")
	if !answer {
		page.Act("CancelEnd", end)
		page.Await("that the question is gone", func(page Snapshot) bool { return page.at("end") == nil })
		return
	}
	page.Act("ConfirmEnd", end)
	shown := page.Await("that it ended", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("end.state_id"))
	})
	if shown.Text("end.state_id") != "done" || shown.Bool("end.key_still_admits") {
		self.t.Fatalf("%s doesn't end the key: %s", self.Name, shown)
	}
}

// ur.io's page knows the server's keys, and the Team's own device which of them let devices in: that ends first.
func (self *App) endLettingIn(id string) {
	self.t.Helper()
	page := self.Open("TeamKeys")
	defer page.Close()
	key := page.Await("what the Team knows of its keys", func(page Snapshot) bool { return page.Bool("ready") }).Row("keys", "id", id)
	if key == nil || key.Number("admits_until_millis") == 0 {
		return
	}
	page.Act("EndLettingIn", key.Text("key"))
	page.Await("that it lets nobody in", func(page Snapshot) bool {
		key := page.Row("keys", "id", id)
		if key != nil && key.Text("end_error_id") != "" {
			self.t.Fatalf("ur.io doesn't end what the key lets in: %s", key)
		}
		return key == nil || key.Number("admits_until_millis") == 0
	})
}

// This computer joins the network with key, as a server without a person does.
func (self *App) ConnectWith(key string) (shown string, err error) {
	self.t.Helper()
	path := filepath.Join(self.directory, "key")
	if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
		self.t.Fatal(err)
	}
	return self.ur.enter(self.t.Context(), nil, "connect", "--token-file="+path)
}

// Has the domain looked at again before its record stands: it isn't theirs yet.
func (self *App) CheckDomainInVain(domain string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.UrTrySigningIn(nil, "admin", "domains", "verify", domain); err == nil && strings.Contains(shown, "is verified") {
			self.t.Fatalf("ur takes a domain that nobody proved: %s", shown)
		}
		return
	}
	page := self.Open("TeamDomains")
	defer page.Close()
	page.Await("the domain", func(page Snapshot) bool { return page.Row("domains", "domain", domain) != nil })
	page.Act("CheckNow", domain)
	shown := page.Await("what the look found", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("check.state_id"))
	})
	if shown.Bool("check.found") || shown.Row("domains", "domain", domain).Text("state_id") == "verified" {
		self.t.Fatalf("%s takes a domain that nobody proved: %s", self.Name, shown)
	}
}

// Gives the domain up, or with a no keeps it.
func (self *App) RemoveDomain(domain string, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		person := self.Person
		self.Person = func(ask Ask) bool { return ask.Kind != "consent" || answer }
		defer func() { self.Person = person }()
		// ur asks nothing here: allowing the command on the other terminal is the yes
		if shown, err := self.UrTrySigningIn(nil, "admin", "domains", "remove", domain); (err == nil) != answer {
			self.t.Fatalf("ur admin domains remove, answered %t: %s (%v)", answer, shown, err)
		}
		return
	}
	page := self.Open("TeamDomains")
	defer page.Close()
	page.Await("the domain", func(page Snapshot) bool { return page.Row("domains", "domain", domain) != nil })
	page.Act("OpenRemoval", domain)
	id := page.Await("the question", func(page Snapshot) bool { return page.Text("removal.state_id") == "confirm" }).Number("removal.id")
	if !answer {
		page.Act("CancelRemoval", id)
		page.Await("that the question is gone", func(page Snapshot) bool { return page.at("removal") == nil })
		return
	}
	page.Act("ConfirmRemoval", id)
	page.Await("that the domain is gone", func(page Snapshot) bool {
		return page.Row("domains", "domain", domain) == nil && page.Text("read.state") != "loading"
	})
}

// Finds one event in the Team's record, by the server's word for it, and answers who did it, as the app says it.
func (self *App) AwaitEvent(action string) (actor string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("the event "+action, func() bool {
			for _, line := range strings.Split(self.UrSigningIn(nil, "admin", "events"), "\n") {
				if fields := strings.Fields(line); 5 < len(fields) && fields[3] == action {
					actor = fields[2]
				}
			}
			return actor != ""
		})
		return actor
	}
	page := self.Open("TeamAudit")
	defer page.Close()
	page.Await("the event "+action, func(page Snapshot) bool {
		row := page.Row("rows", "action_id", action)
		actor = row.Text("actor_name")
		return row != nil
	})
	return actor
}

// Closes the Team for everybody: only its exact name does it.
func (self *App) CloseTeam(team string) {
	self.t.Helper()
	if self.ur != nil {
		// another name does nothing
		if shown := self.UrAsPerson([]typed{{prompt: "to keep the Team: ", answer: team + "x"}}, "team", "delete", team); !strings.Contains(shown, "nothing was deleted") {
			self.t.Fatalf("ur closes the Team for another name: %s", shown)
		}
		if shown := self.UrAsPerson([]typed{{prompt: "to keep the Team: ", answer: team}}, "team", "delete", team); !strings.Contains(shown, " is deleted.") {
			self.t.Fatalf("ur doesn't close the Team: %s", shown)
		}
		return
	}
	view, question := "Team", "deletion."
	if self.Name == "browser" {
		view, question = "TeamDeletion", ""
	}
	page := self.Open(view)
	defer page.Close()
	setName, confirm := "SetDeletionName", "ConfirmDeletion"
	if self.Name == "browser" {
		setName, confirm = "SetName", "Confirm"
		page.Act("Open", team)
	} else {
		page.Await("that the Team can be closed", func(page Snapshot) bool { return page.Bool("show_delete") && page.Text("delete_reason_id") == "" })
		page.Act("OpenDeletion")
	}
	id := page.Await("the question", func(page Snapshot) bool { return page.Text(question+"state_id") == "confirm" }).Number(question + "id")
	// another name does nothing: the question still stands when the right one is typed
	page.Act(setName, id, team+"x")
	page.Act(confirm, id)
	page.Act(setName, id, team)
	page.Await("that it can be closed", func(page Snapshot) bool { return page.Bool(question + "can_confirm") })
	page.Act(confirm, id)
	end := page.Await("that it is closed", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text(question+"state_id"))
	})
	if end.Text(question+"state_id") != "done" {
		self.t.Fatalf("%s doesn't close the Team: %s", self.Name, end)
	}
	if self.Name != "browser" {
		self.awaitTeamEnd()
	}
}

// The sdk tells the app that the Team is over for this person, and the app ends its sign-in there.
func (self *App) awaitTeamEnd() {
	self.t.Helper()
	ended := ""
	if err := json.Unmarshal(self.must(&request{Op: "team_ended"}), &ended); err != nil || ended != self.NetworkId {
		self.t.Fatalf("%s hears of the end of %q, not of %s (%v)", self.Name, ended, self.NetworkId, err)
	}
}

// A rule by which from may open port on to's devices.
func (self *App) AddRule(from *App, to *App, port int, note string) {
	self.t.Helper()
	ports := "tcp:" + strconv.Itoa(port)
	if self.ur != nil {
		self.UrAnswering(self.signs(), "acl", "rule", "add", "--note="+note, "--src="+from.Address, "--dst="+to.Address, "--allow=dial", "--ports="+ports)
		return
	}
	self.changeRules(func(rules *View) {
		rules.Act("AddRule", "grant")
		rules.Await("a new rule", func(page Snapshot) bool { return page.at("editor") != nil })
		for _, part := range [][2]string{{"src", from.Address}, {"dst", to.Address}} {
			rules.Act("AddRulePart", part[0], part[1])
		}
		rules.Act("SetRuleWay", "dial", true)
		rules.Act("AddRulePart", "ports", ports)
		rules.Act("SetRuleNote", note)
		rules.Await("the whole rule", func(page Snapshot) bool {
			return page.Bool("editor.can_keep") && len(page.List("editor.from")) == 1 && len(page.List("editor.to")) == 1 &&
				len(page.List("editor.ports")) == 1 && page.Text("editor.note") == note
		})
		rules.Act("KeepRule")
		rules.Await("the rule in the draft", func(page Snapshot) bool { return page.at("editor") == nil && page.Number("draft.edit_count") == 1 })
		rules.Act("Review")
	})
}

// Asks whether from reaches port on to's device before anybody tries: allowed or denied.
func (self *App) CheckAccess(from *App, to *App, port int) (answer string) {
	self.t.Helper()
	rules := self.Open("TeamRules")
	defer rules.Close()
	asker, host := "", ""
	rules.Await("who and what can be asked about", func(page Snapshot) bool {
		asker, host = page.Row("check.askers", "email", from.Address).Text("key"), page.Row("check.hosts", "email", to.Address).Text("key")
		return asker != "" && host != ""
	})
	rules.Act("SetAsker", asker)
	rules.Act("SetHost", host)
	rules.Act("SetProtocol", "tcp")
	rules.Act("SetPort", port)
	rules.Await("that it can be asked", func(page Snapshot) bool { return page.Bool("check.can_check") })
	rules.Act("Check")
	return rules.Await("the answer", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("check.state_id"))
	}).Text("check.answer_id")
}
