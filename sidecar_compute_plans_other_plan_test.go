//go:build !ios_extension && !js

package sdk

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A plan is bought here while another store bills the one in force. What becomes
// of that plan is said before the payment, a page opens as for a first plan, and
// once the new plan is there the other one is told with it.
func TestSidecarComputePlanBoughtBesideAnotherStore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog().testPaid("mini", "app_store"))
		source.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			return &sidecarComputePage{url: "https://checkout.example/" + plan}, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetPlans, "enclave")
		holder.vc.Choose("pro")
		snapshot := holder.await("Pro", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.ChosenPlan == "pro" && snapshot.Button.State == SidecarComputeButtonReady
		})
		connect.AssertEqual(t, snapshot.TakesOver, &SidecarComputeOtherPlan{
			Plan: "mini", Name: "Compute Mini", Market: "app_store", Renewal: SidecarComputeRenewalOn, EndMillis: 25,
		})
		connect.AssertEqual(t, snapshot.OtherPlan == nil, true)
		connect.AssertEqual(t, snapshot.ChangeNanoUsd, int64(0))
		connect.AssertEqual(t, snapshot.Button.ChargesNow, false)
		connect.AssertEqual(t, snapshot.Button.NanoUsd, int64(29_990_000_000))
		holder.vc.Proceed(snapshot.Button.OfferId)
		connect.AssertEqual(t, holder.take(SidecarComputeHandoffOpenUrl).Url, "https://checkout.example/pro")
		holder.purchase(SidecarComputePurchaseBrowser)

		source.set(func(source *testComputePlansSource) {
			source.catalog = testComputeCatalog().testPaid("pro", "stripe").testWith(func(catalog *sidecarComputeCatalog) {
				catalog.other = &sidecarComputeOtherPlan{tier: "mini", market: "app_store", renewal: SidecarComputeRenewalOn, endMillis: 90}
			})
		})
		holder.vc.Refresh()
		snapshot = holder.purchase(SidecarComputePurchaseDone)
		connect.AssertEqual(t, snapshot.TakesOver == nil, true)
		connect.AssertEqual(t, snapshot.OtherPlan, &SidecarComputeOtherPlan{
			Plan: "mini", Name: "Compute Mini", Market: "app_store", Renewal: SidecarComputeRenewalOn, EndMillis: 90,
		})
		connect.AssertEqual(t, source.counted("subscribe"), 1)
	})
}

// In a store build the plan that another store bills has nothing here to take
// the place of, so a new subscription begins. One this store still has beside the
// plan in force is replaced, not bought twice. Google Play sells it: no page that
// takes a card is asked for, whoever bills the plan in force.
func TestSidecarComputeStoreBuysBesideAnotherStore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		mini := sidecarComputeStoreOwned{productId: "compute.mini.monthly", accountId: testComputeNetworkId}
		beside := testComputeCatalog().testPaid("mini", "stripe").testWith(func(catalog *sidecarComputeCatalog) {
			catalog.other = &sidecarComputeOtherPlan{tier: "mini", market: "google_play", renewal: SidecarComputeRenewalOff, endMillis: 90}
		})
		for _, test := range []struct {
			catalog  *sidecarComputeCatalog
			owned    []sidecarComputeStoreOwned
			replaces string
			mode     string
			renewal  string
		}{
			{catalog: testComputeCatalog().testPaid("mini", "stripe"), renewal: SidecarComputeRenewalStopping},
			{catalog: testComputeCatalog().testPaid("mini", "app_store"), renewal: SidecarComputeRenewalOn},
			{catalog: beside, owned: []sidecarComputeStoreOwned{mini}, replaces: "compute.mini.monthly", mode: SidecarComputeReplaceFullPrice, renewal: SidecarComputeRenewalStopping},
		} {
			source := newTestComputePlansSource(test.catalog)
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			holder.vc.Open(SidecarComputeSheetPlans, "enclave")
			holder.vc.Choose("pro")
			holder.answerStore(test.owned...)
			snapshot := holder.await("Pro", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.ChosenPlan == "pro" && snapshot.Button.State == SidecarComputeButtonReady
			})
			connect.AssertEqual(t, snapshot.TakesOver.Renewal, test.renewal)
			holder.vc.Proceed(snapshot.Button.OfferId)
			holder.answerStore(test.owned...)
			handoff := holder.take(SidecarComputeHandoffBuyInStore)
			connect.AssertEqual(t, []string{handoff.ProductId, handoff.ReplaceProductId, handoff.ReplaceMode}, []string{"compute.pro.monthly", test.replaces, test.mode})
			// no page that takes a card was asked for
			connect.AssertEqual(t, source.counted("subscribe"), 0)
		}
	})
}

// An amount past a limit is refused with the most that works now, which takes its
// place, so the next press buys it. With nothing left the sheet says when.
func TestSidecarComputeLimitOffersWhatWorksNow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		refusal := &sidecarComputeActError{id: SidecarComputeErrorBalanceCap, refused: true, maxNanoUsd: 43_000_000_000}
		source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
			if refusal != nil {
				return nil, nil, refusal
			}
			return &sidecarComputePage{url: "https://checkout.example/credits"}, nil, nil
		}
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		holder.vc.SetCredits(100)
		press := func(nanoUsd int64) {
			t.Helper()
			snapshot := holder.await("the amount", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.Button.NanoUsd == nanoUsd && snapshot.Button.State == SidecarComputeButtonReady
			})
			holder.vc.Proceed(snapshot.Button.OfferId)
		}
		press(100_000_000_000)
		snapshot := holder.await("the most that works", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Purchase.LimitCredits != 0 })
		connect.AssertEqual(t, []int64{snapshot.Credits, snapshot.Purchase.LimitCredits, snapshot.Purchase.LimitMillis}, []int64{40, 40, 0})
		connect.AssertEqual(t, snapshot.CreditsMax, int64(40))
		connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Purchase.MoneyMoved, snapshot.Purchase.ErrorId},
			[]string{SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorBalanceCap})
		connect.AssertEqual(t, source.counted("credits"), 1)

		refusal = &sidecarComputeActError{id: SidecarComputeErrorDailyLimit, refused: true, retryMillis: 7000}
		press(40_000_000_000)
		snapshot = holder.await("when it works", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Purchase.LimitMillis != 0 })
		connect.AssertEqual(t, snapshot.Purchase.LimitMillis <= time.Now().UnixMilli()+7000, true)
		connect.AssertEqual(t, []int64{snapshot.Credits, snapshot.Purchase.LimitCredits}, []int64{40, 0})

		// no amount past it can be chosen, on the way down and up again
		holder.vc.SetCredits(5)
		holder.vc.SetCredits(100)
		snapshot = holder.await("the most", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Credits == 40 })
		connect.AssertEqual(t, []int64{snapshot.CreditsMin, snapshot.CreditsMax}, []int64{5, 40})

		refusal = nil
		press(40_000_000_000)
		connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseBrowser).Purchase.Credits, int64(40))
	})
}
