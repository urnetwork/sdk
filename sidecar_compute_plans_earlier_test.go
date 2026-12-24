//go:build !ios_extension && !js

package sdk

// A payment that shows up after the sheets went on from it: after they said that
// nothing was charged, after the person paid again, and after another choice.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// What a page of openLateCheckout buys, and the service hearing of its payment.
var testComputeLatePayments = []struct {
	sheet   string
	plan    string
	credits int64
	paid    func(source *testComputePlansSource)
}{
	{
		sheet: SidecarComputeSheetPlans, plan: "mini",
		paid: func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("mini", "stripe") },
	},
	{
		sheet: SidecarComputeSheetCredits, credits: 500,
		paid: func(source *testComputePlansSource) { source.testAddCredits(500) },
	},
}

// Called in set.
func (self *testComputePlansSource) testAddCredits(credits int64) {
	self.amounts = &sidecarComputeAmounts{balanceNanoUsd: self.amounts.balanceNanoUsd + sidecarComputeCreditsNanoUsd(credits)}
}

// What an app keeps of the payment on the sheet, nil for none.
func (self *testComputePlansHolder) savedPayment() *sidecarComputeSavedPayment {
	self.t.Helper()
	saved := sidecarComputeSaved{}
	if text := self.vc.SavedState(); text != "" {
		connect.AssertEqual(self.t, json.Unmarshal([]byte(text), &saved), nil)
	}
	return saved.Payment
}

// Opens a page for the first plan, or for 500 credits.
func (self *testComputePlansHolder) openLateCheckout(sheet string) (expireTime time.Time, act string) {
	self.t.Helper()
	self.vc.SetCredits(500)
	return self.openCheckout(sheet)
}

// Lets the page expire and the ten minutes after it pass, so that the sheet says
// that nothing was charged and sells again.
func (self *testComputePlansHolder) endCheckout(expireTime time.Time, act string) *SidecarComputePlansSnapshot {
	self.t.Helper()
	time.Sleep(time.Until(expireTime.Add(10*time.Minute + time.Second)))
	snapshot := self.ready(act)
	connect.AssertEqual(self.t, []string{snapshot.Purchase.State, snapshot.Purchase.MoneyMoved}, []string{SidecarComputePurchaseNotPaid, SidecarComputeMoneyNo})
	return snapshot
}

// The service hears of a payment eleven minutes after its page expired, when the
// sheet has said that nothing was charged. The next read says that it went
// through: on the open sheet, on one closed and opened again, and after a
// restart. It is said once, and nothing is kept of it.
func TestSidecarComputePaymentHeardOfLateIsTold(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, late := range testComputeLatePayments {
			for _, how := range []string{"open", "closed", "restarted"} {
				source := newTestComputePlansSource(testComputeCatalog())
				holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
				expireTime, act := holder.openLateCheckout(late.sheet)
				holder.endCheckout(expireTime, act)
				acts := source.acts()
				connect.AssertEqual(t, holder.savedPayment(), (*sidecarComputeSavedPayment)(nil))

				time.Sleep(time.Until(expireTime.Add(11 * time.Minute)))
				source.set(late.paid)
				switch how {
				case "open":
					holder.vc.Refresh()
				case "closed":
					holder.vc.Dismiss()
					// nothing is said while no sheet is there to say it
					holder.vc.Refresh()
					sidecarViewSettle()
					connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseNone)
					holder.vc.Open(late.sheet, "model")
				case "restarted":
					saved := holder.vc.SavedState()
					holder.vc.Close()
					holder = reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
					holder.vc.Open(late.sheet, "enclave")
				}
				purchase := holder.purchase(SidecarComputePurchaseDone).Purchase
				connect.AssertEqual(t, []any{purchase.MoneyMoved, purchase.Plan, purchase.Credits, purchase.PageOpen}, []any{SidecarComputeMoneyUnknown, late.plan, late.credits, false})
				connect.AssertEqual(t, source.acts(), acts)
				connect.AssertEqual(t, holder.vc.SavedState(), "")
				holder.vc.Dismiss()
				holder.vc.Open(late.sheet, "enclave")
				sidecarViewSettle()
				connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseNone)
				holder.vc.Close()
			}
		}
	})
}

// A payment that is heard of just before the person presses to buy again: no
// second page opens, and the sheet says that the first went through.
func TestSidecarComputePaymentHeardOfBeforeThePressOpensNoPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, late := range testComputeLatePayments {
			for _, sheet := range []string{late.sheet, SidecarComputeSheetCredits} {
				source := newTestComputePlansSource(testComputeCatalog())
				holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
				expireTime, act := holder.openLateCheckout(late.sheet)
				holder.take(SidecarComputeHandoffOpenUrl)
				snapshot := holder.endCheckout(expireTime, act)
				credits := source.counted("credits")
				if sheet != late.sheet {
					holder.vc.Open(sheet, "enclave")
					snapshot = holder.ready(SidecarComputeActCredits)
				}
				source.set(late.paid)
				holder.vc.Proceed(snapshot.Button.OfferId)
				snapshot = holder.purchase(SidecarComputePurchaseDone)
				connect.AssertEqual(t, []any{snapshot.Purchase.Plan, snapshot.Purchase.Credits, snapshot.Purchase.PageOpen}, []any{late.plan, late.credits, false})
				connect.AssertEqual(t, snapshot.Handoffs.Len(), 0)
				connect.AssertEqual(t, source.counted("credits"), credits)
			}
		}
	})
}

