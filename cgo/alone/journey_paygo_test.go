//go:build sidecar_alone

package alone

// journey_paygo_test.go -- pay as you go (DESIGN-COMPUTE 48.9, owner decision 1478): credit that is added by itself when the
// balance runs low, and billed to the person's card once it comes to the amount that they set. Every app turns it on and off,
// but for the App Store's and Google Play's: those say how it stands and turn it off, and lead nobody to a payment elsewhere.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// The person sets it on our site. page is the card company's, where it comes on.
func (self *App) setPaygoAtSite(change map[string]any) (page string) {
	self.t.Helper()
	answer := struct {
		CheckoutUrl string `json:"checkout_url"`
	}{}
	self.site("/compute/paygo", self.siteSignIn(), change, &answer)
	return answer.CheckoutUrl
}

func (self *App) awaitPaygoAtSite(state string) {
	self.t.Helper()
	for end := time.Now().Add(waitTimeout); ; time.Sleep(2 * time.Second) {
		meter := self.paygoAtSite()
		if meter.Text("state") == state {
			return
		}
		if !time.Now().Before(end) {
			self.t.Fatalf("pay as you go isn't %s at our site: %s", state, meter)
		}
	}
}

// The person's limits, in dollars as they type them: credit is added below, the card is billed at, and no more than cap comes
// in a month. $5 is added at a time.
type paygoLimits struct{ below, billAt, cap string }

// What our site sends to turn it on with them.
func (self paygoLimits) change() map[string]any {
	nanoUsd := func(dollars string) json.Number { return json.Number(dollars + "000000000") }
	return map[string]any{"on": true, "threshold_nano_usd": nanoUsd(self.below), "bill_at_nano_usd": nanoUsd(self.billAt), "cap_nano_usd": nanoUsd(self.cap)}
}

func (self *App) requireBalance(nanoUsd int64) {
	self.t.Helper()
	bar := self.OpenBalance()
	defer bar.Close()
	bar.requireStays(nanoUsd)
}

// Pay as you go as the sheet shows it.
func paygoOf(page Snapshot) Snapshot {
	paygo, _ := page.at("paygo").(map[string]any)
	return paygo
}

// Pay as you go once it is read and is says so, with what it asks of the app done on the way.
func (self *plans) AwaitPaygo(what string, is func(paygo Snapshot) bool) Snapshot {
	self.app.t.Helper()
	return paygoOf(self.AwaitRefreshed(what, func(page Snapshot) bool {
		paygo := paygoOf(page)
		return paygo.Text("read.state") == "content" && !paygo.Bool("read.refreshing") && paygo.Text("state") != "" && is(paygo)
	}))
}

func (self *plans) OpenPaygo() Snapshot {
	self.app.t.Helper()
	self.page.Act("OpenPaygo")
	return self.AwaitPaygo("pay as you go", func(Snapshot) bool { return true })
}

// The person presses to turn it on or off, and the question is there.
func (self *plans) askPaygo(kind string) Snapshot {
	self.app.t.Helper()
	self.page.Act("AskPaygo", kind)
	return paygoOf(self.Await("the question to turn it "+kind, func(page Snapshot) bool { return paygoOf(page).Text("ask.kind") == kind }))
}

