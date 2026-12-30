//go:build sidecar_alone

package alone

// journey_late_payment_test.go -- the money is gone and the company's word is still on its way, and meanwhile the app ends, or
// somebody else signs in on the same phone.

import (
	"testing"
	"time"
)

// The person pays, the app ends, and our server hears of the payment only later. The app started again knows of it and doesn't
// sell it a second time as if nothing had been paid. The payment counts once, in whatever order the app and the company tell it.
func TestJourneyAPaymentArrivesLate(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		if app.ur != nil {
			page := app.urBuys("", 10)
			payment := app.PayPage(page, true)
			app.Crash()
			app.AwaitOnline()
			if again := app.urBuys("", 10); again != page {
				t.Errorf("ur sells again what was just paid: %s, then %s", page, again)
			}
			bar := app.OpenBalance()
			bar.requireStays(0)
			app.companyTells(payment)
			bar.requireStays(10 * usd)
			app.requireCharged(1, 1000)
			return
		}

		sheet := app.OpenPlans()
		order := sheet.Press(sheet.Choose("mini", 0))
		payment := ""
		if order.page != "" {
			payment = app.PayPage(order.page, true)
			sheet.page.Act("Refresh")
		} else {
			// the store has the money, and the app ends before it could tell us
			payment = app.PayInAppStore(sheet.payer, order.productId, order.account, true).Id
		}
		app.Crash()
		app.AwaitOnline()

		bar := app.OpenBalance()
		defer bar.Close()
		bar.requireStays(0)
		again := app.OpenPlans()
		defer again.Close()
		if order.page != "" {
			waits := again.Choose("mini", 0)
			if act := waits.Text("button.act"); waits.Text("purchase.state") == "" || act == "buy_plan" && waits.Text("button.state") == "ready" {
				t.Errorf("%s sells again what was just paid: %s", app.Name, waits)
			}
			if state := waits.Text("purchase.state"); state == "failed" || state == "not_paid" {
				t.Errorf("%s says that a paid plan isn't: %s", app.Name, waits)
			}
			app.companyTells(payment)
			again.AwaitDone("the late payment")
			bar.requireStays(planMonths("mini"))
			app.requireCharged(1, 1499)
			return
		}
		// apple ComputePlans.swift: begin, each proof that the server hasn't answered for
		held := app.unfinished(payment)
		if held == nil {
			t.Fatalf("%s's store forgot a purchase that nobody finished", app.Name)
		}
		again.report(held)
		again.AwaitDone("the purchase from before the app ended")
		again.Await("the store told", func(Snapshot) bool { return !app.isUnfinished(payment) })
		bar.requireStays(planMonths("mini"))
		app.companyTells(payment)
		bar.requireStays(planMonths("mini"))
	})
}

// A phone whose store account bought for one network, and somebody else's network signed in on it when the store hands the
// purchase over: that network gets nothing and is told so, and the buyer's gets it once. The apps that sell on the card
// company's page have no such handing over.
func TestJourneyAStorePurchaseStaysItsNetworks(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		if !app.sellsInStore() {
			return
		}
		app.SignUp()
		app.Pay(Pro)
		sheet := app.OpenPlans()
		order := sheet.Press(sheet.Choose("mini", 0))
		payment := app.PayInAppStore(sheet.payer, order.productId, order.account, true).Id
		app.Crash()
		// its keys open some moments after its page does
		app.awaitSetUpDue()
		buyer := &App{NetworkId: app.NetworkId, Address: app.Address, password: app.password}
		app.SignOut(false)

		app.SignUp()
		app.Pay(Pro)
		if app.NetworkId == buyer.NetworkId {
			t.Fatal("the second person has the first one's network")
		}
		bar := app.OpenBalance()
		other := app.OpenPlans()
		if fresh := other.Choose("mini", 0); fresh.Text("purchase.state") != "" {
			t.Errorf("%s shows one person the payment of another: %s", app.Name, fresh)
		}
		other.report(app.unfinished(payment))
		told := other.Await("whose it is", func(page Snapshot) bool {
			return page.Text("purchase.state") == "failed" || page.Text("purchase.state") == "done"
		})
		if told.Text("purchase.error_id") != "paid_other_network" || told.Text("current_plan") == "mini" {
			t.Errorf("%s doesn't say that the purchase is another network's: %s", app.Name, told)
		}
		bar.requireStays(0)
		other.Close()
		bar.Close()
		app.SignOut(false)

		app.SignIn(buyer)
		app.companyTells(payment)
		mine := app.OpenPlans()
		defer mine.Close()
		mine.Await("the buyer's plan", func(page Snapshot) bool {
			if page.Text("current_plan") == "mini" {
				return true
			}
			time.Sleep(time.Second)
			mine.page.Act("Refresh")
			return false
		})
		bar = app.OpenBalance()
		defer bar.Close()
		bar.requireStays(planMonths("mini"))
	})
}
