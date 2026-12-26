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

// The person burns the category (B5).
func (self *App) Burn(label string, address string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, "burner", "burn", address)
		return
	}
	page := self.openCategory(label)
	defer page.Close()
	self.approving(page, "alias_delete", address, func() { page.Act("Burn", label) }, func(page Snapshot) string {
		if page.Text("state") == "burned" {
			return "done"
		}
		return taskAt(page, "task")
	})
}
