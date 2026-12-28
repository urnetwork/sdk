//go:build !ios_extension && !js

package sdk

// Another monthly plan from the next renewal: what each build may do about it, that it
// is sent once and as the person saw it, that it can be changed again and taken back,
// and that a change a store has is told from a payment, also after the app ended.
// Every page, store and answer here is a fake's, and nothing can be paid.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/connect"
)

// As the service: a change holds where the plan still renews as the person saw it.
func (self *testComputePlansSource) changeAtRenewal(ctx context.Context, shown *sidecarComputeCatalog, plan string) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.counts["change"] += 1
	if self.changeErr != nil {
		return 0, self.changeErr
	}
	if self.catalog.paid().renewsTier() != shown.paid().renewsTier() {
		return 0, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	self.changes = append(self.changes, plan)
	self.catalog = self.catalog.testRenewsAs(plan)
	return self.catalog.paid().renewMillis(), nil
}

// The same plan in force, which renews as plan.
func (self *sidecarComputeCatalog) testRenewsAs(plan string) *sidecarComputeCatalog {
	next, period := *self, *self.period
	period.nextTier, period.nextStartMillis, period.state = "", 0, "active"
	if plan != period.tier {
		period.nextTier, period.nextStartMillis = plan, period.endMillis
	}
	next.period = &period
	return &next
}

func (self *testComputePlansSource) setCatalog(catalog *sidecarComputeCatalog) {
	self.set(func(source *testComputePlansSource) { source.catalog = catalog })
}

func (self *testComputePlansHolder) openChange() *SidecarComputeChange {
	self.t.Helper()
	self.vc.OpenChange()
	return self.await("the plan in force", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Change.Open && snapshot.Change.Shows }).Change
}

// Asks for plan as a person does, once its row shows the change, and answers the question once it can be sent. Before the
// plans are read there is no row, and nothing to ask.
func (self *testComputePlansHolder) askChange(plan string) *SidecarComputeChangeAsk {
	self.t.Helper()
	self.await("a row that changes to "+plan, func(snapshot *SidecarComputePlansSnapshot) bool {
		return slices.ContainsFunc(snapshot.Change.Rows.getAll(), func(row *SidecarComputeChangeRow) bool {
			return row.Plan.Plan == plan && row.AtRenewalId != ""
		})
	})
	self.vc.AskChange(plan)
	return self.await("a question about "+plan, func(snapshot *SidecarComputePlansSnapshot) bool {
		return snapshot.Change.Ask.Revision != "" && snapshot.Change.Ask.To.Plan == plan
	}).Change.Ask
}

func (self *testComputePlansHolder) changeState(askState string) *SidecarComputeChange {
	self.t.Helper()
	return self.await("a change that is "+askState, func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Change.Ask.State == askState }).Change
}

// Presses plan's change at Google Play up to its sheet.
func (self *testComputePlansHolder) openChangeSheet(plan string, owned string) *SidecarComputeHandoff {
	self.t.Helper()
	self.vc.OpenChange()
	self.answerStore()
	self.vc.SendChange(self.askChange(plan).Revision)
	self.answerStore(sidecarComputeStoreOwned{productId: "compute." + owned + ".monthly", accountId: testComputeNetworkId})
	return self.take(SidecarComputeHandoffBuyInStore)
}

// What each build may do about a plan that each market bills: change it here, or where
// to go. No build of a store names a card's page, and none sells pay as you go here.
func TestSidecarComputeChangeWhere(t *testing.T) {
	for distribution, direct := range testComputeBuilds {
		for _, market := range []string{"stripe", "app_store", "google_play"} {
			state := &sidecarComputePlansState{catalog: testComputeCatalog().testPaid("pro", market), build: sidecarComputeBuildOf(distribution, false)}
			state.storePrices = map[string]string{"compute.mini.monthly": "9,99 €", "compute.pro.monthly": "19,99 €", "compute.ultra.monthly": "59,99 €"}
			change := state.changeShown()
			want := SidecarComputeChangeElsewhere
			switch {
			case market == "app_store":
				want = SidecarComputeChangeInAppStore
			case market == "google_play" && distribution == ClientDistributionPlay, market == "stripe" && direct:
				want = SidecarComputeChangeHere
			case market == "google_play":
				want = SidecarComputeChangeInPlay
			}
			connect.AssertEqual(t, []string{distribution, market, change.WhereId}, []string{distribution, market, want})
			for _, row := range change.Rows.getAll() {
				connect.AssertEqual(t, row.AtRenewalId != "", want == SidecarComputeChangeHere && row.Plan.Plan != "pro")
				// with no button there is a reason
				connect.AssertEqual(t, row.CanNow || row.AtRenewalId != "" || row.ReasonId != "", true)
				if row.CanNow {
					connect.AssertEqual(t, row.Plan.Plan, "ultra")
				}
			}
		}
	}
	// nothing is paid for monthly, so nothing is changed
	state := &sidecarComputePlansState{catalog: testComputeCatalog(), build: testComputeDirect}
	connect.AssertEqual(t, state.changeShown().Shows, false)
	// set to end in Google Play, it is renewed at its page there
	ending := testComputeCatalog().testPaid("pro", "google_play")
	ending.period.state = sidecarComputePeriodEnding
	state = &sidecarComputePlansState{catalog: ending, build: testComputePlay}
	connect.AssertEqual(t, []string{state.changeShown().WhereId, state.changeShown().ManageMarket}, []string{SidecarComputeChangeInPlayPage, "google_play"})
}

