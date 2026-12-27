//go:build sidecar_alone

package alone

// money_test.go -- what a person pays for: UR Pro, a month of compute, credits. The app opens the card company's page or the
// store's sheet, the person pays there, and the company tells our server, at once or late, and always twice. The payment is
// the world's (server alone_world_money_test.go); which page is opened, what is reported and what is then shown is the app's.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// What the card company took for a network, in cents.
type charged struct {
	Count    int `json:"count"`
	Cents    int `json:"cents"`
	Refunded int `json:"refunded"`
}

func (self *App) Charged() (taken charged) {
	self.t.Helper()
	if err := json.Unmarshal([]byte(self.world.ask(self.t, "/buy/charged", url.Values{"network_id": {self.NetworkId}})), &taken); err != nil {
		self.t.Fatal(err)
	}
	return taken
}

// How many payment pages the card company was asked for, by everybody.
func (self *App) pagesAsked() string {
	self.t.Helper()
	return self.world.ask(self.t, "/buy/pages", url.Values{})
}

// The person pays on the page that the app opened. late: the company's word to our server comes with companyTells.
func (self *App) PayPage(page string, late bool) (payment string) {
	self.t.Helper()
	values := url.Values{"page": {page}}
	if late {
		values.Set("late", "yes")
	}
	return self.world.ask(self.t, "/buy/page", values)
}

// The person's bank refuses their card on the page, which stays open.
func (self *App) PayPageWithRefusedCard(page string) {
	self.t.Helper()
	self.world.ask(self.t, "/buy/page-declined", url.Values{"page": {page}})
}

func (self *App) companyTells(payment string) {
	self.t.Helper()
	self.world.ask(self.t, "/buy/notice", url.Values{"payment": {payment}})
}

// The company gives the money back.
func (self *App) Refund(payment string) {
	self.t.Helper()
	self.world.ask(self.t, "/buy/refund", url.Values{"payment": {payment}})
}

// The paid month is over, and the company takes the next one's payment.
func (self *App) Renew(payment string) {
	self.t.Helper()
	self.world.ask(self.t, "/buy/renew", url.Values{"payment": {payment}})
}

// What the App Store gives the app of a purchase.
type storePurchase struct {
	Id        string `json:"id"`
	ProductId string `json:"product_id"`
	Account   string `json:"account"`
	Signed    string `json:"signed"`
}

// The person confirms in the App Store's sheet, with the store account payer. account is the network that the app names.
func (self *App) PayInAppStore(payer string, productId string, account string, late bool) *storePurchase {
	self.t.Helper()
	values := url.Values{"payer": {payer}, "product": {productId}, "account": {account}, "price": {"9990"}}
	if late {
		values.Set("late", "yes")
	}
	purchase := &storePurchase{}
	if err := json.Unmarshal([]byte(self.world.ask(self.t, "/buy/apple", values)), purchase); err != nil {
		self.t.Fatal(err)
	}
	return purchase
}

// The transaction as the store hands it over at each start of an app, until one finishes it, nil after that.
func (self *App) unfinished(id string) *storePurchase {
	self.t.Helper()
	held := self.world.ask(self.t, "/buy/unfinished", url.Values{"payment": {id}})
	if held == "" {
		return nil
	}
	purchase := &storePurchase{}
	if err := json.Unmarshal([]byte(held), purchase); err != nil {
		self.t.Fatal(err)
	}
	return purchase
}

func (self *App) isUnfinished(id string) bool {
	self.t.Helper()
	return self.unfinished(id) != nil
}

func (self *App) finishInAppStore(id string) {
	self.t.Helper()
	self.world.ask(self.t, "/buy/finish", url.Values{"payment": {id}})
}

// Our team stops all that credit can be spent on, private models and cloud computers, and starts it again as the journey
// ends: our rule is to sell no credit that nothing can be bought with, and no compute plan without its cloud computer.
func (self *App) StopSales() {
	self.t.Helper()
	self.t.Cleanup(self.StartSales)
	self.world.ask(self.t, "/provider", url.Values{"on": {"no"}})
	self.world.ask(self.t, "/provider", url.Values{"on": {"no"}, "of": {"computers"}})
}

// Private models alone: credit has something to pay for.
func (self *App) StartCredit() {
	self.t.Helper()
	self.world.ask(self.t, "/provider", url.Values{"on": {"yes"}})
}

func (self *App) StartSales() {
	self.t.Helper()
	self.StartCredit()
	self.world.ask(self.t, "/provider", url.Values{"on": {"yes"}, "of": {"computers"}})
}

// Others in the network spend this much of its balance.
func (self *App) othersSpend(nanoUsd int64) {
	self.t.Helper()
	self.world.ask(self.t, "/spend", url.Values{"network_id": {self.NetworkId}, "nano_usd": {fmt.Sprint(nanoUsd)}})
}