// A payment that is heard of while a second page is open: the sheet says that it
// went through, that a page may still be open, and offers that page no more. It
// is so after a restart too, and the second payment is still told of.
func TestSidecarComputeSecondPageIsWarnedOf(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			// into testComputeLatePayments
			late int
			// what the second page is for
			plan    string
			credits int64
			paid    func(source *testComputePlansSource)
		}{
			{late: 0, plan: "mini"},
			{late: 0, plan: "ultra", paid: func(source *testComputePlansSource) {
				source.catalog = testComputeCatalog().testPaid("ultra", "stripe")
			}},
			{late: 0, credits: 25, paid: func(source *testComputePlansSource) { source.testAddCredits(25) }},
			{late: 1, credits: 500, paid: func(source *testComputePlansSource) { source.testAddCredits(500) }},
			{late: 1, credits: 25, paid: func(source *testComputePlansSource) { source.testAddCredits(25) }},
			{late: 1, plan: "mini", paid: func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("mini", "stripe") }},
		} {
			for _, restarts := range []bool{false, true} {
				late := testComputeLatePayments[test.late]
				source := newTestComputePlansSource(testComputeCatalog())
				holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
				expireTime, act := holder.openLateCheckout(late.sheet)
				holder.endCheckout(expireTime, act)
				page := &sidecarComputePage{url: "https://checkout.example/second", expiresMillis: time.Now().Add(24 * time.Hour).UnixMilli()}
				source.set(func(source *testComputePlansSource) {
					source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
						return page, nil
					}
					source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
						return page, nil, nil
					}
				})
				sheet := SidecarComputeSheetPlans
				if test.plan != "" {
					holder.vc.Open(sheet, "enclave")
					holder.vc.Choose(test.plan)
				} else {
					sheet = SidecarComputeSheetCredits
					holder.vc.Open(sheet, "enclave")
					holder.vc.SetCredits(test.credits)
				}
				holder.vc.Proceed(holder.await("the second choice", func(snapshot *SidecarComputePlansSnapshot) bool {
					return snapshot.Sheet == sheet && snapshot.Button.State == SidecarComputeButtonReady && snapshot.Button.OfferId != "" &&
						(test.plan != "" && snapshot.ChosenPlan == test.plan || test.credits != 0 && snapshot.Credits == test.credits)
				}).Button.OfferId)
				holder.purchase(SidecarComputePurchaseBrowser)
				acts := source.acts()

				source.set(late.paid)
				if restarts {
					saved := holder.vc.SavedState()
					holder.vc.Close()
					holder = reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
				} else {
					holder.vc.Refresh()
				}
				snapshot := holder.purchase(SidecarComputePurchaseDone)
				connect.AssertEqual(t, []any{snapshot.Purchase.MoneyMoved, snapshot.Purchase.Plan, snapshot.Purchase.Credits}, []any{SidecarComputeMoneyUnknown, late.plan, late.credits})
				connect.AssertEqual(t, []any{snapshot.Purchase.PageOpen, snapshot.Purchase.Url, snapshot.Button.Act}, []any{true, "", ""})
				connect.AssertEqual(t, source.acts(), acts)
				holder.vc.Dismiss()

				holder.vc.Open(sheet, "enclave")
				sidecarViewSettle()
				connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseNone)
				if test.paid != nil {
					// the person paid on it all the same
					source.set(test.paid)
					holder.vc.Refresh()
					purchase := holder.purchase(SidecarComputePurchaseDone).Purchase
					connect.AssertEqual(t, []any{purchase.Plan, purchase.Credits, purchase.PageOpen}, []any{test.plan, test.credits, false})
				}
				holder.vc.Close()
			}
		}
	})
}

// A page that is left for another choice can still be paid. When it is, that is
// said, and a payment that goes through beside it says that it may be open.
func TestSidecarComputeLeftPageIsStillLookedFor(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, paid := range []string{"mini", "pro"} {
			source := newTestComputePlansSource(testComputeCatalog())
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.openCheckout(SidecarComputeSheetPlans)
			holder.vc.Choose("pro")
			offerId := holder.await("the other plan", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.ChosenPlan == "pro" && snapshot.Button.Act == SidecarComputeActPlan
			}).Button.OfferId
			if paid == "pro" {
				holder.vc.Proceed(offerId)
				holder.purchase(SidecarComputePurchaseBrowser)
			}
			source.set(func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid(paid, "stripe") })
			holder.vc.Refresh()
			purchase := holder.purchase(SidecarComputePurchaseDone).Purchase
			connect.AssertEqual(t, []any{purchase.Plan, purchase.PageOpen}, []any{paid, paid == "pro"})
		}
	})
}