// The rows by what holds: a plan that renews anyway has no change, a larger one only
// while plans are sold and to one who may buy, and the plan in force can always be gone
// back to.
func TestSidecarComputeChangeRows(t *testing.T) {
	pro := testComputeCatalog().testPaid("pro", "stripe")
	for _, test := range []struct {
		name    string
		catalog *sidecarComputeCatalog
		edit    func(catalog *sidecarComputeCatalog)
		// by row, what the change does, and why there is none
		kinds   []string
		reasons []string
	}{
		{name: "in force", catalog: pro, kinds: []string{SidecarComputeChangeToOther, "", SidecarComputeChangeToOther}, reasons: []string{"", SidecarComputeReasonCurrentPlan, ""}},
		{name: "a change waits", catalog: pro.testRenewsAs("mini"), kinds: []string{"", SidecarComputeChangeKeep, SidecarComputeChangeToOther}, reasons: []string{SidecarComputeReasonCurrentPlan, "", ""}},
		{name: "none is sold", catalog: pro.testRenewsAs("ultra"), edit: func(catalog *sidecarComputeCatalog) { catalog.salesOpen = false },
			kinds: []string{SidecarComputeChangeToOther, SidecarComputeChangeKeep, ""}, reasons: []string{"", "", SidecarComputeReasonCurrentPlan}},
		{name: "none is sold and none waits", catalog: pro, edit: func(catalog *sidecarComputeCatalog) { catalog.salesOpen = false },
			kinds: []string{SidecarComputeChangeToOther, "", ""}, reasons: []string{"", SidecarComputeReasonCurrentPlan, SidecarComputeReasonPlansClosed}},
		{name: "a member", catalog: pro, edit: func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false },
			kinds: []string{"", "", ""}, reasons: []string{SidecarComputeReasonMayNotBuy, SidecarComputeReasonMayNotBuy, SidecarComputeReasonMayNotBuy}},
		{name: "it ends", catalog: pro.testRenewsAs("pro"), edit: func(catalog *sidecarComputeCatalog) { catalog.period.state = sidecarComputePeriodEnding },
			kinds: []string{SidecarComputeChangeToOther, SidecarComputeChangeRenew, SidecarComputeChangeToOther}, reasons: []string{"", "", ""}},
	} {
		catalog := test.catalog
		if test.edit != nil {
			catalog = catalog.testWith(test.edit)
		}
		kinds, reasons := []string{}, []string{}
		for _, plan := range sidecarComputeTiers {
			kind, reason := catalog.atRenewal(testComputeDirect, plan)
			kinds, reasons = append(kinds, kind), append(reasons, reason)
		}
		connect.AssertEqual(t, append([]string{test.name}, kinds...), append([]string{test.name}, test.kinds...))
		connect.AssertEqual(t, append([]string{test.name}, reasons...), append([]string{test.name}, test.reasons...))
	}
}

