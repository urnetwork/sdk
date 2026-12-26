//go:build sidecar_alone

package alone

import (
	"slices"
	"strings"
	"testing"
)

// A category's list is left with one tap, its address changes, and at the end it is burned: mail to what is gone is refused, and
// mail to what is there comes (DESIGN-UI.md B13, B19, B5; gate.txt rows 8, 9 and 30).
func TestJourneyLeavesAListRotatesAndBurns(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		app.MakeAddress("dana")
		label, address := app.MakeCategory("shop.example")
		app.world.mailOnFor(t, app.NetworkId, 2)
		app.AllowReceiving()
		app.AwaitOnline()

		offer := &letter{From: "offers", To: address, Subject: "This week's offers", Text: "Ten percent off.", List: app.Name + "-offers"}
		app.world.deliver(t, offer)
		app.Unsubscribe(app.AwaitMail(offer.Subject))
		if left := app.world.left(t, offer.List); left != 1 {
			t.Fatalf("%s asked the list to stop %d times", app.Name, left)
		}

		renewed := app.Rotate(label, address)
		app.Restart()
		app.AwaitOnline()
		first := &letter{From: "orders", To: renewed, Subject: "Your order", Text: "It is on its way."}
		app.world.deliver(t, first)
		app.AwaitMail(first.Subject)
		app.world.awaitRefusal(t, &letter{From: "orders", To: address, Subject: "To the old address", Text: "Hello?"})

		app.Burn(label, renewed)
		if slices.Contains(app.addresses(), renewed) {
			t.Fatalf("%s still shows %s, which was burned", app.Name, renewed)
		}
		app.world.awaitRefusal(t, &letter{From: "orders", To: renewed, Subject: "After the end", Text: "Hello?"})
		app.requireNoMail("After the end")
	})
}

// A rule leaves lists that the person never opens, with the model of this device. An app with no model says so, sends nothing, and
// still says so after a restart (B29, MAIL-RULE-1's last lines).
func TestJourneyARuleWithNoModelLeavesNoList(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		address := app.MakeAddress("dana")
		app.AllowReceiving()
		for _, subject := range []string{"Monday's offers", "Tuesday's offers", "Wednesday's offers", "Thursday's offers"} {
			app.world.deliver(t, &letter{From: "offers", To: address, Subject: subject, Text: "Ten percent off.", List: app.Name + "-unopened"})
			app.AwaitMail(subject)
		}
		requireOff := func() {
			t.Helper()
			if app.ur != nil {
				shown, err := app.ur.enter(t.Context(), nil, "mail", "rule", "on")
				if err == nil || !strings.Contains(shown, "model") {
					t.Fatalf("ur mail rule on with no model: %v: %s", err, shown)
				}
				return
			}
			page := app.Open("MailRules")
			defer page.Close()
			shown := page.Await("why the rule can't be on", func(page Snapshot) bool {
				return len(page.List("rules")) == 1 && page.List("rules")[0].Text("not_here_id") != ""
			})
			rule := shown.List("rules")[0]
			if rule.Bool("on") || rule.Bool("can_turn_on") || rule.Text("not_here_id") != "no_model" {
				t.Fatalf("%s has no model, and its rule says %s", app.Name, shown)
			}
		}
		requireOff()
		app.Restart()
		app.AwaitOnline()
		requireOff()
		if left := app.world.left(t, app.Name+"-unopened"); left != 0 {
			t.Fatalf("%s left a list that no rule may leave", app.Name)
		}
	})
}

// The category's new address (B13). The old one takes no more mail.
func (self *App) Rotate(label string, address string) string {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, "burner", "rotate", address, "--stop-now")
		for _, word := range strings.Fields(shown) {
			if strings.HasSuffix(word, address[strings.Index(address, "@"):]) && word != address {
				return word
			}
		}
		self.t.Fatalf("ur burner rotate: %s", shown)
	}
	page := self.openCategory(label)
	defer page.Close()
	page.Act("OpenAddressRotation")
	page.Await("the new address' page", func(page Snapshot) bool { return page.Bool("address_rotation.can_rotate") })
	page.Act("SetStopNow", true)
	rotated := self.approving(page, "alias_create", "", func() { page.Act("RotateAddress", label) }, func(page Snapshot) string {
		return taskAt(page, "address_rotation.task")
	})
	if rotated.Text("address_rotation.previous_address") != address || rotated.Text("address_rotation.address") == "" {
		self.t.Fatalf("%s rotates to %s", self.Name, rotated)
	}
	return rotated.Text("address_rotation.address")
}

// The person burns the category (B5): their own tap, which the app asks once more itself, is the yes.
func (self *App) Burn(label string, address string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "burner", "burn", address)
		return
	}
	page := self.openCategory(label)
	defer page.Close()
	page.Act("Burn", label)
	page.Await("the end of the category", func(page Snapshot) bool { return page.Text("state") == "burned" })
}