// UR Pro.

// What an app opened to sell Pro (app/buy.go).
type proPurchase struct {
	Page           string `json:"page"`
	SessionId      string `json:"session_id"`
	SubscriptionId string `json:"subscription_id"`
	ProductId      string `json:"product_id"`
	Refusal        string `json:"refusal"`
	// what the App Store signed
	Signed string `json:"signed"`
}

// What the company knows the payment by.
func (self *proPurchase) id() string {
	if self.SubscriptionId != "" {
		return self.SubscriptionId
	}
	return self.SessionId
}

// The person presses the month of Pro. A refused purchase opens nothing.
func (self *App) OpenPro() *proPurchase {
	self.t.Helper()
	purchase := &proPurchase{}
	switch self.Name {
	case "ur":
		// ur account has no plan to buy, and names no page of ours for it (sidecar cli/cmd_account.go)
		self.t.Fatalf("ur sells no Pro and says nowhere how to get it: %s", self.Ur("account", "--help"))
	case "browser":
		// ur.io/react src/auth/api.js: createCheckoutSession
		opened := struct {
			CheckoutUrl string `json:"checkout_url"`
			SessionId   string `json:"session_id"`
			Error       *struct {
				Code string `json:"code"`
			} `json:"error"`
		}{}
		self.site("/stripe/create-checkout-session", self.siteSignIn(), map[string]any{"item_id": "pro_monthly"}, &opened)
		purchase.Page, purchase.SessionId = opened.CheckoutUrl, opened.SessionId
		if opened.Error != nil {
			purchase.Refusal = opened.Error.Code
		}
	default:
		if err := json.Unmarshal(self.must(&request{Op: "buy_pro"}), purchase); err != nil {
			self.t.Fatal(err)
		}
	}
	if purchase.Refusal == "" && purchase.ProductId == "" && (!strings.HasPrefix(purchase.Page, "https://") || purchase.id() == "") {
		self.t.Fatalf("%s opens no payment page for Pro: %+v", self.Name, purchase)
	}
	return purchase
}

// The page or the store said that it is paid: the app reports it and gets our server's word.
func (self *App) ReportPro(purchase *proPurchase) (status string) {
	self.t.Helper()
	if self.Name == "browser" {
		// ur.io/react src/auth/api.js: verifyStripeCheckout
		answer := struct {
			Status string `json:"status"`
		}{}
		self.site("/subscription/verify-stripe-checkout", self.siteSignIn(), map[string]any{"session_id": purchase.SessionId}, &answer)
		return answer.Status
	}
	if err := json.Unmarshal(self.must(&request{Op: "report_purchase", Args: []any{purchase}}), &status); err != nil {
		self.t.Fatal(err)
	}
	return status
}

// The plan as the app shows it, once it is as is says: {plan, pro, store, end_time, renews}.
func (self *App) AwaitPlan(what string, is func(plan Snapshot) bool) Snapshot {
	self.t.Helper()
	if self.Name != "browser" {
		return self.await("the plan: "+what, &request{Op: "plan"}, is)
	}
	// ur.io/react src/auth/api.js: /subscription/balance and /subscription/details
	credential, plan := self.siteSignIn(), Snapshot{}
	for end := time.Now().Add(waitTimeout); time.Now().Before(end); time.Sleep(2 * time.Second) {
		balance, details := Snapshot{}, Snapshot{}
		self.siteCall(http.MethodGet, "/subscription/balance", credential, nil, &balance)
		self.siteCall(http.MethodGet, "/subscription/details", credential, nil, &details)
		plan = Snapshot{"plan": "free", "pro": false, "store": balance.Text("current_subscription.store")}
		if balance.Text("current_subscription.plan") != "" {
			plan["plan"], plan["pro"] = "pro", true
		}
		if paid := details.List("subscriptions"); len(paid) != 0 {
			plan["end_time"], plan["renews"] = paid[0].Text("end_time"), paid[0].Bool("auto_renew")
		}
		if is(plan) {
			return plan
		}
	}
	self.t.Fatalf("%s waited for %s in the plan, still at %s", self.Name, what, plan)
	return nil
}