// A change is asked about with both plans and the date, sent once however often it is
// pressed, said again afterwards with the date, and then shown as what waits. It is
// changed again and taken back in the same way. No page opens.
func TestSidecarComputeChangeFromTheRenewal(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog().testPaid("pro", "stripe"))
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		change := holder.openChange()
		connect.AssertEqual(t, []any{change.State, change.Plan.Plan, change.EndMillis, change.WhereId}, []any{SidecarComputeChangeRenews, "pro", int64(25), SidecarComputeChangeHere})
		for _, step := range []struct {
			plan   string
			asks   string
			leaves string
			says   string
			state  string
		}{
			{plan: "mini", asks: SidecarComputeChangeLineChange, says: SidecarComputeChangeLineChanged, state: SidecarComputeChangeWaits},
			{plan: "ultra", asks: SidecarComputeChangeLineChangeInstead, leaves: "mini", says: SidecarComputeChangeLineChanged, state: SidecarComputeChangeWaits},
			{plan: "pro", asks: SidecarComputeChangeLineKeep, leaves: "ultra", says: SidecarComputeChangeLineKept, state: SidecarComputeChangeRenews},
		} {
			ask := holder.askChange(step.plan)
			connect.AssertEqual(t, []any{ask.LineId, ask.From.Plan, ask.To.Plan, ask.StartMillis}, []any{step.asks, "pro", step.plan, int64(25)})
			connect.AssertEqual(t, ask.Leaves != nil, step.leaves != "")
			if ask.Leaves != nil {
				connect.AssertEqual(t, ask.Leaves.Plan, step.leaves)
			}
			for range 3 {
				holder.vc.SendChange(ask.Revision)
			}
			done := holder.changeState(SidecarComputeActionDone)
			connect.AssertEqual(t, []any{done.Ask.LineId, done.Ask.To.Plan, done.Ask.StartMillis, done.Ask.Revision}, []any{step.says, step.plan, int64(25), ""})
			shown := holder.await("what holds now", func(snapshot *SidecarComputePlansSnapshot) bool {
				return snapshot.Change.State == step.state && (snapshot.Change.Next == nil || snapshot.Change.Next.Plan == step.plan)
			}).Change
			connect.AssertEqual(t, shown.Next != nil, step.state == SidecarComputeChangeWaits)
		}
		connect.AssertEqual(t, source.changes, []string{"mini", "ultra", "pro"})
		connect.AssertEqual(t, []int{source.counted("change"), source.counted("subscribe"), holder.vc.GetSnapshot().Handoffs.Len()}, []int{3, 0, 0})
	})
}

// What the person didn't see isn't sent: a plan that moved since, in this window or in
// another, and an old question. A refusal says why, and one the service makes is
// nothing that was charged.
func TestSidecarComputeChangeSendsWhatWasSeen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog().testPaid("pro", "stripe"))
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionAndroidDirect, source)
		holder.openChange()
		first := holder.askChange("mini")
		holder.vc.SendChange("something else")
		connect.AssertEqual(t, holder.changeState(SidecarComputeActionFailed).Ask.ErrorId, SidecarComputeErrorOfferChanged)
		connect.AssertEqual(t, source.counted("change"), 0)

		// another device changed it: the service refuses, and the question has what holds
		source.setCatalog(testComputeCatalog().testPaid("pro", "stripe").testRenewsAs("ultra"))
		holder.vc.SendChange(first.Revision)
		failed := holder.changeState(SidecarComputeActionFailed)
		connect.AssertEqual(t, []any{failed.Ask.ErrorId, len(source.changes)}, []any{SidecarComputeErrorOfferChanged, 0})
		again := holder.await("the change that another device made", func(snapshot *SidecarComputePlansSnapshot) bool {
			return snapshot.Change.Ask.Leaves != nil && snapshot.Change.Ask.Revision != ""
		}).Change.Ask
		connect.AssertEqual(t, []any{again.Leaves.Plan, again.Revision != first.Revision}, []any{"ultra", true})
		holder.vc.SendChange(again.Revision)
		holder.changeState(SidecarComputeActionDone)
		connect.AssertEqual(t, source.changes, []string{"mini"})

		source.set(func(source *testComputePlansSource) {
			source.changeErr = &sidecarComputeActError{id: SidecarComputeErrorPlanPayer, refused: true}
		})
		holder.vc.SendChange(holder.askChange("pro").Revision)
		connect.AssertEqual(t, holder.changeState(SidecarComputeActionFailed).Ask.ErrorId, SidecarComputeErrorPlanPayer)
		connect.AssertEqual(t, source.changes, []string{"mini"})
	})
}

