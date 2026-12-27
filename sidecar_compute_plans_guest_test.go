//go:build !ios_extension && !js

package sdk

// A guest signs in before a payment, for every way to pay, and the same payment
// goes on by itself after it (UI-88): what was chosen is kept over the sign-in and
// a restart, and dropped by a cancel, another choice or another account.

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A source that opens a page for a plan and for a card, and an invoice for a coin.
func testComputeGuestSource() *testComputePlansSource {
	source := newTestComputePlansSource(testComputeCatalog())
	source.subscribeAnswer = testComputePageAnswer("https://checkout.example/plan")
	source.creditsAnswer = func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
		if method == sidecarComputeMethodCard {
			return &sidecarComputePage{url: "https://checkout.example/credits", expiresMillis: time.Now().Add(time.Hour).UnixMilli()}, nil, nil
		}
		return nil, &sidecarComputeInvoiceAnswer{
			intentId: "test", asset: method, quantity: credits / 5, network: "test", networkWarning: "test only",
			amount: "0.2", address: "fixture", expiresMillis: time.Now().Add(time.Hour).UnixMilli(),
		}, nil
	}
	return source
}

// A choice of the plan sheets, and what its payment is once it opened.
type testComputeGuestChoice struct {
	sheet   string
	plan    string
	credits int64
	method  string
	opens   string
}

var testComputeGuestChoices = []testComputeGuestChoice{
	{sheet: SidecarComputeSheetPlans, plan: "pro", opens: SidecarComputePurchaseBrowser},
	{sheet: SidecarComputeSheetCredits, credits: 35, method: sidecarComputeMethodCard, opens: SidecarComputePurchaseBrowser},
	{sheet: SidecarComputeSheetCredits, credits: 25, method: CryptoAssetTao, opens: SidecarComputePurchaseInvoice},
}

// Makes the choice as a guest, up to the sign-in that the press opens.
func (self *testComputePlansHolder) chooseAsGuest(choice testComputeGuestChoice) {
	self.t.Helper()
	self.vc.SetGuest(SidecarComputeGuestYes)
	self.vc.Open(choice.sheet, "model")
	act := SidecarComputeActPlan
	if choice.sheet == SidecarComputeSheetCredits {
		act = SidecarComputeActCredits
	}
	self.ready(act)
	if choice.plan != "" {
		self.vc.Choose(choice.plan)
	} else {
		self.vc.SetMethod(choice.method)
		self.vc.SetCredits(choice.credits)
	}
	self.settle()
	button := self.ready(act).Button
	// why is said before the press, beside the price
	connect.AssertEqual(self.t, button.SignInFirst, true)
	connect.AssertEqual(self.t, 0 < button.NanoUsd, true)
	self.vc.Proceed(button.OfferId)
	self.take(SidecarComputeHandoffAddSignIn)
	connect.AssertEqual(self.t, self.purchase(SidecarComputePurchaseSignIn).Purchase.MoneyMoved, SidecarComputeMoneyNo)
}

func (self *testComputePlansSource) asked() int {
	return self.counted("subscribe") + self.counted("credits")
}

// Nothing is asked of the service before the sign-in, and after it the payment
// opens once, with no second press.
func TestSidecarComputeGuestPaysAfterTheSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, choice := range testComputeGuestChoices {
			source := testComputeGuestSource()
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.chooseAsGuest(choice)
			time.Sleep(10 * time.Minute)
			connect.AssertEqual(t, source.asked(), 0)
			holder.vc.SetGuest(SidecarComputeGuestNo)
			snapshot := holder.purchase(choice.opens)
			connect.AssertEqual(t, []any{snapshot.Purchase.Plan, snapshot.Purchase.Credits, snapshot.Purchase.Method}, []any{choice.plan, choice.credits, choice.method})
			holder.vc.SetGuest(SidecarComputeGuestNo)
			sidecarViewSettle()
			connect.AssertEqual(t, source.asked(), 1)
		}
	})
}

// The app closes for the sign-in, or the page is loaded again: the sheet comes
// back with the choice, and the payment opens once the network is no guest's.
func TestSidecarComputeGuestsChoiceSurvivesARestart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, choice := range testComputeGuestChoices {
			source := testComputeGuestSource()
			first := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			first.chooseAsGuest(choice)
			saved := first.vc.SavedState()
			first.vc.Close()
			time.Sleep(5 * time.Minute)

			// signed in before the app was open again
			second := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
			snapshot := second.purchase(choice.opens)
			connect.AssertEqual(t, []any{snapshot.Sheet, snapshot.Purchase.Plan, snapshot.Purchase.Credits, snapshot.Purchase.Method},
				[]any{choice.sheet, choice.plan, choice.credits, choice.method})
			connect.AssertEqual(t, source.asked(), 1)
			second.vc.Close()

			// still a guest: the sign-in is there to open again
			third := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, "")
			third.vc.Stop()
			third.vc.SetGuest(SidecarComputeGuestYes)
			third.vc.RestoreState(saved)
			third.vc.Start()
			snapshot = third.ready(SidecarComputeActSignIn)
			connect.AssertEqual(t, snapshot.Purchase.State, SidecarComputePurchaseSignIn)
			connect.AssertEqual(t, source.asked(), 1)

			// half an hour later nothing opens by itself
			time.Sleep(time.Hour)
			later := reopenTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source, saved)
			sidecarViewSettle()
			snapshot = later.vc.GetSnapshot()
			connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Sheet}, []string{SidecarComputePurchaseNone, SidecarComputeSheetNone})
			connect.AssertEqual(t, source.asked(), 1)
		}
	})
}

