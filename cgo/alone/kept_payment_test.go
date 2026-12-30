//go:build sidecar_alone

package alone

// kept_payment_test.go -- what an app shows of a payment that was under way when it ended.

import (
	"net/url"
)

// The app ends with no word while the payment page is in front of it, and is started again. A browser writes what a page has
// stored to the disk in its own time, some seconds later, and stays when a tab ends: its person closes and opens it.
func (self *App) endsWhilePaying() {
	self.t.Helper()
	if self.Name == "browser" {
		self.Restart()
		return
	}
	self.Crash()
}

// When no Sidecar is set up yet, for requireStillBuying.
const beforeSetUp = "before the set-up"

// The plan sheet, opened anew, tells of order, which nobody paid yet, and sells nothing beside it. A payment page opens again
// as the same page. Of the store's sheet nobody knows whether it took money, and the app says that.
func (self *App) requireStillBuying(when string, order *computeOrder) {
	self.t.Helper()
	sheet := self.OpenPlans()
	defer sheet.Close()
	sheet.page.Act("Open", "tiers", "")
	// windows and linux hold no sign-in to the account since they started again, and until Sidecar is set up they read no plans
	// without one. The payment shows all the same
	reads := func(page Snapshot) bool {
		return page.Text("read.state") == "content" ||
			when == beforeSetUp && (self.Name == "windows" || self.Name == "linux") && page.Text("read.error_id") == "sign_in_again"
	}
	shown := sheet.Await("the purchase from before "+when, func(page Snapshot) bool {
		return reads(page) && page.Text("purchase.state") != "" && page.Text("button.state") != "busy"
	})
	if act := shown.Text("button.act"); act == "buy_plan" || act == "buy_credits" {
		self.t.Errorf("%s: %s sells beside a payment that is under way: %s", when, self.Name, shown)
	}
	if order.page == "" {
		if shown.Text("purchase.state") != "failed" || shown.Text("purchase.money_moved") != "unknown" {
			self.t.Errorf("%s: %s knows what the store did with an open sheet: %s", when, self.Name, shown)
		}
		return
	}
	if shown.Text("purchase.state") != "browser" || shown.Text("button.act") != "open_page" {
		self.t.Fatalf("%s: %s doesn't wait for the page that it opened: %s", when, self.Name, shown)
	}
	sheet.page.Act("Proceed", shown.Text("button.offer_id"))
	opens := Snapshot(nil)
	sheet.page.Await("the page once more", func(page Snapshot) bool {
		opens = sheet.serve(page)
		return opens != nil
	})
	if opens.Text("kind") != "open_url" || opens.Text("url") != order.page {
		self.t.Errorf("%s: %s opens %s, and %s was open already", when, self.Name, opens, order.page)
	}
	sheet.page.Act("HandoffDone", opens.Number("handoff_id"), "open_url", "done")
}

// The plan sheet, opened anew, tells of no purchase and sells plan, or has it.
func (self *App) requireNoPurchase(when string, plan string, has bool) {
	self.t.Helper()
	sheet := self.OpenPlans()
	defer sheet.Close()
	shown := sheet.Choose(plan, 0)
	if shown.Text("purchase.state") != "" || (shown.Text("current_plan") == plan) != has || (shown.Text("button.act") == "buy_plan" && shown.Text("button.state") == "ready") == has {
		self.t.Errorf("%s: %s shows %s", when, self.Name, shown)
	}
}

// The page on which a Team is bought, once it has the price or tells of a payment.
func (self *App) openTeamPlan() *View {
	self.t.Helper()
	page := self.Open("SidecarTeamPlan")
	if self.sellsInStore() {
		self.answerStore(page)
	}
	return page
}

// The person presses to buy, and the payment page or the store's sheet is open.
func (self *App) pressTeamPlan(page *View) (opens Snapshot) {
	self.t.Helper()
	offer := page.Await("the plan's price and button", func(page Snapshot) bool {
		return page.Text("read.state") == "content" && page.Text("button.state") == "ready" && page.Text("button.act") == "buy_plan"
	})
	page.Act("Proceed", offer.Text("button.offer_id"))
	if self.sellsInStore() {
		return self.takeHandoff(page, "buy_in_store")
	}
	return self.takeHandoff(page, "open_url")
}

// The person pays for what was opened before the app ended, and the page then open says so.
func (self *App) payTeamPlan(page *View, opens Snapshot) (paid Snapshot) {
	self.t.Helper()
	if !self.sellsInStore() {
		self.world.payTeam(self.t, self.NetworkId)
		page.Act("Refresh")
	} else {
		productId := opens.Text("product_id")
		bought := askWorld[*storePurchase](self.t, self.world, "/app-store/buy",
			url.Values{"product_id": {productId}, "account_id": {self.NetworkId}, "store": {self.store()}})
		// apple TeamPlanController.swift: at each start, what the store hands over again. android's app keeps Google Play's on the phone
		self.reportToPage(page, bought, map[string]string{"product_id": productId})
		done := map[string]string{"apple": "finish", "google": "acknowledge"}[self.store()]
		page.Act("HandoffDone", self.takeHandoff(page, done).Number("handoff_id"), done, "done")
	}
	return page.Await("that the Team is on", func(page Snapshot) bool { return page.Text("purchase.state_id") == "done" || page.Bool("plan_on") })
}