// An answer that was lost is neither a yes nor a no. What is read next says which: the
// change shows as made once the service has it, and it is never sent by itself again.
func TestSidecarComputeChangeOutlastsALostAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestComputePlansSource(testComputeCatalog().testPaid("pro", "stripe"))
		source.changeErr = errors.New("the line went away")
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionLinux, source)
		holder.openChange()
		holder.vc.SendChange(holder.askChange("mini").Revision)
		connect.AssertEqual(t, holder.changeState(SidecarComputeActionUnknown).Ask.ErrorId, SidecarComputeErrorUnanswered)
		source.setCatalog(testComputeCatalog().testPaid("pro", "stripe").testRenewsAs("mini"))
		holder.vc.Refresh()
		done := holder.changeState(SidecarComputeActionDone)
		connect.AssertEqual(t, []any{done.Ask.LineId, done.Ask.StartMillis, source.counted("change")}, []any{SidecarComputeChangeLineChanged, int64(25), 1})
	})
}

// Where only the account's own sign-in buys, the change asks for it first and goes on to
// its question after it, not to the change.
func TestSidecarComputeChangeAsksForTheAccount(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		// what is read says whether the account is first, as long as this device holds no sign-in of it
		catalog := func(accountFirst bool) *sidecarComputeCatalog {
			return testComputeCatalog().testPaid("pro", "stripe").testWith(func(catalog *sidecarComputeCatalog) {
				catalog.buysSignedIn, catalog.accountFirst = true, accountFirst
			})
		}
		source := newTestComputePlansSource(catalog(true))
		source.noAccountSignIn = true
		holder := openTestComputePlans(ownerCtx, t, ClientDistributionWindows, source)
		connect.AssertEqual(t, holder.openChange().AccountSignInFirst, true)
		holder.vc.AskChange("mini")
		handoff := holder.take(SidecarComputeHandoffAccountSignIn)
		connect.AssertEqual(t, holder.vc.GetSnapshot().Change.Ask.Kind, "")
		source.set(func(source *testComputePlansSource) { source.noAccountSignIn, source.catalog = false, catalog(false) })
		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffAccountSignIn, SidecarComputeOutcomeDone)
		ask := holder.await("the question after the sign-in", func(snapshot *SidecarComputePlansSnapshot) bool { return snapshot.Change.Ask.Revision != "" }).Change.Ask
		connect.AssertEqual(t, []any{ask.To.Plan, source.counted("change")}, []any{"mini", 0})
	})
}

// At Google Play a change is made in the store's sheet, to the subscription that the
// account holds, in the store's price and by the store's mode that charges nothing now. Its
// proof is no payment's: no sheet says that something was paid.
func TestSidecarComputeChangeInGooglePlay(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, test := range []struct {
			name    string
			catalog *sidecarComputeCatalog
			plan    string
			mode    string
			says    string
		}{
			{name: "a smaller plan", catalog: testComputeCatalog().testPaid("pro", "google_play"), plan: "mini", mode: SidecarComputeReplaceAtRenewal, says: SidecarComputeChangeLineChanged},
			{name: "a larger plan", catalog: testComputeCatalog().testPaid("pro", "google_play"), plan: "ultra", mode: SidecarComputeReplaceAtRenewal, says: SidecarComputeChangeLineChanged},
			{name: "taken back", catalog: testComputeCatalog().testPaid("pro", "google_play").testRenewsAs("mini"), plan: "pro", mode: SidecarComputeReplaceKeepDate, says: SidecarComputeChangeLineKept},
		} {
			source := newTestComputePlansSource(test.catalog)
			source.reportAnswer = func(report int) (status string, finalize string, err error) {
				source.setCatalog(test.catalog.testRenewsAs(test.plan))
				return PurchaseReportStatusAlreadyCredited, SidecarComputeHandoffAcknowledge, nil
			}
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			handoff := holder.openChangeSheet(test.plan, "pro")
			connect.AssertEqual(t, []string{test.name, handoff.ProductId, handoff.ReplaceProductId, handoff.ReplaceMode, handoff.AccountId},
				[]string{test.name, "compute." + test.plan + ".monthly", "compute.pro.monthly", test.mode, testComputeNetworkId})
			connect.AssertEqual(t, holder.vc.GetSnapshot().Change.Ask.To.StorePrice, test.plan+" 9,99 €")
			holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffBuyInStore, SidecarComputeOutcomeDone)
			holder.vc.ReportPurchase(nil, "google_play", "proof-1", "compute."+test.plan+".monthly", "{}")
			connect.AssertEqual(t, holder.take(SidecarComputeHandoffAcknowledge).ProofId, "proof-1")
			done := holder.changeState(SidecarComputeActionDone)
			connect.AssertEqual(t, []string{test.name, done.Ask.LineId}, []string{test.name, test.says})
			connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseNone)
			connect.AssertEqual(t, source.counted("change"), 0)
			connect.AssertEqual(t, strings.Contains(holder.saved(), sidecarKeptChange), false)
		}
	})
}

