//go:build !ios_extension && !js

package sdk

// sidecar_team_plan_view_store_test.go -- a Team bought in an app's store. A browser
// has none.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// In a store's app the price is the store's own, no other is named, and three seats
// are sold for the network that is signed in. The proof is reported until the
// service took it, and then the store is told.
func TestSidecarTeamPlanBuysInAStore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.set(func(billing *sidecarTeamBilling) {
			billing.pros = []sidecarTeamPlanPro{{market: "stripe"}}
		})
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionPlay)
		defer view.Close()
		view.answerStore(map[string]string{testTeamPlanMonthProduct: "9,99 €", testTeamPlanYearProduct: "79,99 €"})
		view.SetSeats(9)
		page := view.shown()
		connect.AssertEqual(t, page.Terms.Len(), 2)
		connect.AssertEqual(t, page.Terms.Get(0).StorePrice, "9,99 €")
		connect.AssertEqual(t, page.Terms.Get(0).NanoUsd, int64(0))
		connect.AssertEqual(t, page.Button.StorePrice, "9,99 €")
		connect.AssertEqual(t, page.Button.NanoUsd, int64(0))
		connect.AssertEqual(t, page.BuySeats, int64(3))
		connect.AssertEqual(t, page.BuySeatsMost, int64(3))
		// what no store bills is billed somewhere else there, and who bills it isn't said
		testTeamPlanIs(t, testTeamPlanNotes(page), "becomes_team 0", "transfer_stops 0", "pro_beside 0 "+SidecarComputeMarketElsewhere)

		view.Proceed(page.Button.OfferId)
		handoff := view.take(SidecarComputeHandoffBuyInStore)
		connect.AssertEqual(t, handoff.ProductId, testTeamPlanMonthProduct)
		connect.AssertEqual(t, handoff.AccountId, testTeamNetworkId)
		testTeamPlanIs(t, source.made(), "create")
		view.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeCancelled)
		page = view.shown()
		connect.AssertEqual(t, page.Purchase.StateId, SidecarComputePurchaseNotPaid)
		connect.AssertEqual(t, page.Purchase.MoneyMoved, SidecarComputeMoneyNo)

		// the team is there now, and the second press goes through. The first report is
		// lost
		view.Proceed(page.Button.OfferId)
		handoff = view.take(SidecarComputeHandoffBuyInStore)
		testTeamPlanIs(t, source.made())
		source.stateLock.Lock()
		source.reportErr = errors.New("lost")
		source.stateLock.Unlock()
		view.ReportPurchase(nil, sidecarComputeMarketGooglePlay, "proof", testTeamPlanMonthProduct, "{}")
		view.HandoffDone(handoff.HandoffId, handoff.Kind, SidecarComputeOutcomeDone)
		view.wait()
		page = view.GetSnapshot()
		connect.AssertEqual(t, page.Purchase.StateId, SidecarComputePurchaseCrediting)
		connect.AssertEqual(t, page.Purchase.MoneyMoved, SidecarComputeMoneyYes)
		source.stateLock.Lock()
		source.reportErr, source.status, source.finalize = nil, PurchaseReportStatusCredited, SidecarComputeFinalizeAcknowledge
		source.stateLock.Unlock()
		page = view.shown()
		connect.AssertEqual(t, page.Purchase.StateId, SidecarComputePurchaseDone)
		connect.AssertEqual(t, page.Purchase.MoneyMoved, SidecarComputeMoneyYes)
		connect.AssertEqual(t, view.take(SidecarComputeHandoffAcknowledge).ProofId, "proof")
	})
}

// A Team's purchase of another network stays open in the store until the server holds
// it for that network, as a compute plan's does.
func TestSidecarTeamPlanLeavesAnotherNetworksPurchaseOpenUntilHeld(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.status, source.finalize = PurchaseReportStatusWrongNetwork, SidecarComputeFinalizeKeep
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionAppStore)
		defer view.Close()
		view.shown()
		view.ReportPurchase(nil, sidecarComputeMarketAppStore, "proof", testTeamPlanMonthProduct, "{}")
		page := view.shown()
		connect.AssertEqual(t, []string{page.Purchase.StateId, page.Purchase.MoneyMoved, page.Purchase.ErrorId},
			[]string{SidecarComputePurchaseFailed, SidecarComputeMoneyYes, SidecarComputeErrorPaidOtherNetwork})
		for _, handoff := range page.Handoffs.getAll() {
			connect.AssertEqual(t, handoff.ProofId, "")
		}
		source.stateLock.Lock()
		source.finalize = SidecarComputeFinalizeFinish
		source.stateLock.Unlock()
		// it was reported at once and after 1 s, 5 s and 30 s, and the page above took a
		// minute: the next report comes 5 min after the last
		time.Sleep(5 * time.Minute)
		connect.AssertEqual(t, view.take(SidecarComputeHandoffFinish).ProofId, "proof")
		connect.AssertEqual(t, view.shown().Purchase.ErrorId, SidecarComputeErrorPaidOtherNetwork)
	})
}

// A proof that comes while the store's own sheet has the page stopped is reported at
// the next start.
func TestSidecarTeamPlanReportsAProofAfterAStop(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPlanSource()
		source.status, source.finalize = PurchaseReportStatusCredited, SidecarComputeFinalizeAcknowledge
		view := openTestTeamPlanView(t, ownerCtx, source, ClientDistributionPlay)
		defer view.Close()
		view.shown()
		view.Stop()
		view.ReportPurchase(nil, sidecarComputeMarketGooglePlay, "proof", testTeamPlanMonthProduct, "{}")
		view.wait()
		testTeamPlanIs(t, source.made())
		view.Start()
		// the app hands over again what it still has
		view.ReportPurchase(nil, sidecarComputeMarketGooglePlay, "proof", testTeamPlanMonthProduct, "{}")
		connect.AssertEqual(t, view.take(SidecarComputeHandoffAcknowledge).ProofId, "proof")
		testTeamPlanIs(t, source.made(), "report "+sidecarComputeMarketGooglePlay+" {}")
	})
}
