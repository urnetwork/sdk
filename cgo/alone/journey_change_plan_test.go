//go:build sidecar_alone

package alone

// journey_change_plan_test.go -- a person pays for a compute plan by the month and wants another one from the next month on
// (DESIGN-UI T7, DESIGN-COMPUTE 48.6). Nothing is charged for the change, and the renewal charges one plan once.

import (
	"strings"
	"testing"
)

// From Pro to Mini. The app says until when Pro stays, what comes then and at what price, and charges nothing. After a restart
// it still says so. The renewal charges Mini's price once and brings Mini's credits. The App Store changes its own plans, so
// an iPhone's app opens the person's Apple subscriptions for it and shows what they chose there. Google Play takes the change from
// the app.
func TestJourneyChangesThePlanFromTheNextMonth(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		payment := app.BuyCompute("pro", 0)
		bar := app.OpenBalance()
		defer func() { bar.Close() }()
		bar.requireStays(planMonths("pro"))
		if app.ur != nil {
			app.urChangesPlan(t, []string{"Pro stays until ", "From then on it is Mini at $14.99 a month", "Nothing is charged now"}, "Mini starts on ", "mini")
			app.requireCharged(1, 2999)
			app.Restart()
			app.AwaitOnline()
			if shown := app.Ur("compute", "plan"); !strings.Contains(shown, "Mini starts on ") {
				t.Errorf("ur doesn't show the plan that starts at the renewal: %s", shown)
			}
			app.renewCompute(payment)
			app.awaitUrPlan("mini")
			bar.requireStays(planMonths("pro", "mini"))
			app.requireCharged(2, 2999+1499)
			return
		}

		sheet := app.OpenPlans()
		sheet.OpenChange()
		inStore := sheet.sellsInStore()
		if app.store() == "apple" {
			sheet.ChooseInAppleSubscriptions(payment, "mini")
		} else {
			sheet.ChangeAtRenewal("mini", "change", 1499)
			if !inStore {
				app.requireCharged(1, 2999)
			}
		}
		sheet.AwaitNext("pro", "mini")
		sheet.Close()
		bar.Close()
		app.Restart()
		app.AwaitOnline()

		bar = app.OpenBalance()
		sheet = app.OpenPlans()
		defer func() { sheet.Close() }()
		sheet.OpenChange()
		sheet.AwaitNext("pro", "mini")
		bar.requireStays(planMonths("pro"))
		app.renewCompute(payment)
		sheet.AwaitNext("mini", "")
		bar.requireStays(planMonths("pro", "mini"))
		if !inStore {
			app.requireCharged(2, 2999+1499)
		}
	})
}

// A change is made again and taken back before the renewal: from Mini to Ultra, to Pro in its place, and back to Mini. None of
// them charges anything, and the renewal charges Mini once. In the App Store a larger plan starts at once, so there the person
// goes from Pro to Mini and back.
func TestJourneyTakesThePlansChangeBack(t *testing.T) {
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
			payment := app.BuyCompute("mini", 0)
			app.urChangesPlan(t, []string{"Mini stays until ", "Ultra at $99.99 a month"}, "Ultra starts on ", "ultra", "--at-renewal")
			app.urChangesPlan(t, []string{"Mini stays until ", "Pro at $29.99 a month"}, "Pro starts on ", "pro", "--at-renewal")
			app.urChangesPlan(t, []string{"Mini stays, at $14.99 a month", "The change to Compute Pro is taken back"}, "Mini stays and renews on ", "--keep")
			app.requireCharged(1, 1499)
			app.renewCompute(payment)
			bar.requireStays(planMonths("mini", "mini"))
			app.awaitUrPlan("mini")
			app.requireCharged(2, 2*1499)
			return
		}

		first := "mini"
		if app.store() == "apple" {
			first = "pro"
		}
		payment := app.BuyCompute(first, 0)
		sheet := app.OpenPlans()
		defer sheet.Close()
		sheet.OpenChange()
		if app.store() == "apple" {
			sheet.ChooseInAppleSubscriptions(payment, "mini")
			sheet.AwaitNext("pro", "mini")
			sheet.ChooseInAppleSubscriptions(payment, "pro")
			sheet.AwaitNext("pro", "")
			app.renewCompute(payment)
			bar.requireStays(planMonths("pro", "pro"))
			sheet.AwaitNext("pro", "")
			return
		}
		sheet.ChangeAtRenewal("ultra", "change", 9999)
		sheet.AwaitNext("mini", "ultra")
		sheet.ChangeAtRenewal("pro", "change_instead", 2999)
		sheet.AwaitNext("mini", "pro")
		sheet.ChangeAtRenewal("mini", "keep", 1499)
		sheet.AwaitNext("mini", "")
		if !sheet.sellsInStore() {
			app.requireCharged(1, 1499)
		}
		app.renewCompute(payment)
		bar.requireStays(planMonths("mini", "mini"))
		sheet.AwaitNext("mini", "")
		if !sheet.sellsInStore() {
			app.requireCharged(2, 2*1499)
		}
	})
}