// The person turns it on with limits, up to the card company's page. finished waits until the app says that it is on.
func (self *App) openPaygoPage(limits paygoLimits) (page string, finished func()) {
	self.t.Helper()
	if self.ur != nil {
		opened := self.Terminal("compute", "paygo", "on", "--below="+limits.below, "--bill-at="+limits.billAt, "--cap="+limits.cap)
		for _, asked := range self.personSigningIn() {
			opened.Await(asked.prompt)
			opened.Enter(asked.answer)
		}
		opened.Await("Open the card company's page to set this up?")
		if shown := opened.all(); !strings.Contains(shown, "at most $"+limits.cap) || !strings.Contains(shown, "Your card is billed") {
			self.t.Errorf("ur asks for a yes without the limits: %s", shown)
		}
		opened.Type("y")
		opened.Await("Waiting for you to finish there.")
		return checkoutPattern.FindString(opened.all()), func() {
			self.t.Helper()
			opened.Await("Automatic credit is on: ")
			opened.AwaitEnd()
		}
	}
	if self.Name == "browser" {
		// our site's own page asks our server itself
		if off := self.paygoAtSite(); off.Text("state") != "off" || !off.Bool("may_manage") || !off.Bool("sales_open") {
			self.t.Fatalf("our site can't turn pay as you go on: %s", off)
		}
		return self.setPaygoAtSite(limits.change()), func() { self.awaitPaygoAtSite("on") }
	}
	sheet := self.OpenPlans()
	if off := sheet.OpenPaygo(); off.Text("state") != "off" || !off.Bool("can_turn_on") || off.Bool("can_turn_off") || !off.Bool("shows_terms") {
		self.t.Fatalf("%s can't turn pay as you go on: %s", self.Name, off)
	}
	sheet.askPaygo("on")
	// an amount that isn't taken, and why: nothing can be sent
	sheet.page.Act("SetPaygoLimit", "bill_at", "12")
	sheet.AwaitPaygo("that $12 isn't taken", func(paygo Snapshot) bool {
		return paygo.Text("ask.limit_id") == "bill_at" && paygo.Text("ask.limit_reason_id") == "step" && paygo.Text("ask.revision") == ""
	})
	for id, text := range map[string]string{"threshold": limits.below, "bill_at": limits.billAt, "cap": limits.cap} {
		sheet.page.Act("SetPaygoLimit", id, text)
	}
	asked := sheet.AwaitPaygo("the limits", func(paygo Snapshot) bool {
		return paygo.Text("ask.threshold_text") == limits.below && paygo.Text("ask.bill_at_text") == limits.billAt && paygo.Text("ask.cap_text") == limits.cap &&
			paygo.Text("ask.limit_id") == "" && paygo.Text("ask.revision") != ""
	})
	sheet.page.Act("SendPaygo", asked.Text("ask.revision"))
	opens := Snapshot(nil)
	end := sheet.page.Await("the card company's page", func(shown Snapshot) bool {
		opens = sheet.serve(shown)
		return opens != nil || paygoOf(shown).Text("ask.error_id") != ""
	})
	if opens == nil || opens.Text("kind") != "open_url" {
		self.t.Fatalf("%s opens no page to turn pay as you go on: %s", self.Name, end)
	}
	sheet.page.Act("HandoffDone", opens.Number("handoff_id"), "open_url", "done")
	return opens.Text("url"), func() {
		self.t.Helper()
		sheet.AwaitPaygo("that it is on", func(paygo Snapshot) bool { return paygo.Text("state") == "on" && paygo.Text("ask.state") == "done" })
		sheet.Close()
	}
}

// How pay as you go stands, and what it added this month.
func (self *App) paygo() (state string, addedNanoUsd float64) {
	self.t.Helper()
	if self.ur != nil {
		meter, shown := Snapshot{}, self.Ur("compute", "paygo", "--json")
		if err := json.Unmarshal([]byte(shown), &meter); err != nil {
			self.t.Fatalf("ur compute paygo: %v: %s", err, shown)
		}
		return meter.Text("state"), meter.Number("period_blocks_nano_usd")
	}
	if self.Name == "browser" {
		meter := self.paygoAtSite()
		return meter.Text("state"), meter.Number("period_blocks_nano_usd")
	}
	sheet := self.OpenPlans()
	defer sheet.Close()
	shown := sheet.OpenPaygo()
	return shown.Text("state"), shown.Number("added_nano_usd")
}