// The store's sheet was closed, failed, or waits for another person's yes; and an
// account that holds no such subscription, or a pending one, opens no sheet.
func TestSidecarComputeChangeInGooglePlayNotMade(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		pro := testComputeCatalog().testPaid("pro", "google_play")
		for _, test := range []struct {
			outcome string
			state   string
			errorId string
			lineId  string
		}{
			{outcome: SidecarComputeOutcomeCancelled, state: SidecarComputeActionNone, lineId: SidecarComputeChangeLineChange},
			{outcome: SidecarComputeOutcomeFailed, state: SidecarComputeActionFailed, errorId: SidecarComputeErrorStore, lineId: SidecarComputeChangeLineChange},
			{outcome: SidecarComputeOutcomePending, state: SidecarComputeActionUnknown, errorId: SidecarComputeErrorStorePending, lineId: SidecarComputeChangeLineStoreAsksOthers},
			{outcome: SidecarComputeOutcomeDone, state: SidecarComputeActionUnknown, lineId: SidecarComputeChangeLineStoreHasIt},
		} {
			source := newTestComputePlansSource(pro)
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			handoff := holder.openChangeSheet("mini", "pro")
			holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffBuyInStore, test.outcome)
			ask := holder.changeState(test.state).Ask
			connect.AssertEqual(t, []string{test.outcome, ask.ErrorId, ask.LineId}, []string{test.outcome, test.errorId, test.lineId})
			// what a store may still have is kept, and what it doesn't isn't
			connect.AssertEqual(t, []any{test.outcome, strings.Contains(holder.saved(), sidecarKeptChange)}, []any{test.outcome, test.state == SidecarComputeActionUnknown})
			connect.AssertEqual(t, holder.vc.GetSnapshot().Purchase.State, SidecarComputePurchaseNone)
		}
		for _, owned := range [][]sidecarComputeStoreOwned{nil, {{productId: "compute.pro.monthly", accountId: "another-network"}}} {
			source := newTestComputePlansSource(pro)
			holder := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, source)
			holder.vc.OpenChange()
			holder.answerStore()
			holder.vc.SendChange(holder.askChange("mini").Revision)
			holder.answerStore(owned...)
			connect.AssertEqual(t, holder.changeState(SidecarComputeActionFailed).Ask.ErrorId != "", true)
			connect.AssertEqual(t, slices.ContainsFunc(holder.vc.GetSnapshot().Handoffs.getAll(), func(handoff *SidecarComputeHandoff) bool {
				return handoff.Kind == SidecarComputeHandoffBuyInStore
			}), false)
		}
	})
}

// The app ended while Google Play had the change: the proof that comes at the next start
// is still the change's, so nobody is told of a payment that wasn't one. What was kept
// goes once the service has it, and says nothing in another network.
func TestSidecarComputeChangeOutlastsTheApp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		pro := testComputeCatalog().testPaid("pro", "google_play")
		first := openTestComputePlans(ownerCtx, t, ClientDistributionPlay, newTestComputePlansSource(pro))
		first.openChangeSheet("mini", "pro")
		saved := first.saved()
		connect.AssertEqual(t, strings.Contains(saved, sidecarKeptChange), true)

		source := newTestComputePlansSource(pro)
		source.reportAnswer = func(report int) (status string, finalize string, err error) {
			source.setCatalog(pro.testRenewsAs("mini"))
			return PurchaseReportStatusAlreadyCredited, SidecarComputeHandoffAcknowledge, nil
		}
		second := reopenTestComputePlans(ownerCtx, t, ClientDistributionPlay, source, saved)
		connect.AssertEqual(t, second.saved(), saved)
		second.vc.ReportPurchase(nil, "google_play", "proof-1", "compute.mini.monthly", "{}")
		connect.AssertEqual(t, second.take(SidecarComputeHandoffAcknowledge).ProofId, "proof-1")
		synctest.Wait()
		snapshot := second.vc.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.Purchase.State, snapshot.Sheet}, []string{SidecarComputePurchaseNone, SidecarComputeSheetNone})
		connect.AssertEqual(t, second.saved(), "")
		connect.AssertEqual(t, second.openChange().Next.Plan, "mini")
	})
}