// In a team, a colleague buys credits while this person's page was left unpaid:
// as many, more, or fewer, which only the credits' expiry shows. The sheet says
// that credits came and what the balance is now, and nowhere that this person's
// payment took money. A press for as many opens no page until that was said, and
// the next one does.
func TestSidecarComputeCreditsOfAColleagueAreNotThisPayment(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, bought := range []int64{500, 750, 5} {
			for _, how := range []string{"page open", "page left", "pressed again"} {
				source := newTestComputePlansSource(testComputeCatalog())
				holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
				expireTime, act := holder.openLateCheckout(SidecarComputeSheetCredits)
				offerId := ""
				if how != "page open" {
					offerId = holder.endCheckout(expireTime, act).Button.OfferId
				}
				pages := source.counted("credits")
				balanceNanoUsd := int64(0)
				source.set(func(source *testComputePlansSource) {
					source.testAddCredits(bought)
					source.amounts.creditExpireMillis = 9
					balanceNanoUsd = source.amounts.balanceNanoUsd
				})
				if how == "pressed again" {
					holder.vc.Proceed(offerId)
				} else {
					holder.vc.Refresh()
				}
				purchase := holder.purchase(SidecarComputePurchaseDone).Purchase
				connect.AssertEqual(t, []any{purchase.MoneyMoved, purchase.HasBalance, purchase.BalanceNanoUsd},
					[]any{SidecarComputeMoneyUnknown, true, balanceNanoUsd})
				connect.AssertEqual(t, source.counted("credits"), pages)

				holder.setPage(24 * time.Hour)
				holder.vc.Dismiss()
				holder.vc.Open(SidecarComputeSheetCredits, "model")
				snapshot := holder.ready(SidecarComputeActCredits)
				connect.AssertEqual(t, []any{snapshot.Purchase.State, snapshot.Purchase.HasBalance}, []any{SidecarComputePurchaseNone, false})
				holder.vc.Proceed(snapshot.Button.OfferId)
				holder.purchase(SidecarComputePurchaseBrowser)
				connect.AssertEqual(t, source.counted("credits"), pages+1)
				holder.vc.Close()
			}
		}
	})
}

// An earlier payment is looked for no longer than a day, and never in another
// network. A balance that can't be read for one says nothing of a plan's payment.
func TestSidecarComputeEarlierPaymentIsForgotten(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, how := range []string{"a day", "another network"} {
			source := newTestComputePlansSource(testComputeCatalog())
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			expireTime, act := holder.openCheckout(SidecarComputeSheetPlans)
			holder.endCheckout(expireTime, act)
			source.set(testComputeLatePayments[0].paid)
			if how == "a day" {
				time.Sleep(24 * time.Hour)
			} else {
				source.set(func(source *testComputePlansSource) {
					source.catalog = source.catalog.testWith(func(catalog *sidecarComputeCatalog) { catalog.networkId = "network-b" })
				})
			}
			holder.vc.Refresh()
			sidecarViewSettle()
			connect.AssertEqual(t, holder.vc.SavedState(), "")
			connect.AssertNotEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseDone)
		}

		source := newTestComputePlansSource(testComputeCatalog())
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		expireTime, act := holder.openCheckout(SidecarComputeSheetCredits)
		holder.endCheckout(expireTime, act)
		source.set(func(source *testComputePlansSource) { source.amounts = nil })
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.ready(SidecarComputeActPlan)
		holder.loseAnswer(sidecarComputePurchase{plan: "mini"})
		time.Sleep(11 * time.Minute)
		purchase := holder.onlyChecks(0, true).Purchase
		connect.AssertEqual(t, []any{purchase.CheckErrorId, purchase.HasBalance}, []any{SidecarComputeErrorNone, false})
	})
}

// Two pages for credits, the first left for another amount, and one payment: the
// amount said is the one nearest to what the balance rose by, also when work took
// from it meanwhile. The page of the other may be open, whichever it was.
func TestSidecarComputeLateCreditsAreTheNearest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			balanceNanoUsd int64
			credits        int64
		}{
			{balanceNanoUsd: 501_000_000_000, credits: 500},
			{balanceNanoUsd: 490_000_000_000, credits: 500},
			{balanceNanoUsd: 26_000_000_000, credits: 25},
			{balanceNanoUsd: 500_000_000, credits: 25},
		} {
			source := newTestComputePlansSource(testComputeCatalog())
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.openLateCheckout(SidecarComputeSheetCredits)
			holder.vc.SetCredits(25)
			holder.vc.Proceed(holder.await("the second amount", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.Credits == 25 && snapshot.Button.Act == SidecarComputeActCredits && snapshot.Button.State == SidecarComputeButtonReady
			}).Button.OfferId)
			holder.purchase(SidecarComputePurchaseBrowser)
			source.set(func(source *testComputePlansSource) {
				source.amounts = &sidecarComputeAmounts{balanceNanoUsd: test.balanceNanoUsd, creditExpireMillis: 1}
			})
			holder.vc.Refresh()
			purchase := holder.purchase(SidecarComputePurchaseDone).Purchase
			connect.AssertEqual(t, []any{purchase.Credits, purchase.PageOpen}, []any{test.credits, true})
		}
	})
}
