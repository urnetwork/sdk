//go:build !ios_extension && !js

package sdk

// What the plan sheets know again after the app was closed, as a phone closes it
// while the browser, a wallet or the store is in front of it.

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

func testComputePageAnswer(url string) func(plan string) (*sidecarComputePage, error) {
	return func(plan string) (*sidecarComputePage, error) {
		return &sidecarComputePage{url: url, expiresMillis: time.Now().Add(24 * time.Hour).UnixMilli()}, nil
	}
}

// Back from the browser, the sheet the person left is there, with its page to
// open again, and says the plan is on once it is. Nothing is bought by coming
// back.
func TestSidecarComputePaymentInTheBrowserSurvivesARestart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.subscribeAnswer = testComputePageAnswer("https://checkout.example/plan")
		first := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		connect.AssertEqual(t, first.saved(), "")
		first.vc.Open(SidecarComputeSheetPlans, "search")
		first.ready(SidecarComputeActPlan)
		first.vc.Choose("pro")
		first.vc.Proceed(first.await("Pro", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.ChosenPlan == "pro"
		}).Button.OfferId)
		first.take(SidecarComputeHandoffOpenUrl)
		first.purchase(SidecarComputePurchaseBrowser)
		saved := first.saved()
		connect.AssertEqual(t, saved, first.saved())
		first.vc.Close()

		time.Sleep(5 * time.Minute)
		second := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
		snapshot := second.ready(SidecarComputeActPage)
		connect.AssertEqual(t, []string{snapshot.Sheet, snapshot.Action, snapshot.ChosenPlan}, []string{SidecarComputeSheetPlans, "search", "pro"})
		connect.AssertEqual(t, snapshot.Purchase.Url, "https://checkout.example/plan")
		connect.AssertEqual(t, snapshot.Handoffs.Len(), 0)

		source.set(func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("pro", "stripe") })
		second.vc.Refresh()
		snapshot = second.purchase(SidecarComputePurchaseDone)
		connect.AssertEqual(t, []string{snapshot.Purchase.MoneyMoved, snapshot.Purchase.Plan}, []string{SidecarComputeMoneyUnknown, "pro"})
		connect.AssertEqual(t, source.counted("subscribe"), 1)
		connect.AssertEqual(t, second.saved(), "")
	})
}

// An hour later the payment is still waited for, but its sheet does not open
// over what the person does now. A day later nothing is left of it, and neither
// is anything of another network or of a text that is not one.
func TestSidecarComputeKeptPaymentAges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.subscribeAnswer = testComputePageAnswer("https://checkout.example/plan")
		first := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		first.vc.Open(SidecarComputeSheetPlans, "enclave")
		first.vc.Proceed(first.ready(SidecarComputeActPlan).Button.OfferId)
		first.purchase(SidecarComputePurchaseBrowser)
		saved := first.saved()

		other := newTestComputePlansSource(testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
			catalog.networkId = "network-b"
		}))
		elsewhere := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, other, saved)
		sidecarViewSettle()
		snapshot := elsewhere.vc.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Sheet}, []string{SidecarComputePurchaseNone, SidecarComputeSheetNone})
		connect.AssertEqual(t, elsewhere.saved(), "")

		time.Sleep(time.Hour)
		later := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
		connect.AssertEqual(t, later.purchase(SidecarComputePurchaseBrowser).Sheet, SidecarComputeSheetNone)

		time.Sleep(24 * time.Hour)
		for _, text := range []string{
			saved, "compute-a\tnot a state\n", "compute-a\tnull\n", "compute-a\t" + `{"payment":{"state":"done"}}` + "\n",
			"compute-a\t" + `{"payment":{"state":"browser","start_millis":1}}` + "\n",
		} {
			holder := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, text)
			sidecarViewSettle()
			connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseNone)
			connect.AssertEqual(t, holder.saved(), "")
		}
	})
}

// A wallet is another app, too: the invoice is there again with the address, the
// amount and the code, and the credits are known when they come.
func TestSidecarComputeInvoiceSurvivesARestart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
			return nil, &sidecarComputeInvoiceAnswer{
				intentId: "test", asset: method, quantity: credits / 5, network: "test", networkWarning: "test only",
				amount: "0.2", address: "fixture", memo: "7", expiresMillis: time.Now().Add(time.Hour).UnixMilli(),
			}, nil
		}
		first := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		first.vc.Open(SidecarComputeSheetCredits, "model")
		first.ready(SidecarComputeActCredits)
		first.vc.SetMethod(CryptoAssetTao)
		first.vc.SetCredits(25)
		first.vc.Proceed(first.await("25 credits in TAO", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Credits == 25 && snapshot.CreditsMethod == CryptoAssetTao
		}).Button.OfferId)
		shown := first.purchase(SidecarComputePurchaseInvoice)
		saved := first.saved()
		first.vc.Close()

		second := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
		snapshot := second.purchase(SidecarComputePurchaseInvoice)
		connect.AssertEqual(t, snapshot.Invoice, shown.Invoice)
		connect.AssertEqual(t, snapshot.Invoice.QrText, "fixture")
		connect.AssertEqual(t, []any{snapshot.Sheet, snapshot.Credits, snapshot.CreditsMethod}, []any{SidecarComputeSheetCredits, int64(25), CryptoAssetTao})

		source.set(func(source *testComputePlansSource) {
			source.amounts = &sidecarComputeAmounts{balanceNanoUsd: 26_000_000_000}
		})
		second.vc.Refresh()
		connect.AssertEqual(t, second.purchase(SidecarComputePurchaseDone).Purchase.Credits, int64(25))
	})
}