// The person ends the renewal: on ur.io itself, elsewhere on the card company's page that the app opens.
func (self *App) CancelPro(purchase *proPurchase) {
	self.t.Helper()
	if self.Name == "browser" {
		// ur.io/react src/auth/api.js: cancelSubscription
		answer := Snapshot{}
		self.site("/subscription/cancel", self.siteSignIn(), map[string]any{"store": "stripe"}, &answer)
		if answer.at("error") != nil {
			self.t.Fatalf("ur.io doesn't end the renewal: %s", answer)
		}
		return
	}
	page := ""
	if err := json.Unmarshal(self.must(&request{Op: "manage_plan"}), &page); err != nil {
		self.t.Fatal(err)
	}
	if !strings.HasPrefix(page, "https://") {
		self.t.Fatalf("%s opens no page where a renewal is ended: %q", self.Name, page)
	}
	self.world.ask(self.t, "/buy/cancel", url.Values{"payment": {purchase.id()}})
}

// The same for the compute plan that a network pays by card.
func (self *World) renewOnCard(t *testing.T, networkId string) {
	t.Helper()
	self.ask(t, "/buy/renew", url.Values{"network_id": {networkId}})
}

// Whether the card company will take the next month of Pro.
func (self *App) proRenews(payment string) bool {
	self.t.Helper()
	return self.world.ask(self.t, "/buy/renews", url.Values{"payment": {payment}}) == "yes"
}

// Compute.

// The sheet of an app where compute plans and credits are bought. ur has commands.
type plans struct {
	app  *App
	page *View
	// the App Store's account of the person
	payer string
}

func (self *App) OpenPlans() *plans {
	self.t.Helper()
	return &plans{app: self, page: self.Open("ComputePlans"), payer: self.Address}
}

// The App Store sells it, and not the card company's page.
func (self *plans) sellsInStore() bool { return self.app.Name == "ios" }

func (self *plans) Close() {
	self.app.t.Helper()
	self.page.Close()
}

// Does what the sheet asks of the app and only the platform can do, where it asks: the store's products, and what the server is
// done with (apple ComputeHandoffs.swift). The App Store's sheet and the payment page are the person's: opens answers them.
func (self *plans) serve(page Snapshot) (opens Snapshot) {
	self.app.t.Helper()
	for _, handoff := range page.List("handoffs") {
		kind, id := handoff.Text("kind"), handoff.Number("handoff_id")
		switch kind {
		case "read_store", "buy_in_store", "open_url", "finish", "acknowledge", "forget":
		default:
			continue
		}
		var taken bool
		if self.page.Read("TakeHandoff", &taken, id); !taken {
			continue
		}
		switch kind {
		case "read_store":
			for _, tier := range []string{"mini", "pro", "ultra"} {
				self.page.Act("StoreProduct", id, "compute."+tier+".monthly", "$9.99")
			}
			self.page.Act("HandoffDone", id, kind, "done")
		case "finish", "acknowledge", "forget":
			self.app.finishInAppStore(handoff.Text("proof_id"))
		default:
			opens = handoff
		}
	}
	return opens
}

// The sheet once is says so, with the store's part done on the way.
func (self *plans) Await(what string, is func(page Snapshot) bool) Snapshot {
	self.app.t.Helper()
	return self.page.Await(what, func(page Snapshot) bool {
		self.serve(page)
		return is(page)
	})
}

// The same after our service changed, which the sheet hears of when the person pulls on it.
func (self *plans) AwaitRefreshed(what string, is func(page Snapshot) bool) Snapshot {
	self.app.t.Helper()
	asked := time.Time{}
	return self.Await(what, func(page Snapshot) bool {
		if is(page) {
			return true
		}
		if 2*time.Second <= time.Since(asked) {
			asked = time.Now()
			self.page.Act("Refresh")
		}
		return false
	})
}

// The sheet with a plan (mini, pro, ultra) or, for "", credits in dollars chosen. It shows its button, whatever it says.
func (self *plans) Choose(plan string, credits int) Snapshot {
	self.app.t.Helper()
	sheet := "tiers"
	if plan == "" {
		sheet = "credits"
	}
	self.page.Act("Open", sheet, "")
	settled := func(page Snapshot) bool {
		return page.Text("read.state") == "content" && page.Text("sheet") != "" && page.Text("button.reason") != "loading" && page.Text("button.state") != "busy"
	}
	shown := self.Await("the sheet", settled)
	if plan == "" {
		if shown.Text("sheet") == "credits" {
			self.page.Act("SetCredits", credits)
		}
	} else {
		self.page.Act("Choose", plan)
	}
	return self.Await("its button", func(page Snapshot) bool {
		row := page.Row("plans", "plan", plan)
		return settled(page) && (plan == "" || row != nil && row.Bool("chosen"))
	})
}

// What a purchase of compute opened: a payment page, or the App Store's sheet for a product and an account.
type computeOrder struct {
	page, productId, account string
	handoffId                float64
}