func (self *App) turnPaygoOff() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAsPerson([]typed{urYes}, "compute", "paygo", "off"); !strings.Contains(shown, "Automatic credit is off. Nothing more is added") {
			self.t.Errorf("ur doesn't say that pay as you go is off: %s", shown)
		}
		return
	}
	if self.Name == "browser" {
		self.setPaygoAtSite(map[string]any{"on": false})
		self.awaitPaygoAtSite("off")
		return
	}
	sheet := self.OpenPlans()
	defer sheet.Close()
	if on := sheet.OpenPaygo(); on.Text("state") != "on" || !on.Bool("can_turn_off") {
		self.t.Fatalf("%s can't turn pay as you go off: %s", self.Name, on)
	}
	sheet.page.Act("SendPaygo", sheet.askPaygo("off").Text("ask.revision"))
	sheet.AwaitPaygo("that it is off", func(paygo Snapshot) bool { return paygo.Text("state") == "off" && paygo.Text("ask.state") == "done" })
}

// A store's app has no button and no page to turn it on, and names no other place for it. Presses that such a button would
// make open nothing either.
func (self *plans) requireNoWayToPaygo(shown Snapshot) {
	self.app.t.Helper()
	require := func(shown Snapshot) {
		self.app.t.Helper()
		if shown.Bool("can_turn_on") || shown.Text("web_id") != "" || shown.Bool("can_open_billing") || shown.Bool("shows_terms") || shown.Bool("shows_off") || shown.Text("ask.kind") == "on" {
			self.app.t.Errorf("%s's store app leads to a payment outside the store: %s", self.app.Name, shown)
		}
	}
	require(shown)
	asked := self.app.pagesAsked()
	self.page.Act("AskPaygo", "on")
	self.page.Act("OpenPaygoWeb")
	self.page.Act("OpenBilling")
	time.Sleep(time.Second)
	after := self.page.Await("the sheet still", func(Snapshot) bool { return true })
	require(paygoOf(after))
	for _, handoff := range after.List("handoffs") {
		if kind := handoff.Text("kind"); kind == "open_url" || kind == accountSignInKind || kind == "buy_in_store" {
			self.app.t.Errorf("%s's store app goes on to a payment: %s", self.app.Name, handoff)
		}
	}
	if self.app.pagesAsked() != asked {
		self.app.t.Errorf("%s's store app asks for a page to pay", self.app.Name)
	}
}

// The whole of it in a store's app: it can't be turned on there, and what the person turned on elsewhere is told and turned off.
func (self *App) walkPaygoInStore(limits paygoLimits) {
	self.t.Helper()
	sheet := self.OpenPlans()
	sheet.requireNoWayToPaygo(sheet.OpenPaygo())
	sheet.Close()
	// in their browser, signed in on our site
	self.PayPage(self.setPaygoAtSite(limits.change()), false)
	self.awaitPaygoAtSite("on")
	sheet = self.OpenPlans()
	on := sheet.OpenPaygo()
	if on.Text("state") != "on" || !on.Bool("can_turn_off") {
		self.t.Errorf("%s's store app can't turn off what is on: %s", self.Name, on)
	}
	sheet.requireNoWayToPaygo(on)
	sheet.Close()
	self.turnPaygoOff()
	if self.lookAtBalance() {
		self.t.Errorf("credit is added after %s's store app turned it off", self.Name)
	}
}