// A cancel, a closed sheet, another choice or another account drops the payment:
// a sign-in after that opens nothing by itself.
func TestSidecarComputeGuestsPaymentIsDropped(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for name, drop := range map[string]func(holder *testComputePlansHolder){
			"canceled": func(holder *testComputePlansHolder) {
				holder.vc.HandoffDone(1, SidecarComputeHandoffAddSignIn, SidecarComputeOutcomeCancelled)
			},
			"dismissed": func(holder *testComputePlansHolder) {
				holder.vc.Dismiss()
			},
			"another plan": func(holder *testComputePlansHolder) {
				holder.vc.Choose("ultra")
			},
			"another account": func(holder *testComputePlansHolder) {
				holder.source.set(func(source *testComputePlansSource) {
					source.catalog = testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
						catalog.networkId = "network-b"
					})
				})
			},
		} {
			source := testComputeGuestSource()
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
			holder.chooseAsGuest(testComputeGuestChoices[0])
			drop(holder)
			holder.vc.SetGuest(SidecarComputeGuestNo)
			sidecarViewSettle()
			snapshot := holder.vc.GetSnapshot()
			if source.asked() != 0 || holder.vc.SavedState() != "" ||
				(snapshot.Purchase.State != SidecarComputePurchaseNone && snapshot.Purchase.State != SidecarComputePurchaseNotPaid) {
				t.Errorf("%s: %+v after %d requests", name, snapshot.Purchase, source.asked())
			}
		}
	})
}

// A price that moved while the person signed in is shown and not bought, and a
// read that failed leaves the choice for the next press.
func TestSidecarComputeGuestSeesANewPriceFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeGuestSource()
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.chooseAsGuest(testComputeGuestChoices[0])
		source.set(func(source *testComputePlansSource) {
			source.catalog = testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
				catalog.plan("pro").monthNanoUsd += 1_000_000_000
			})
		})
		holder.vc.SetGuest(SidecarComputeGuestNo)
		snapshot := holder.purchase(SidecarComputePurchaseFailed)
		connect.AssertEqual(t, []string{snapshot.Purchase.ErrorId, snapshot.Purchase.MoneyMoved, snapshot.ChosenPlan},
			[]string{SidecarComputeErrorOfferChanged, SidecarComputeMoneyNo, "pro"})
		connect.AssertEqual(t, source.asked(), 0)

		source = testComputeGuestSource()
		holder = openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.chooseAsGuest(testComputeGuestChoices[1])
		source.set(func(source *testComputePlansSource) { source.tiersErr = context.DeadlineExceeded })
		holder.vc.SetGuest(SidecarComputeGuestNo)
		connect.AssertEqual(t, holder.purchase(SidecarComputePurchaseFailed).Purchase.ErrorId, SidecarComputeErrorOffline)
		source.set(func(source *testComputePlansSource) { source.tiersErr = nil })
		snapshot = holder.ready(SidecarComputeActCredits)
		connect.AssertEqual(t, []any{snapshot.Credits, snapshot.CreditsMethod}, []any{int64(35), sidecarComputeMethodCard})
		holder.vc.Proceed(snapshot.Button.OfferId)
		holder.purchase(SidecarComputePurchaseBrowser)
		connect.AssertEqual(t, source.asked(), 1)
	})
}

// A guest that only the service knows of is asked for a sign-in too, and the
// app's word that it was added is enough to go on.
func TestSidecarComputeGuestTheServiceRefuses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testComputeGuestSource()
		opened := source.creditsAnswer
		refused := func(credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
			return nil, nil, &sidecarComputeActError{id: SidecarComputeErrorGuest, refused: true}
		}
		source.creditsAnswer = refused
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.vc.Open(SidecarComputeSheetCredits, "model")
		holder.vc.Proceed(holder.ready(SidecarComputeActCredits).Button.OfferId)
		snapshot := holder.ready(SidecarComputeActSignIn)
		connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Purchase.MoneyMoved}, []string{SidecarComputePurchaseSignIn, SidecarComputeMoneyNo})
		holder.vc.Proceed(snapshot.Button.OfferId)
		handoff := holder.take(SidecarComputeHandoffAddSignIn)
		source.set(func(source *testComputePlansSource) { source.creditsAnswer = opened })
		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffAddSignIn, SidecarComputeOutcomeDone)
		holder.purchase(SidecarComputePurchaseBrowser)
		connect.AssertEqual(t, source.counted("credits"), 2)
	})
}

// A store's sheet opens after the sign-in as well, at the price that was shown.
func TestSidecarComputeGuestBuysInTheStoreAfterTheSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog())
		first := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
		first.vc.SetGuest(SidecarComputeGuestYes)
		first.vc.Open(SidecarComputeSheetPlans, "enclave")
		first.answerStore()
		first.vc.Proceed(first.ready(SidecarComputeActPlan).Button.OfferId)
		first.take(SidecarComputeHandoffAddSignIn)
		saved := first.vc.SavedState()
		first.vc.Close()
		second := reopenTestComputePlans(ownerCtx, t, ClientDistributionPlay, source, saved)
		connect.AssertEqual(t, second.sellInStore().ProductId, "compute.mini.monthly")
	})
}