// MAIL-RULE-1 with a model on this device: the person downloads one, reads which lists the rule would leave, says no and nothing
// is left, then keeps one of two lists and says yes. The rule leaves the other alone, also after a restart, until it is off.
func TestJourneyARuleLeavesTheListsNobodyOpens(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		address := app.MakeAddress("dana")
		app.AllowReceiving()
		list := func(name string) string { return app.Name + "-rule-" + name }
		for _, name := range []string{"offers", "news"} {
			for _, day := range []string{"Monday", "Tuesday", "Wednesday", "Thursday"} {
				message := &letter{From: name, To: address, Subject: "The " + name + " of " + day, Text: "Read more on our page.", List: list(name)}
				app.world.deliver(t, message)
				app.AwaitMail(message.Subject)
			}
		}
		app.DownloadModel()
		app.TurnOnRule("news", false)
		if left := app.world.left(t, list("offers")) + app.world.left(t, list("news")); left != 0 {
			t.Fatalf("%s left %d lists that its person only looked at", app.Name, left)
		}
		app.TurnOnRule("news", true)
		app.world.awaitLeft(t, list("offers"), 1)
		app.Restart()
		app.AwaitOnline()
		app.requireRule(true)
		app.TurnOffRule()
		app.requireRule(false)
		if left := app.world.left(t, list("news")); left != 0 || app.world.left(t, list("offers")) != 1 {
			t.Fatalf("%s left the list that its person keeps", app.Name)
		}
	})
}

// The smallest model that this device can run, downloaded from the page where models are picked (T4).
func (self *App) DownloadModel() {
	self.t.Helper()
	if self.ur != nil {
		name := ""
		for _, line := range strings.Split(self.Ur("models", "--local"), "\n") {
			if words := strings.Fields(line); name == "" && len(words) != 0 && strings.HasPrefix(words[0], "local-") {
				name = words[0]
			}
		}
		if name == "" {
			self.t.Fatalf("ur offers no model for this device: %s", self.Ur("models", "--local"))
		}
		self.Ur("models", "pull", name)
		return
	}
	picker := self.Open("ModelPicker", "choice", "", "", "", "")
	defer picker.Close()
	picker.Act("SetShowAll", true)
	page := picker.Await("the models of this device, or why there are none", func(page Snapshot) bool {
		return page.Text("read.state") == "content" && (page.Text("local_none_id") != "" ||
			slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool { return row.Bool("local") }))
	})
	key := ""
	for _, row := range page.List("rows") {
		if key == "" && row.Bool("local") && row.Text("on_device.state") != "" {
			key = row.Text("key")
		}
	}
	if key == "" {
		self.t.Fatalf("%s offers no model for this device: %s", self.Name, page)
	}
	picker.Act("Download", key)
	picker.Await("the model on this device", func(page Snapshot) bool {
		row := page.Row("rows", "key", key)
		return row != nil && row.Text("on_device.state") == "whole"
	})
}

// The rule's page: which lists it would leave today, the one called keep taken out, and the person's yes or no.
func (self *App) TurnOnRule(keep string, yes bool) {
	self.t.Helper()
	if self.ur != nil {
		answer := "n"
		if yes {
			answer = "y"
		}
		shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: answer}}, "mail", "rule", "on", "--keep="+keep+"@"+shopDomain)
		if !yes && !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur mail rule on, on a no: %s", shown)
		}
		return
	}
	page := self.Open("MailRules")
	defer page.Close()
	page.Await("a rule that can be on", func(page Snapshot) bool {
		rule := page.Row("rules", "id", "unopened_lists")
		return rule != nil && rule.Bool("can_turn_on")
	})
	page.Act("Preview", "unopened_lists")
	shown := page.Await("the lists it would leave", func(page Snapshot) bool {
		return page.Bool("preview.can_turn_on") && len(page.List("preview.rows")) == 2
	})
	for _, row := range shown.List("preview.rows") {
		if strings.HasPrefix(row.Text("address"), keep+"@") {
			page.Act("Leave", row.Text("key"), false)
		}
	}
	shown = page.Await("one list to leave", func(page Snapshot) bool {
		return page.Bool("preview.can_turn_on") && page.Number("preview.leave_count") == 1
	})
	if !yes {
		page.Act("CancelPreview")
		page.Await("the page as before", func(page Snapshot) bool { return page.at("preview") == nil })
		return
	}
	page.Act("TurnOn", "unopened_lists", int64(shown.Number("preview.version")))
	page.Await("the rule on", func(page Snapshot) bool {
		rule := page.Row("rules", "id", "unopened_lists")
		return rule != nil && rule.Bool("on") && !rule.Bool("working")
	})
}

func (self *App) TurnOffRule() {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y", optional: true}}, "mail", "rule", "off")
		return
	}
	page := self.Open("MailRules")
	defer page.Close()
	page.Await("the rule on", func(page Snapshot) bool {
		rule := page.Row("rules", "id", "unopened_lists")
		return rule != nil && rule.Bool("can_turn_off")
	})
	page.Act("TurnOff", "unopened_lists")
	page.Await("the rule off", func(page Snapshot) bool {
		rule := page.Row("rules", "id", "unopened_lists")
		return rule != nil && !rule.Bool("on") && !rule.Bool("working")
	})
}

func (self *App) requireRule(on bool) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("mail", "rule"); strings.Contains(shown, ": on") != on {
			self.t.Fatalf("ur mail rule: %s", shown)
		}
		return
	}
	page := self.Open("MailRules")
	defer page.Close()
	page.Await("the rule", func(page Snapshot) bool {
		rule := page.Row("rules", "id", "unopened_lists")
		return rule != nil && rule.Bool("on") == on
	})
}