// The person presses the button of shown.
func (self *plans) Press(shown Snapshot) *computeOrder {
	self.app.t.Helper()
	if act := shown.Text("button.act"); shown.Text("button.state") != "ready" || act != "buy_plan" && act != "buy_credits" {
		self.app.t.Fatalf("%s sells no compute: %s", self.app.Name, shown)
	}
	self.page.Act("Proceed", shown.Text("button.offer_id"))
	opens := Snapshot(nil)
	end := self.page.Await("the page or the store's sheet", func(page Snapshot) bool {
		opens = self.serve(page)
		return opens != nil || page.Text("purchase.error_id") != ""
	})
	if opens == nil {
		self.app.t.Fatalf("%s opens nothing to pay: %s", self.app.Name, end)
	}
	order := &computeOrder{handoffId: opens.Number("handoff_id")}
	if opens.Text("kind") == "open_url" {
		if order.page = opens.Text("url"); !strings.HasPrefix(order.page, "https://checkout.stripe.com/") {
			self.app.t.Fatalf("%s opens %q to pay", self.app.Name, order.page)
		}
		self.page.Act("HandoffDone", order.handoffId, "open_url", "done")
		return order
	}
	if order.productId, order.account = opens.Text("product_id"), opens.Text("account_id"); order.account != self.app.NetworkId {
		self.app.t.Fatalf("%s buys for %q, not for its own network %s", self.app.Name, order.account, self.app.NetworkId)
	}
	return order
}

// The person pays what was opened.
func (self *plans) Pay(order *computeOrder) (payment string) {
	self.app.t.Helper()
	if order.productId == "" {
		return self.app.PayPage(order.page, false)
	}
	purchase := self.app.PayInAppStore(self.payer, order.productId, order.account, false)
	self.report(purchase)
	self.page.Act("HandoffDone", order.handoffId, "buy_in_store", "done")
	return purchase.Id
}

// apple ComputeAppStore.swift: proof, and ComputePlansController.swift: report
func (self *plans) report(purchase *storePurchase) {
	self.app.t.Helper()
	proof, err := json.Marshal(map[string]string{"signed_transaction": purchase.Signed})
	if err != nil {
		self.app.t.Fatal(err)
	}
	self.page.Act("ReportPurchase", "app_store", purchase.Id, purchase.ProductId, string(proof))
}

// The sheet says that it is paid and what came.
func (self *plans) AwaitDone(what string) Snapshot {
	self.app.t.Helper()
	asked := time.Time{}
	end := self.Await(what, func(page Snapshot) bool {
		state := page.Text("purchase.state")
		if state == "browser" && 2*time.Second <= time.Since(asked) {
			// the person comes back from the page
			asked = time.Now()
			self.page.Act("Refresh")
		}
		return state == "done" || state == "failed" || state == "not_paid"
	})
	if end.Text("purchase.state") != "done" {
		self.app.t.Fatalf("%s doesn't take a paid purchase: %s", self.app.Name, end)
	}
	return end
}

// A number of the design's, of a question or of a chapter, which says nothing to the person.
var designNumberPattern = regexp.MustCompile(`§\d|\b[A-Z]{1,5}-[A-Z]*-?\d+\b`)

var lotPattern = regexp.MustCompile(`lot (\S+)  .* through stripe`)

var checkoutPattern = regexp.MustCompile(`https://checkout\.stripe\.com/\S+`)

// ur buys a plan or credits, up to the page that it prints and opens.
func (self *App) urBuys(plan string, credits int) (page string) {
	self.t.Helper()
	shown := ""
	if plan == "" {
		shown = self.Ur("compute", "buy", fmt.Sprint(credits))
	} else {
		shown = self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "compute", "plan", plan)
	}
	if page = checkoutPattern.FindString(shown); page == "" {
		self.t.Fatalf("ur opens nothing to pay: %s", shown)
	}
	return page
}

// The person buys a plan or credits in the app and pays. The app shows it paid.
func (self *App) BuyCompute(plan string, credits int) (payment string) {
	self.t.Helper()
	if self.ur != nil {
		payment = self.PayPage(self.urBuys(plan, credits), false)
		self.awaitUrPlan(plan)
		return payment
	}
	sheet := self.OpenPlans()
	defer sheet.Close()
	order := sheet.Press(sheet.Choose(plan, credits))
	payment = sheet.Pay(order)
	sheet.AwaitDone("the payment")
	return payment
}

// ur's plan is the one that was bought. Credits show in the balance alone.
func (self *App) awaitUrPlan(plan string) {
	self.t.Helper()
	if plan == "" {
		return
	}
	self.awaitUr("the plan "+plan, func() bool {
		shown := Snapshot{}
		if err := json.Unmarshal([]byte(self.Ur("compute", "plan", "--json")), &shown); err != nil {
			self.t.Fatal(err)
		}
		return shown.Text("period.tier") == plan
	})
}
