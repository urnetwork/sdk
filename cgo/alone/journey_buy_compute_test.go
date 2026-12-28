//go:build sidecar_alone

package alone

// journey_buy_compute_test.go -- a person buys compute in the app that they have: a plan by the month, or credits. And what
// they see while nothing can be bought.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// Our rule is to sell no credit while nothing can be bought with it, and no compute plan while its cloud computer can't run
// (decision 1533). The app then says so in words, its button can't be pressed, and no company is asked for a page. Once
// there is something to buy, the same page sells it: credit first, and the plans by themselves later.
func TestJourneySeesThatNothingIsSold(t *testing.T) {
	// Alone on its server: our team stops the sales here, for everybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		app.StopSales()
		asked := app.pagesAsked()
		if app.ur != nil {
			shown := app.Ur("compute", "status")
			if !strings.Contains(shown, "closed: ") || strings.Contains(shown, "ur compute buy <usd>") {
				t.Errorf("ur offers what can't be bought: %s", shown)
			}
			for code, args := range map[string][]string{"sales_closed": {"compute", "buy", "10"}, "plans_closed": {"compute", "plan", "mini"}} {
				refused, err := app.ur.enter(t.Context(), nil, args...)
				if err == nil || !strings.Contains(refused, code) || checkoutPattern.MatchString(refused) {
					t.Errorf("ur %s while nothing is sold (%v): %s", strings.Join(args, " "), err, refused)
				}
				shown += refused
			}
			if number := designNumberPattern.FindString(shown); number != "" {
				t.Errorf("ur explains itself with %q, a number of our own papers: %s", number, shown)
			}
		} else {
			sheet := app.OpenPlans()
			defer sheet.Close()
			for _, wanted := range []string{"mini", "pro", "ultra", ""} {
				shown := sheet.Choose(wanted, 10)
				// each app's words for the reasons: a plan is "Not available yet", and "Credit isn't on sale right now"
				// (android and ur.io planWords, apple ComputePlanWords.swift, windows and linux PlanWords.cpp)
				reason := shown.Text("button.reason")
				// with no credit to sell, as in a store, the press on it leads to the plans
				closed := wanted == "" && (reason == "sales_closed" || reason == "no_credits") || (wanted != "" || shown.Text("sheet") == "tiers") && reason == "plans_closed"
				if shown.Bool("sales_open") || shown.Text("button.state") != "off" || !closed {
					t.Errorf("%s shows %q while nothing is sold: %s", app.Name, wanted, shown)
				}
				// a press on it anyway
				sheet.page.Act("Proceed", shown.Text("button.offer_id"))
				time.Sleep(time.Second)
				if after := sheet.page.Await("the sheet still", func(Snapshot) bool { return true }); after.Text("purchase.state") != "" || len(after.List("handoffs")) != 0 {
					t.Errorf("%s begins a purchase while nothing is sold: %s", app.Name, after)
				}
			}
		}
		if now := app.pagesAsked(); now != asked {
			t.Errorf("%s asked the card company for a page while nothing is sold", app.Name)
		}

		const notYet = "Compute plans aren't on sale right now"
		app.StartCredit()
		if app.ur != nil {
			app.awaitUr("that credit is on sale", func() bool { return strings.Contains(app.Ur("compute", "status"), "ur compute buy <usd>") })
			if shown := app.Ur("compute", "plan"); !strings.Contains(shown, notYet) {
				t.Errorf("ur doesn't say that no plan is sold yet: %s", shown)
			}
			app.StartSales()
			app.awaitUr("that the plans are on sale", func() bool { return !strings.Contains(app.Ur("compute", "plan"), notYet) })
			return
		}
		sheet := app.OpenPlans()
		defer sheet.Close()
		// a store sells plans alone (TestJourneyBuysCredits)
		if !app.sellsInStore() {
			// "Add credit" led to the plans while there was none: the person presses it again
			app.Until("offering credit", func() bool {
				sheet.page.Act("Refresh")
				shown := sheet.Choose("", 10)
				return shown.Text("sheet") == "credits" && shown.Text("button.act") == "buy_credits" && shown.Text("button.state") == "ready"
			})
		}
		if shown := sheet.Choose("mini", 0); shown.Text("button.state") != "off" || shown.Text("button.reason") != "plans_closed" {
			t.Errorf("%s sells a plan whose cloud computer can't run: %s", app.Name, shown)
		}
		app.StartSales()
		sheet.AwaitRefreshed("a plan to buy", func(page Snapshot) bool {
			return page.Text("button.act") == "buy_plan" && page.Text("button.state") == "ready"
		})
	})
}