func TestJourneyTurnsPayAsYouGoOnAndOff(t *testing.T) {
	// Alone on its server: it counts the pages that the card company was asked for by anybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		if app.sellsInStore() {
			app.walkPaygoInStore(paygoLimits{below: "5", billAt: "10", cap: "20"})
			app.requireBalance(0)
			app.requireCharged(0, 0)
			return
		}

		// nothing is on before the person finished on the page, and turning it on takes no money
		page, finished := app.openPaygoPage(paygoLimits{below: "5", billAt: "10", cap: "20"})
		app.PayPageWithRefusedCard(page)
		if app.lookAtBalance() {
			t.Errorf("credit is added for %s before it is turned on", app.Name)
		}
		app.requireBalance(0)
		app.PayPage(page, false)
		finished()
		app.requireCharged(0, 0)

		// $5 at a time while the balance is below $5, and the card is billed at $10
		add := func() {
			t.Helper()
			if !app.lookAtBalance() {
				t.Fatalf("no credit is added for %s", app.Name)
			}
			app.requireBalance(5 * usd)
			if app.lookAtBalance() {
				t.Errorf("credit is added for %s while there is enough", app.Name)
			}
		}
		add()
		app.requireCharged(0, 0)
		app.othersSpend(5 * usd)
		add()
		app.billPaygo()
		app.requireCharged(1, 1000)
		app.othersSpend(5 * usd)
		// once our server heard that the bill is paid
		for end := time.Now().Add(waitTimeout); !app.lookAtBalance(); time.Sleep(time.Second) {
			if !time.Now().Before(end) {
				t.Fatalf("no credit is added for %s after the first bill was paid", app.Name)
			}
		}
		app.requireBalance(5 * usd)

		// it stays on through a restart, until the person turns it off. $5 more would be within their month
		app.Restart()
		app.AwaitOnline()
		if state, added := app.paygo(); state != "on" || added != float64(15*usd) {
			t.Errorf("%s says %q with %v added after a restart", app.Name, state, added)
		}
		app.turnPaygoOff()
		app.othersSpend(5 * usd)
		if app.lookAtBalance() {
			t.Errorf("credit is added after %s turned it off", app.Name)
		}
		app.requireBalance(0)
		app.requireCharged(1, 1000)

		// the same app as its store has it
		if app.Name == "android" || app.Name == "mac" {
			app.AsTestBuild()
			app.AwaitOnline()
			app.walkPaygoInStore(paygoLimits{below: "5", billAt: "10", cap: "25"})
			app.requireBalance(0)
			app.requireCharged(1, 1000)
		}
	})
}

// A store's app sells the plans in its store and nothing else: no credits, no sign-in to the account for a payment, and no
// page where one pays outside of the store. The person closes the store's sheet, so nothing is bought.
func (self *App) requireOnlyStoreSells() {
	self.t.Helper()
	asked := self.pagesAsked()
	sheet := self.OpenPlans()
	defer sheet.Close()
	if shown := sheet.Choose("", 10); shown.Text("sheet") == "credits" || shown.Text("button.act") == "buy_credits" {
		self.t.Errorf("%s's store app offers credits, which its store doesn't sell: %s", self.Name, shown)
	}
	offer := sheet.Choose("mini", 0)
	if offer.Bool("button.account_sign_in_first") {
		self.t.Errorf("%s's store app asks for a sign-in that its store's plan doesn't need: %s", self.Name, offer)
	}
	order := sheet.Press(offer)
	if order.page != "" || order.productId != "compute.mini.monthly" {
		self.t.Fatalf("%s's store app opens %q to pay, and %q in its store", self.Name, order.page, order.productId)
	}
	sheet.page.Act("HandoffDone", order.handoffId, "buy_in_store", "cancelled")
	sheet.Await("that nothing was paid", func(page Snapshot) bool { return page.Text("purchase.state") == "not_paid" })
	if self.pagesAsked() != asked {
		self.t.Errorf("%s's store app asks for a page to pay", self.Name)
	}
}

// A store's test build, whose store takes no real money, says that it can't sell the plans. It offers no credits either, no
// sign-in to the account for a payment, and no page where one pays outside of the store.
func (self *App) requireTestBuildSellsNothing() {
	self.t.Helper()
	asked := self.pagesAsked()
	sheet := self.OpenPlans()
	defer sheet.Close()
	for _, wanted := range []string{"", "mini", "ultra"} {
		shown := sheet.Choose(wanted, 10)
		if shown.Text("sheet") != "tiers" || shown.Text("button.state") != "off" ||
			wanted != "" && shown.Text("button.reason") != "beta_build" || shown.Bool("button.account_sign_in_first") {
			self.t.Errorf("%s's test build offers %q: %s", self.Name, wanted, shown)
		}
		sheet.page.Act("Proceed", shown.Text("button.offer_id"))
	}
	time.Sleep(time.Second)
	if after := sheet.page.Await("the sheet still", func(Snapshot) bool { return true }); after.Text("purchase.state") != "" ||
		slices.ContainsFunc(after.List("handoffs"), func(handoff Snapshot) bool { return handoff.Text("kind") != "read_store" }) {
		self.t.Errorf("%s's test build begins a purchase: %s", self.Name, after)
	}
	if self.pagesAsked() != asked {
		self.t.Errorf("%s's test build asks for a page to pay", self.Name)
	}
}

