//go:build sidecar_alone

package alone

// journey_kept_payment_test.go -- a payment page or the store's sheet is open, nobody paid yet, and the app ends, or somebody
// else takes the device. Nothing is sold twice.

import (
	"testing"
)

// The person is about to pay for a compute plan before they have a Sidecar, and the app ends. Started again it opens the same
// page, before and after Sidecar is set up, and so once more after a restart. They pay once and are charged once
// (INTEGRATION.md PAY-1).
func TestJourneyFindsAPaymentAgain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		if app.ur != nil {
			app.SetUp()
			app.AwaitOnline()
			page := app.urBuys("mini", 0)
			app.Crash()
			app.AwaitOnline()
			again := app.UrAnswering(app.urSells(typed{prompt: "[y/N] ", answer: "y", optional: true}), "compute", "plan", "mini")
			if checkoutPattern.FindString(again) != page {
				t.Errorf("ur doesn't show the page that it opened, %s: %s", page, again)
			}
			app.PayPage(page, false)
			app.awaitUrPlan("mini")
			app.requireCharged(1, 1499)
			return
		}

		sheet := app.OpenPlans()
		order := sheet.Press(sheet.Choose("mini", 0))
		app.endsWhilePaying()
		app.requireStillBuying("before the set-up", order)
		app.SetUp()
		app.AwaitOnline()
		app.requireStillBuying("with a Sidecar", order)
		app.Restart()
		app.AwaitOnline()
		app.requireStillBuying("after a restart", order)

		again := app.OpenPlans()
		again.page.Act("Open", "tiers", "")
		if order.page != "" {
			app.PayPage(order.page, false)
			again.AwaitDone("the payment on the first page")
			app.requireCharged(1, 1499)
		} else {
			payment := app.PayInAppStore(again.payer, order.productId, order.account, false).Id
			again.report(app.unfinished(payment))
			again.AwaitDone("the purchase in the first sheet")
			again.Await("the store told", func(Snapshot) bool { return !app.isUnfinished(payment) })
		}
		again.Close()
		app.Restart()
		app.AwaitOnline()
		app.requireNoPurchase("once it is paid", "mini", true)
	})
}

// Two people use one device. A payment that one of them has under way isn't the other's, whom the app sells to as to anybody,
// and it is there again as its person comes back. A browser forgets it with the sign-out, for others may use it.
func TestJourneyAPaymentIsItsPersonsAlone(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		if app.ur != nil {
			app.SetUp()
			app.AwaitOnline()
			page := app.urBuys("mini", 0)
			app.SignOut(false)
			app.SignUp()
			app.Pay(Pro)
			app.SetUp()
			app.AwaitOnline()
			if other := app.urBuys("mini", 0); other == page {
				t.Errorf("ur has the second person pay on the first one's page: %s", page)
			}
			return
		}
		sheet := app.OpenPlans()
		order := sheet.Press(sheet.Choose("mini", 0))
		sheet.Close()
		buyer := &App{NetworkId: app.NetworkId, Address: app.Address, password: app.password}
		app.SignOut(false)

		app.SignUp()
		app.Pay(Pro)
		if app.NetworkId == buyer.NetworkId {
			t.Fatal("the second person has the first one's network")
		}
		app.requireNoPurchase("to the second person", "mini", false)
		app.SignOut(false)

		app.SignIn(buyer)
		if app.Name == "browser" {
			app.requireNoPurchase("after a sign-out from the browser", "mini", false)
		} else {
			app.requireStillBuying("as the first person comes back", order)
		}
	})
}

// A network is about to become a Team, and the app ends with the payment page or the store's sheet open. Started again the page
// tells of it and opens the same one, and the Team is paid once. ur asks for the payment and waits for it in one command
// (DESIGN-UI.md A4).
func TestJourneyFindsATeamsPaymentAgain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		if app.ur != nil {
			app.BuyTeam()
			app.SetUp()
			app.Restart()
			app.AwaitRole(app, "owner")
			return
		}
		moves := app.moveSettingsForTeam()
		opens := app.pressTeamPlan(app.openTeamPlan())
		app.endsWhilePaying()

		page := app.openTeamPlan()
		told := page.Await("the payment from before", func(page Snapshot) bool {
			return page.Text("read.state") == "content" && page.Text("purchase.state_id") != "" && page.Text("button.state") != "busy"
		})
		if told.Text("button.act") == "buy_plan" || told.Text("purchase.money_moved") == "yes" {
			t.Errorf("%s sells a Team beside a payment that is under way: %s", app.Name, told)
		}
		if !app.sellsInStore() {
			page.Act("Proceed", told.Text("button.offer_id"))
			if again := app.takeHandoff(page, "open_url"); again.Text("url") != opens.Text("url") {
				t.Errorf("%s opens %s, and %s was open already", app.Name, again, opens)
			}
		}
		paid := app.payTeamPlan(page, opens)
		if byJwt := paid.Text("by_jwt"); app.Name == "browser" && byJwt != "" {
			app.must(&request{Op: "enter", Args: []any{byJwt}})
		}
		page.Close()
		if moves {
			app.awaitFilesOfTeam()
		}
		app.SetUp()
		app.Restart()
		app.AwaitOnline()
		app.AwaitRole(app, "owner")
	})
}