// The smallest compute plan, with its price beside the button. Declined at the bank it is not there and can still be paid on
// the same page. Paid, its credits come once, though the company says it twice, and it can't be bought a second time.
func TestJourneyBuysAComputePlan(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		bar := app.OpenBalance()
		defer bar.Close()
		if app.ur != nil {
			if shown := app.Ur("compute", "plan"); !strings.Contains(shown, "$14.99 a month") {
				t.Errorf("ur doesn't say what a plan costs: %s", shown)
			}
			page := app.urBuys("mini", 0)
			app.PayPageWithRefusedCard(page)
			bar.requireStays(0)
			app.PayPage(page, false)
			app.awaitUrPlan("mini")
			bar.requireStays(planMonths("mini"))
			if again, err := app.ur.enter(t.Context(), app.urSells(urYes), "compute", "plan", "mini"); err == nil || checkoutPattern.MatchString(again) {
				t.Errorf("ur sells the plan that the network has: %s", again)
			}
			app.requireCharged(1, 1499)
			return
		}

		sheet := app.OpenPlans()
		defer sheet.Close()
		offer := sheet.Choose("mini", 0)
		if sheet.sellsInStore() {
			if offer.Text("button.store_price") != "$9.99" {
				t.Errorf("%s doesn't show the store's own price: %s", app.Name, offer)
			}
		} else if offer.Number("button.nano_usd") != 14_990_000_000 {
			t.Errorf("%s doesn't show what the plan costs: %s", app.Name, offer)
		}
		if mini := offer.Row("choices", "plan", "mini"); int64(mini.Number("compute_credits"))*usd+int64(offer.Number("enclave_month_nano_usd")) != planMonths("mini") {
			t.Errorf("%s doesn't show what a month of the plan brings: %s", app.Name, offer)
		}
		order := sheet.Press(offer)
		if order.page != "" {
			app.PayPageWithRefusedCard(order.page)
			sheet.page.Act("Refresh")
			time.Sleep(3 * time.Second)
			if waits := sheet.page.Await("the sheet still", func(Snapshot) bool { return true }); waits.Text("purchase.state") != "browser" || waits.Text("current_plan") == "mini" {
				t.Errorf("%s takes a refused card for a payment: %s", app.Name, waits)
			}
			bar.requireStays(0)
			app.requireCharged(0, 0)
		}
		payment := sheet.Pay(order)
		sheet.AwaitDone("that the plan is paid")
		bought := sheet.Choose("mini", 0)
		if bought.Text("current_plan") != "mini" || bought.Text("button.state") == "ready" {
			t.Errorf("%s sells the plan that the network has: %s", app.Name, bought)
		}
		bar.requireStays(planMonths("mini"))
		if order.page != "" {
			app.requireCharged(1, 1499)
		} else if app.isUnfinished(payment) {
			t.Errorf("%s left a credited purchase open in the store", app.Name)
		}

		// the next month brings its credits once
		app.renewCompute(payment)
		bar.requireStays(planMonths("mini", "mini"))
	})
}