// The app closed under the store's sheet, or while a change of the plan was on
// its way: no one knows whether it charged, and that is what is said until the
// plans or the store's proof tell.
func TestSidecarComputeClosedBeforeTheAnswerIsUnknown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		source.reportAnswer = func(report int) (status string, finalize string, err error) {
			return PurchaseReportStatusCredited, "acknowledge", nil
		}
		first := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
		first.openStoreSheet()
		saved := first.saved()
		first.vc.Close()

		second := reopenTestComputePlans(ownerCtx, t, ClientDistributionPlay, source, saved)
		snapshot := second.purchase(SidecarComputePurchaseFailed)
		connect.AssertEqual(t, []string{snapshot.Purchase.MoneyMoved, snapshot.Purchase.ErrorId}, []string{SidecarComputeMoneyUnknown, SidecarComputeErrorUnanswered})
		second.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.mini.monthly", "{}")
		snapshot = second.purchase(SidecarComputePurchaseDone)
		connect.AssertEqual(t, snapshot.Purchase.PurchaseId, int64(1))

		// a change in place, whose answer never came
		answered := make(chan struct{})
		changing := newTestComputePlansSource(testComputeCatalog().testPaid("mini", "stripe"))
		changing.subscribeAnswer = func(plan string) (*sidecarComputePage, error) {
			<-answered
			return &sidecarComputePage{}, nil
		}
		third := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, changing)
		third.vc.Open(SidecarComputeSheetPlans, "enclave")
		third.vc.Proceed(third.ready(SidecarComputeActPlan).Button.OfferId)
		third.purchase(SidecarComputePurchaseChecking)
		third.settle()
		saved = third.saved()
		close(answered)
		fourth := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, changing, saved)
		connect.AssertEqual(t, fourth.purchase(SidecarComputePurchaseFailed).Purchase.MoneyMoved, SidecarComputeMoneyUnknown)
	})
}

// A page that expired was not paid when what is read ten minutes later does not
// show it. One paid at the last moment is on, and credits that no balance can
// show are left unknown.
func TestSidecarComputeExpiredPageIsReadBeforeItIsUnpaid(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			paid    bool
			credits bool
			state   string
			money   string
		}{
			{state: SidecarComputePurchaseNotPaid, money: SidecarComputeMoneyNo},
			{paid: true, state: SidecarComputePurchaseDone, money: SidecarComputeMoneyUnknown},
			{credits: true, state: SidecarComputePurchaseFailed, money: SidecarComputeMoneyUnknown},
		} {
			source := newTestComputePlansSource(testComputeCatalog())
			source.subscribeAnswer = testComputePageAnswer("https://checkout.example/plan")
			source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
				page, err := source.subscribeAnswer("")
				return page, nil, err
			}
			sheet, act := SidecarComputeSheetPlans, SidecarComputeActPlan
			if test.credits {
				source.amounts = nil
				sheet, act = SidecarComputeSheetCredits, SidecarComputeActCredits
			}
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.vc.Open(sheet, "enclave")
			holder.vc.Proceed(holder.ready(act).Button.OfferId)
			holder.purchase(SidecarComputePurchaseBrowser)
			if test.paid {
				source.set(func(source *testComputePlansSource) { source.catalog = testComputeCatalog().testPaid("mini", "stripe") })
			}
			time.Sleep(25 * time.Hour)
			connect.AssertEqual(t, holder.purchase(test.state).Purchase.MoneyMoved, test.money)
		}
	})
}

// The choices for an enclave come back after the app was closed, and anything
// else is ignored.
func TestSidecarComputeDraftSurvivesARestart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		first := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, testComputeEnclaveSource())
		first.openTask()
		first.vc.ChooseSeller("tee-b")
		first.ready(SidecarComputeActReview)
		saved := first.saved()
		second := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, testComputeEnclaveSource(), saved)
		second.vc.OpenEnclave(SidecarComputeSheetTask)
		snapshot := second.ready(SidecarComputeActReview)
		connect.AssertEqual(t, snapshot.Launch.Name, "studio")
		connect.AssertEqual(t, snapshot.Launch.Provider, "tee-b")
	})
}
