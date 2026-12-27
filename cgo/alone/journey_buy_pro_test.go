//go:build sidecar_alone

package alone

// journey_buy_pro_test.go -- a person buys UR Pro in the app that they have, and what follows: the month is over and paid
// again, the person ends the renewal, the money comes back.

import (
	"slices"
	"testing"
	"time"
)

func isFree(plan Snapshot) bool { return plan.Text("plan") == "free" && !plan.Bool("pro") }

// The end of what is paid, read from the plan.
func (self *App) paidUntil(plan Snapshot) time.Time {
	self.t.Helper()
	end, err := time.Parse(time.RFC3339, plan.Text("end_time"))
	if err != nil {
		self.t.Fatalf("%s doesn't say how long Pro is paid: %s", self.Name, plan)
	}
	return end
}

// The person buys a month of Pro and pays. Answers the purchase and the plan that the app then shows.
func (self *App) BuyPro() (purchase *proPurchase, payment string, plan Snapshot) {
	self.t.Helper()
	purchase = self.OpenPro()
	if purchase.ProductId != "" {
		bought := self.PayInAppStore(self.Address, purchase.ProductId, self.NetworkId, false)
		purchase.Signed, payment = bought.Signed, bought.Id
	} else {
		payment = self.PayPage(purchase.id(), false)
	}
	if status := self.ReportPro(purchase); !slices.Contains([]string{"credited", "already_credited"}, status) {
		self.t.Fatalf("%s's paid month of Pro is %q", self.Name, status)
	}
	if purchase.ProductId != "" {
		self.finishInAppStore(payment)
	}
	plan = self.AwaitPlan("Pro and its month", func(plan Snapshot) bool { return plan.Bool("pro") && plan.Text("end_time") != "" })
	return purchase, payment, plan
}

// A month of Pro. An open page that nobody paid, and a card that the bank refuses, change nothing. Paid, it is there once,
// however often the company and the app say so, and no second one can be bought beside it. The money back ends it.
func TestJourneyBuysPro(t *testing.T) {
	// Alone on its server: it counts the pages that the card company was asked for by anybody.
	forEachApp(t, func(t *testing.T, app *App) {
		app.SignUp()
		app.AwaitPlan("the free plan", isFree)
		purchase := app.OpenPro()
		payment := purchase.id()
		if purchase.ProductId != "" {
			bought := app.PayInAppStore(app.Address, purchase.ProductId, app.NetworkId, false)
			purchase.Signed, payment = bought.Signed, bought.Id
		} else {
			app.PayPageWithRefusedCard(purchase.id())
			time.Sleep(3 * time.Second)
			app.AwaitPlan("the free plan while the page is open", isFree)
			if taken := app.Charged(); taken.Count != 0 {
				t.Fatalf("%s's person was charged before they paid: %+v", app.Name, taken)
			}
			payment = app.PayPage(purchase.id(), false)
		}
		if status := app.ReportPro(purchase); !slices.Contains([]string{"credited", "already_credited"}, status) {
			t.Fatalf("%s's paid month of Pro is %q", app.Name, status)
		}
		plan := app.AwaitPlan("Pro", func(plan Snapshot) bool {
			return plan.Bool("pro") && plan.Text("plan") == "pro" && plan.Text("end_time") != ""
		})
		store := "stripe"
		if purchase.ProductId != "" {
			store = app.store()
		}
		if plan.Text("store") != store || !plan.Bool("renews") {
			t.Errorf("%s says that Pro is billed so: %s", app.Name, plan)
		}
		end := app.paidUntil(plan)
		if days := time.Until(end).Hours() / 24; days < 27 || 32 < days {
			t.Errorf("%s's month of Pro has %.1f days", app.Name, days)
		}

		// the app reports it again, as after a start that came between, and the company has said it twice
		// ur's command reports it once and has ended: there the company alone says it twice
		if app.Name != "ur" {
			if status := app.ReportPro(purchase); status != "already_credited" {
				t.Errorf("%s's month of Pro is %q when it is reported again", app.Name, status)
			}
		}
		time.Sleep(3 * time.Second)
		if again := app.paidUntil(app.AwaitPlan("Pro still", func(plan Snapshot) bool { return plan.Bool("pro") && plan.Text("end_time") != "" })); !again.Equal(end) {
			t.Errorf("%s's one payment gave time twice: until %s, and then until %s", app.Name, end, again)
		}
		if purchase.ProductId != "" {
			// the store itself sells no second one
			if !app.isUnfinished(payment) {
				t.Errorf("%s's purchase was finished in the store before our server had it", app.Name)
			}
			app.finishInAppStore(payment)
		} else {
			asked := app.pagesAsked()
			if second := app.OpenPro(); second.Refusal != "already_subscribed" {
				t.Errorf("%s opens a second purchase of Pro: %+v", app.Name, second)
			}
			if now := app.pagesAsked(); now != asked {
				t.Errorf("%s's refused purchase asked the card company for a page", app.Name)
			}
			if taken := app.Charged(); taken.Count != 1 || taken.Refunded != 0 {
				t.Errorf("%s's person paid once and was charged %+v", app.Name, taken)
			}
		}

		app.Refund(payment)
		app.AwaitPlan("the free plan after the money came back", isFree)
		if app.Name != "ur" {
			if status := app.ReportPro(purchase); status == "credited" {
				t.Errorf("%s got Pro again for money that came back", app.Name)
			}
		}
		if app.Name != "browser" {
			app.Restart()
		}
		app.AwaitPlan("the free plan for one who comes back", isFree)
	})
}

// The next month is paid and moves the end. Then the person ends the renewal: nothing more is charged, and what is paid stays.
// The App Store's own page ends one there.
func TestJourneyRenewsAndEndsPro(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		purchase, payment, plan := app.BuyPro()
		first := app.paidUntil(plan)

		app.Renew(payment)
		renewed := app.AwaitPlan("the next month", func(plan Snapshot) bool {
			return plan.Bool("pro") && plan.Text("end_time") != "" && first.Before(app.paidUntil(plan))
		})
		second := app.paidUntil(renewed)
		if days := second.Sub(first).Hours() / 24; days < 27 || 32 < days {
			t.Errorf("%s's next month of Pro has %.1f days", app.Name, days)
		}
		if purchase.ProductId == "" {
			if taken := app.Charged(); taken.Count != 2 {
				t.Errorf("%s's two months were charged as %+v", app.Name, taken)
			}

			app.CancelPro(purchase)
			ended := app.AwaitPlan("Pro without a renewal", func(plan Snapshot) bool { return plan.Bool("pro") && !plan.Bool("renews") })
			if !app.paidUntil(ended).Equal(second) {
				t.Errorf("%s's person lost paid days by ending the renewal: %s", app.Name, ended)
			}
			if app.proRenews(payment) {
				t.Errorf("%s says that the renewal has ended, and the card company charges on", app.Name)
			}
		}
	})
}