// Credits by the dollar, on a device that can buy them (DESIGN-UI T65: "Only on a device that can buy credits"). A store's
// app offers the plans in their place. A network whose own device holds its storage can buy them too.
func TestJourneyBuysCredits(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AwaitOnline()
		bar := app.OpenBalance()
		defer bar.Close()
		if app.sellsInStore() {
			sheet := app.OpenPlans()
			defer sheet.Close()
			if shown := sheet.Choose("", 10); shown.Text("sheet") == "credits" || shown.Text("button.act") == "buy_credits" {
				t.Errorf("%s offers credits that its store doesn't sell: %s", app.Name, shown)
			}
			return
		}

		if app.ur != nil {
			if shown, err := app.ur.enter(t.Context(), nil, "compute", "buy", "12"); err == nil || !strings.Contains(shown, "$5 steps") {
				t.Errorf("ur doesn't say which amounts are sold: %s", shown)
			}
			page := app.urBuys("", 10)
			app.PayPageWithRefusedCard(page)
			bar.requireStays(0)
			// asked again before it is paid, it is the same page
			if again := app.urBuys("", 10); again != page {
				t.Errorf("ur opens a second page for one purchase: %s and %s", page, again)
			}
			app.PayPage(page, false)
			bar.requireStays(10 * usd)
			app.requireCharged(1, 1000)
			return
		}
		sheet := app.OpenPlans()
		defer sheet.Close()
		// lowered to the $5 steps on sale
		if offer := sheet.Choose("", 12); offer.Number("credits") != 10 || offer.Number("button.nano_usd") != float64(10*usd) {
			t.Errorf("%s asks for an amount that isn't sold: %s", app.Name, offer)
		}
		order := sheet.Press(sheet.Choose("", 10))
		app.PayPageWithRefusedCard(order.page)
		bar.requireStays(0)
		sheet.Pay(order)
		sheet.AwaitDone("that the credits are paid")
		bar.requireStays(10 * usd)
		app.requireCharged(1, 1000)

		// a person who comes back buys nothing by opening the page again
		sheet.page.Act("Dismiss")
		sheet.Choose("", 10)
		bar.requireStays(10 * usd)
		app.requireCharged(1, 1000)
	})
}