// On a network that keeps its files on its own devices our server can't tell a person's device from an agent's, so only the
// person's own sign-in to the account buys there. Windows' and Linux's app and ur keep none after a restart: they ask for it
// first and say why, and without it nothing is bought. The others still have it, and an App Store's plan needs none.
func TestJourneySignsInToTheAccountBeforeAPayment(t *testing.T) {
	// Alone on its server: it counts the pages that the card company was asked for by anybody.
	const why = "the server can't tell whose device this is. Sign in to buy: only you can, never an agent."
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.SetUp()
		app.AwaitOnline()
		app.Restart()
		app.AwaitOnline()
		asked := app.pagesAsked()
		requireNothingBought := func() {
			t.Helper()
			if app.pagesAsked() != asked {
				t.Errorf("%s opened a page to pay without the person's sign-in", app.Name)
			}
			app.requireCharged(0, 0)
		}

		if app.ur != nil {
			// asked for the password, the person leaves
			left, err := app.ur.enter(t.Context(), app.personSigningIn()[:1], "compute", "buy", "10")
			if err == nil || !strings.Contains(left, why) || checkoutPattern.MatchString(left) {
				t.Errorf("ur sells without the person's sign-in, or doesn't say why it asks (%v): %s", err, left)
			}
			requireNothingBought()
			page := checkoutPattern.FindString(app.UrAsPerson(nil, "compute", "buy", "10"))
			if page == "" {
				t.Fatal("ur opens nothing to pay after the sign-in")
			}
			app.PayPage(page, false)
			app.requireBalance(10 * usd)
			app.requireCharged(1, 1000)
			return
		}

		if app.sellsInStore() {
			app.requireOnlyStoreSells()
			sheet := app.OpenPlans()
			defer sheet.Close()
			sheet.Pay(sheet.Press(sheet.Choose("mini", 0)))
			sheet.AwaitDone("that the plan is paid")
			app.requireBalance(planMonths("mini"))
			// by the store, and not by card
			app.requireCharged(0, 0)
			return
		}
		sheet := app.OpenPlans()
		offer, asks := sheet.Choose("", 10), app.Name == "windows" || app.Name == "linux"
		if offer.Bool("button.account_sign_in_first") != asks {
			t.Errorf("%s says beside the button that a sign-in comes first: %t, not %t: %s", app.Name, !asks, asks, offer)
		}
		if asks {
			// the person closes the sign-in
			person := app.Person
			app.Person = func(ask Ask) bool { return ask.Kind != accountSignInKind && person(ask) }
			sheet.page.Act("Proceed", offer.Text("button.offer_id"))
			sheet.Await("that nothing was paid", func(page Snapshot) bool { return page.Text("purchase.state") == "not_paid" })
			requireNothingBought()
			app.Person = person
			offer = sheet.Choose("", 10)
		}
		sheet.Pay(sheet.Press(offer))
		sheet.AwaitDone("that the credits are paid")
		app.requireBalance(10 * usd)
		app.requireCharged(1, 1000)
		sheet.Close()

		// the same app as its store gives it to people who test it
		if app.Name == "android" || app.Name == "mac" {
			app.AsTestBuild()
			app.AwaitOnline()
			app.requireTestBuildSellsNothing()
			app.requireCharged(1, 1000)
		}
	})
}
