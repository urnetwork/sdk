//go:build sidecar_alone

package alone

// change_plan_test.go -- another monthly compute plan from the next renewal: the app's page of it, and the App Store's own
// page of a person's subscriptions.

import (
	"net/url"
	"strings"
	"testing"
)

// The page of the monthly plan's change, once it was read.
func (self *plans) OpenChange() Snapshot {
	self.app.t.Helper()
	self.page.Act("OpenChange")
	return self.Await("the monthly plan's change", func(page Snapshot) bool {
		return page.Bool("change.open") && page.Bool("change.shows") && page.Text("change.state") != ""
	})
}

// The person asks for plan from the next renewal, reads the question, which has to be line, and says yes. The question names
// both plans, the new one's price and the day on which the paid month ends. Google Play's sheet comes after the yes, and takes
// the change without a charge.
func (self *plans) ChangeAtRenewal(plan string, line string, cents int) Snapshot {
	self.app.t.Helper()
	before := self.Await("the plan in force", func(page Snapshot) bool { return page.Text("change.state") != "" })
	self.page.Act("AskChange", plan)
	asked := self.Await("the question", func(page Snapshot) bool { return page.Text("change.ask.revision") != "" })
	if asked.Text("change.ask.line_id") != line || asked.Text("change.ask.to.plan") != plan || asked.Text("change.ask.from.plan") != before.Text("change.plan.plan") ||
		asked.Number("change.ask.to.month_nano_usd") != float64(int64(cents)*usd/100) || asked.Number("change.ask.start_millis") != before.Number("change.end_millis") {
		self.app.t.Errorf("%s asks something else than %s from the renewal: %s", self.app.Name, plan, asked)
	}
	self.page.Act("SendChange", asked.Text("change.ask.revision"))
	inStore := self.sellsInStore()
	if inStore {
		self.changeInGooglePlay(before.Text("change.plan.plan"), plan)
	}
	answered := self.Await("the change's answer", func(page Snapshot) bool {
		state := page.Text("change.ask.state")
		// the store has it a moment before our service does
		return state == "done" || state == "failed" || state == "unknown" && !inStore
	})
	if answered.Text("change.ask.state") != "done" {
		self.app.t.Fatalf("%s doesn't change the monthly plan: %s", self.app.Name, answered)
	}
	return answered
}

// Google Play's sheet for plan, in the place of current, the plan in force: its account names that one until the renewal, also
// while another waits. current itself takes a change back and leaves the paid month as it is.
func (self *plans) changeInGooglePlay(current string, plan string) {
	self.app.t.Helper()
	opens := Snapshot(nil)
	end := self.page.Await("Google Play's sheet", func(page Snapshot) bool {
		opens = self.serve(page)
		return opens != nil || page.Text("change.ask.state") == "failed"
	})
	if opens == nil {
		self.app.t.Fatalf("%s doesn't open Google Play's sheet for a change: %s", self.app.Name, end)
	}
	order := &computeOrder{productId: opens.Text("product_id"), account: opens.Text("account_id"), handoffId: opens.Number("handoff_id"),
		replaces: opens.Text("replace_product_id"), replaceMode: opens.Text("replace_mode")}
	mode := map[bool]string{true: "keep_date", false: "at_renewal"}[plan == current]
	if opens.Text("kind") != "buy_in_store" || order.productId != "compute."+plan+".monthly" || order.account != self.app.NetworkId || order.replaces != "compute."+current+".monthly" || order.replaceMode != mode {
		self.app.t.Fatalf("%s asks Google Play for something else than %s from the renewal: %s", self.app.Name, plan, opens)
	}
	self.Pay(order)
}

// The page says that current is in force and next, "" for none, starts at the renewal.
func (self *plans) AwaitNext(current string, next string) Snapshot {
	self.app.t.Helper()
	state := "renews"
	if next != "" {
		state = "waits"
	}
	return self.AwaitRefreshed("the plan "+current+", then "+next, func(page Snapshot) bool {
		return page.Text("change.plan.plan") == current && page.Text("change.state") == state && page.Text("change.next.plan") == next
	})
}

// What the App Store's build says of the change: that it is made in the person's Apple subscriptions, which it opens. The
// person chooses plan there.
func (self *plans) ChooseInAppleSubscriptions(payment string, plan string) {
	self.app.t.Helper()
	shown := self.Await("where the plan is changed", func(page Snapshot) bool { return page.Text("change.where_id") != "" })
	if shown.Text("change.where_id") != "app_store" || shown.Text("change.manage_market") != "app_store" {
		self.app.t.Fatalf("%s doesn't send the person to their Apple subscriptions: %s", self.app.Name, shown)
	}
	for _, row := range shown.List("change.rows") {
		if row.Text("at_renewal_id") != "" {
			self.app.t.Errorf("%s changes a plan at the renewal that only the App Store can: %s", self.app.Name, row)
		}
	}
	self.page.Act("ManageRenewal", shown.Text("change.manage_market"))
	opens := Snapshot(nil)
	self.page.Await("the person's Apple subscriptions", func(page Snapshot) bool {
		opens = self.serve(page)
		return opens != nil
	})
	if opens.Text("kind") != "open_url" || !strings.HasPrefix(opens.Text("url"), "https://apps.apple.com/") {
		self.app.t.Fatalf("%s opens something else than the person's Apple subscriptions: %s", self.app.Name, opens)
	}
	self.page.Act("HandoffDone", opens.Number("handoff_id"), "open_url", "done")
	self.app.world.ask(self.app.t, "/buy/apple-plan", url.Values{"payment": {payment}, "product": {"compute." + plan + ".monthly"}})
}

// ur asks about the change with all of question in it, the person says yes, and it answers with done.
func (self *App) urChangesPlan(t *testing.T, question []string, done string, args ...string) {
	t.Helper()
	shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, append([]string{"compute", "plan"}, args...)...)
	for _, words := range append(question, done) {
		if !strings.Contains(shown, words) {
			t.Errorf("ur doesn't say %q of a change of the monthly plan: %s", words, shown)
		}
	}
	if checkoutPattern.MatchString(shown) {
		t.Errorf("ur opens a payment page for a change that charges nothing: %s", shown)
	}
}