// DESIGN-COMPUTE 9.12: what is unspent of credits comes back to the card for 30 days, by ur, the apps or support, and never
// what is spent, nor twice. A store gives its own money back, and our server hears of it.
func TestJourneyGetsUnspentCreditsBack(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		bar := app.OpenBalance()
		defer bar.Close()
		switch {
		case app.sellsInStore():
			payment := app.BuyCompute("mini", 0)
			bar.requireStays(planMonths("mini"))
			app.Refund(payment)
			bar.Await("the balance without the money that came back", func(now Snapshot) bool { return now.Number("available_nano_usd") == 0 })
			sheet := app.OpenPlans()
			defer sheet.Close()
			if shown := sheet.Choose("mini", 0); shown.Text("current_plan") == "mini" {
				t.Errorf("%s keeps a plan whose money came back: %s", app.Name, shown)
			}
		case app.ur != nil:
			app.BuyCompute("", 10)
			bar.requireStays(10 * usd)
			lot := lotPattern.FindStringSubmatch(app.urReadsSpend("compute", "statement", "--month="+time.Now().UTC().Format("2006-01")))
			if lot == nil {
				t.Fatal("ur names no credits to give back")
			}
			if shown, err := app.ur.enter(t.Context(), []typed{{prompt: "[y/N] ", answer: "n"}}, "compute", "refund", lot[1]); err == nil {
				t.Errorf("ur gives money back that its person wants to keep: %s", shown)
			}
			app.requireCharged(1, 1000)
			// a yes, and the person's own sign-in: the server gives nothing back to a computer that a key added
			refund := []typed{urYes, app.signingIn("compute")}
			app.UrAnswering(refund, "compute", "refund", lot[1], "--device")
			bar.Await("the balance without the money that came back", func(now Snapshot) bool { return now.Number("available_nano_usd") == 0 })
			// asked again, as after an answer that was lost, it says the same, and the money goes back once
			if shown := app.UrAnswering(refund, "compute", "refund", lot[1], "--device"); !strings.Contains(shown, "$10.00 of lot "+lot[1]) {
				t.Errorf("ur says something else of a refund that was made: %s", shown)
			}
			app.requireGivenBack(1000)
		case app.Name == "browser":
			t.Fatalf("%s has no way to give unspent credits back", app.Name)
		default:
			app.BuyCompute("", 10)
			bar.requireStays(10 * usd)
			page := app.OpenSpend()
			defer page.Close()
			credit := Snapshot(nil)
			awaitCredit := func(what string, is func(row Snapshot) bool) {
				t.Helper()
				page.Await(what, func(shown Snapshot) bool {
					for _, row := range shown.List("credit_rows") {
						if row.Text("kind") == "bought" && is(row) {
							credit = row
							return true
						}
					}
					page.Pull()
					return false
				})
			}
			awaitCredit("the credits that its card can have back", func(row Snapshot) bool {
				return row.Text("refund_by") == "card" && row.Number("refundable_nano_usd") == float64(10*usd)
			})
			ask := func() (revision string) {
				t.Helper()
				page.Act("OpenRefund", credit.Text("key"))
				asked := page.Await("the question", func(shown Snapshot) bool { return shown.Text("refund.revision") != "" })
				if asked.Number("refund.amount_nano_usd") != float64(10*usd) || asked.Number("refund.stays_nano_usd") != 0 {
					t.Errorf("%s asks to give something else back: %s", app.Name, asked)
				}
				return asked.Text("refund.revision")
			}
			// the person keeps them, and then gives them back
			ask()
			page.Act("CloseRefund")
			page.Await("no question any more", func(shown Snapshot) bool { return !shown.Bool("refund.open") })
			app.requireCharged(1, 1000)
			revision := ask()
			page.Act("SendRefund", revision)
			if end := page.Await("what came of it", func(shown Snapshot) bool {
				return slices.Contains([]string{"done", "failed", "unknown"}, shown.Text("refund.state"))
			}); end.Text("refund.state") != "done" || end.Number("refund.amount_nano_usd") != float64(10*usd) {
				t.Fatalf("%s doesn't give the credits back: %s", app.Name, end)
			}
			bar.Await("the balance without the money that came back", func(now Snapshot) bool { return now.Number("available_nano_usd") == 0 })
			page.Act("CloseRefund")
			awaitCredit("the credits as given back", func(row Snapshot) bool {
				return row.Text("state") == "refunded" && row.Number("refunded_nano_usd") == float64(10*usd) && row.Number("refundable_nano_usd") == 0
			})
			page.Act("OpenRefund", credit.Text("key"))
			page.Act("SendRefund", revision)
			app.requireGivenBack(1000)
		}
	})
}

// The network's compute plan has a new month.
func (self *App) renewCompute(payment string) {
	self.t.Helper()
	if strings.HasPrefix(payment, "cs_") {
		self.world.renewOnCard(self.t, self.NetworkId)
		return
	}
	self.Renew(payment)
}

// The card company took count payments of the network's, cents in all, and gave nothing back.
func (self *App) requireCharged(count int, cents int) {
	self.t.Helper()
	if taken := self.Charged(); taken.Count != count || taken.Cents != cents || taken.Refunded != 0 {
		self.t.Errorf("%s's person was charged %s, not %d for %d cents", self.Name, fmt.Sprintf("%+v", taken), count, cents)
	}
}

// The one payment went back to the card, cents of it, and not a second time.
func (self *App) requireGivenBack(cents int) {
	self.t.Helper()
	is := func() bool {
		taken := self.Charged()
		return taken.Count == 1 && taken.Refunded == cents
	}
	self.Until("given back what was paid", is)
	time.Sleep(3 * time.Second)
	if !is() {
		self.t.Errorf("%s's person was given back %+v, not %d cents once", self.Name, self.Charged(), cents)
	}
}
