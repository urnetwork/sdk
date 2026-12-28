//go:build !ios_extension && !js

package sdk

// Pay as you go: what each build may do about it, that nothing is on or off before
// the service says so, and that an amount is only sent as the person saw it. Every
// page and answer here is a fake's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Every build there is, and whether it is sold by us, where a link to a card's page
// is allowed.
var testComputeBuilds = map[string]bool{
	ClientDistributionPlay:          false,
	ClientDistributionAppStore:      false,
	ClientDistributionMacDirect:     true,
	ClientDistributionAndroidDirect: true,
	ClientDistributionSolanaDapp:    true,
	ClientDistributionEthosDapp:     true,
	ClientDistributionWindows:       true,
	ClientDistributionLinux:         true,
	ClientDistributionLinuxAppimage: true,
	ClientDistributionLinuxFlatpak:  true,
	ClientDistributionWeb:           true,
}

func (self *testComputePlansSource) paygo(ctx context.Context) (*sidecarComputePaygoMeter, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.paygoErr != nil {
		return nil, self.paygoErr
	}
	meter := self.paygoMeter
	return &meter, nil
}

func (self *testComputePlansSource) setPaygo(ctx context.Context, limits *sidecarComputePaygoLimits) (string, error) {
	self.stateLock.Lock()
	change, checkoutUrl := "off", ""
	if limits != nil {
		change = fmt.Sprintf("on %d %d %d", limits.thresholdNanoUsd, limits.billAtNanoUsd, limits.capNanoUsd)
		checkoutUrl = "https://checkout.stripe.com/c/pay/test"
	}
	self.paygoChanges = append(self.paygoChanges, change)
	delay := self.paygoDelay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return "", err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.paygoSetErr != nil {
		return "", self.paygoSetErr
	}
	return checkoutUrl, nil
}

func (self *testComputePlansSource) paygoMoved() {
	self.count("paygo_moved")
}

func newTestPaygoSource(state string) *testComputePlansSource {
	source := newTestComputePlansSource(testComputeCatalog())
	source.paygoMeter = sidecarComputePaygoMeter{
		state: state, limits: sidecarComputePaygoLimits{thresholdNanoUsd: 5_000_000_000, billAtNanoUsd: 50_000_000_000, capNanoUsd: 200_000_000_000},
		blockNanoUsd: 5_000_000_000, addedNanoUsd: 35_000_000_000, mayManage: true, salesOpen: true,
		firstBillAtNanoUsd: 50_000_000_000, thresholdMaxNanoUsd: 500_000_000_000,
	}
	return source
}

// Opens pay as you go in a build, with the service's answer on whether an app may
// change it.
func openTestPaygo(ctx context.Context, t *testing.T, distribution string, inApps bool, source *testComputePlansSource) *testComputePlansHolder {
	t.Helper()
	holder := openTestComputePlans(ctx, t, distribution, source)
	holder.vc.do(func() { holder.vc.settings.PaygoInApps = inApps })
	holder.vc.SetBuild(distribution, false)
	holder.vc.OpenPaygo()
	sidecarViewSettle()
	return holder
}

func (self *testComputePlansHolder) paygo() *SidecarComputePaygo {
	return self.vc.GetSnapshot().Paygo
}

// What each build may do, while the service takes the change from ur.io's page
// alone and if it took it from an app too. A store's build never names a place to
// turn it on.
func TestSidecarComputePaygoByBuild(t *testing.T) {
	type may struct {
		on, off, billing bool
		webId            string
	}
	// the service takes it from an app too (paygoOrigin in the server's api)
	connect.AssertEqual(t, defaultSidecarComputePlansSettings().PaygoInApps, true)
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for distribution, direct := range testComputeBuilds {
			for _, inApps := range []bool{false, true} {
				want := may{billing: direct}
				switch {
				case distribution == ClientDistributionWeb, direct && inApps:
					want.on, want.off = true, true
				case direct:
					want.webId = SidecarComputeWebCompute
				default:
					want.off = inApps
				}
				source := newTestPaygoSource(SidecarComputePaygoOn)
				holder := openTestPaygo(ownerCtx, t, distribution, inApps, source)
				paygo := holder.paygo()
				connect.AssertEqual(t, []any{distribution, inApps, may{on: paygo.CanTurnOn, off: paygo.CanTurnOff, billing: paygo.CanOpenBilling, webId: paygo.WebId}},
					[]any{distribution, inApps, want})
				connect.AssertEqual(t, []any{paygo.State, paygo.AddedNanoUsd, paygo.CapNanoUsd}, []any{SidecarComputePaygoOn, int64(35_000_000_000), int64(200_000_000_000)})
				connect.AssertEqual(t, []any{distribution, paygo.ShowsOff, paygo.ShowsTerms}, []any{distribution, direct, direct})

				// what it may not do does nothing, whatever an app asks
				holder.vc.AskPaygo(SidecarComputePaygoOn)
				sidecarViewSettle()
				connect.AssertEqual(t, holder.paygo().Ask.Kind == SidecarComputePaygoOn, want.on)
				holder.vc.AskPaygo("")
				holder.vc.AskPaygo(SidecarComputePaygoOff)
				sidecarViewSettle()
				connect.AssertEqual(t, holder.paygo().Ask.Kind == SidecarComputePaygoOff, want.off)
				holder.vc.OpenPaygoWeb()
				holder.vc.OpenBilling()
				sidecarViewSettle()
				if want.webId == "" && !want.billing {
					connect.AssertEqual(t, holder.vc.GetSnapshot().Handoffs.Len(), 0)
				}
				connect.AssertEqual(t, source.counted("manage") == 1, want.billing)
			}
		}
		// a build that this version doesn't know sells nothing and names nothing
		paygo := openTestPaygo(ownerCtx, t, "a later one", true, newTestPaygoSource(SidecarComputePaygoOn)).paygo()
		connect.AssertEqual(t, []any{paygo.State, paygo.CanTurnOn, paygo.CanTurnOff, paygo.CanOpenBilling, paygo.WebId, paygo.ReasonId, paygo.ShowsOff}, []any{SidecarComputePaygoOn, false, false, false, "", "", false})
	})
}

// Each store has one switch for what its build has of pay as you go. Whatever it says,
// and whatever the service allows, such a build never turns it on and never opens or
// names a place for that or for paying it: it is how the build reached the device that
// decides, and no setting.
func TestSidecarComputePaygoInAStoresBuild(t *testing.T) {
	connect.AssertEqual(t, sidecarComputeBuildOf(ClientDistributionPlay, false).storePaygo, sidecarComputePaygoInPlay)
	connect.AssertEqual(t, sidecarComputeBuildOf(ClientDistributionAppStore, false).storePaygo, sidecarComputePaygoInAppStore)
	switches := []sidecarComputeStorePaygo{sidecarComputeStorePaygoNone, sidecarComputeStorePaygoState, sidecarComputeStorePaygoStateAndOff}
	states := []string{SidecarComputePaygoOff, SidecarComputePaygoOn, SidecarComputePaygoSuspended}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, distribution := range []string{ClientDistributionPlay, ClientDistributionAppStore} {
			for _, storePaygo := range switches {
				for _, state := range states {
					for _, inApps := range []bool{false, true} {
						source := newTestPaygoSource(state)
						holder := openTestPaygo(ownerCtx, t, distribution, inApps, source)
						holder.vc.do(func() {
							holder.vc.change(func(state *sidecarComputePlansState) { state.build.storePaygo = storePaygo })
						})
						sidecarViewSettle()
						paygo, name := holder.paygo(), fmt.Sprint(distribution, storePaygo, state, inApps)
						shows, added := state, int64(35_000_000_000)
						if storePaygo == sidecarComputeStorePaygoNone {
							shows, added = "", 0
						}
						off := inApps && state != SidecarComputePaygoOff && storePaygo == sidecarComputeStorePaygoStateAndOff
						connect.AssertEqual(t, []any{name, paygo.State, paygo.AddedNanoUsd, paygo.CanTurnOff}, []any{name, shows, added, off})
						// and never what a block of it costs
						connect.AssertEqual(t, []any{name, paygo.BlockNanoUsd}, []any{name, int64(0)})
						connect.AssertEqual(t, []any{name, paygo.CanTurnOn, paygo.CanOpenBilling, paygo.WebId, paygo.ReasonId, paygo.ShowsOff, paygo.ShowsTerms},
							[]any{name, false, false, "", "", false, false})
						holder.vc.AskPaygo(SidecarComputePaygoOn)
						holder.vc.SetPaygoLimit(SidecarComputePaygoCap, "900")
						sidecarViewSettle()
						holder.vc.SendPaygo(holder.paygo().Ask.Revision)
						holder.vc.OpenPaygoWeb()
						holder.vc.OpenBilling()
						sidecarViewSettle()
						connect.AssertEqual(t, []any{name, holder.paygo().Ask.Kind, holder.vc.GetSnapshot().Handoffs.Len(), len(source.paygoChanges), source.counted("manage")},
							[]any{name, "", 0, 0, 0})
					}
				}
			}
		}
	})
}

// What a store's build is told of plans that a card pays, and of pay as you go: no
// address, and not that it was our checkout. One of ours is told both.
func TestSidecarComputeAStoresBuildNamesNoOtherWayToPay(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for distribution, direct := range testComputeBuilds {
			says := func(what string, snapshot any) {
				t.Helper()
				word, err := json.Marshal(snapshot)
				if err != nil {
					t.Fatal(err)
				}
				for _, names := range []string{"stripe", "ur.io", "https:", "on_web"} {
					if strings.Contains(string(word), names) && !direct {
						t.Errorf("%s: %s names %q", distribution, what, names)
					}
				}
				if direct != strings.Contains(string(word), "stripe") || direct == strings.Contains(string(word), SidecarComputeMarketElsewhere) {
					t.Errorf("%s: who bills it isn't told as it should be by %s: %s", distribution, what, word)
				}
			}
			catalog := testComputeCatalog().testPaid("mini", sidecarComputeMarketStripe)
			catalog.paygo = &sidecarComputePaygo{state: SidecarComputePaygoOn, capNanoUsd: 200_000_000_000, blockNanoUsd: 5_000_000_000, periodAddedNanoUsd: 5_000_000_000}
			source := newTestPaygoSource(SidecarComputePaygoOn)
			source.catalog = catalog
			holder := openTestPaygo(ownerCtx, t, distribution, true, source)
			holder.vc.Open(SidecarComputeSheetPlans, "enclave")
			sidecarViewSettle()
			says("the plans", holder.vc.GetSnapshot())
			page := &sidecarComputeViewState{catalog: catalog, build: sidecarComputeBuildOf(distribution, false)}
			says("the balance", page.snapshot(1))
			block := int64(0)
			if direct {
				block = 5_000_000_000
			}
			connect.AssertEqual(t, []any{page.snapshot(1).PaygoAddedNanoUsd, page.snapshot(1).PaygoCapNanoUsd, page.snapshot(1).PaygoBlockNanoUsd},
				[]any{int64(5_000_000_000), int64(200_000_000_000), block})
			connect.AssertEqual(t, 0 < holder.paygo().BlockNanoUsd, direct)

			team := newTestTeamPlanSource()
			team.set(func(billing *sidecarTeamBilling) {
				testTeamPlanOn("stripe", sidecarTeamPlanSeats{paid: 5, used: 3, next: 5, least: 3, most: 1000})(billing)
				billing.paymentDue = true
			})
			view := openTestTeamPlanView(t, ownerCtx, team, distribution)
			says("the Team's plan", view.shown())
			view.Close()
		}
		// the balance's page keeps to the same switch
		page := &sidecarComputeViewState{catalog: testComputeCatalog(), build: sidecarComputeBuildOf(ClientDistributionPlay, false)}
		page.catalog.paygo = &sidecarComputePaygo{state: SidecarComputePaygoOn, blockNanoUsd: 5_000_000_000}
		page.build.storePaygo = sidecarComputeStorePaygoNone
		connect.AssertEqual(t, []any{page.snapshot(1).PaygoState, page.snapshot(1).PaygoBlockNanoUsd}, []any{"", int64(0)})
	})
}

// Who may not manage it, or can't while nothing is sold or an invoice is unpaid.
func TestSidecarComputePaygoSaysWhyNot(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		is := func(distribution string, inApps bool, state string, change func(meter *sidecarComputePaygoMeter), want ...any) {
			t.Helper()
			source := newTestPaygoSource(state)
			change(&source.paygoMeter)
			paygo := openTestPaygo(ownerCtx, t, distribution, inApps, source).paygo()
			connect.AssertEqual(t, []any{paygo.CanTurnOn, paygo.CanTurnOff, paygo.WebId, paygo.ReasonId, paygo.CanOpenBilling}, want)
		}
		member := func(meter *sidecarComputePaygoMeter) { meter.mayManage = false }
		closed := func(meter *sidecarComputePaygoMeter) { meter.salesOpen = false }
		same := func(meter *sidecarComputePaygoMeter) {}
		linux, play := ClientDistributionLinux, ClientDistributionPlay
		is(linux, true, SidecarComputePaygoOff, member, false, false, "", SidecarComputeErrorMayNotBuy, false)
		is(linux, false, SidecarComputePaygoOff, member, false, false, "", SidecarComputeErrorMayNotBuy, false)
		is(play, false, SidecarComputePaygoOn, member, false, false, "", "", false)
		is(linux, true, SidecarComputePaygoOff, closed, false, false, "", SidecarComputeErrorSalesClosed, true)
		is(linux, true, SidecarComputePaygoOn, closed, false, true, "", SidecarComputeErrorSalesClosed, true)
		is(linux, false, SidecarComputePaygoOff, closed, false, false, "", SidecarComputeErrorSalesClosed, true)
		is(play, true, SidecarComputePaygoOn, closed, false, true, "", "", false)
		// an unpaid invoice is paid on the card company's page, and off still works
		is(linux, true, SidecarComputePaygoSuspended, same, false, true, "", "", true)
		is(linux, false, SidecarComputePaygoSuspended, same, false, false, SidecarComputeWebCompute, "", true)
		is(play, true, SidecarComputePaygoSuspended, same, false, true, "", "", false)
		is(play, true, SidecarComputePaygoOff, same, false, false, "", "", false)
	})
}

// The limits are checked by the service's own rules before anything is sent.
func TestSidecarComputePaygoLimits(t *testing.T) {
	const threshold, billAt, cap = SidecarComputePaygoThreshold, SidecarComputePaygoBillAt, SidecarComputePaygoCap
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPaygoSource(SidecarComputePaygoOff)
		holder := openTestPaygo(ownerCtx, t, ClientDistributionLinux, true, source)
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		sidecarViewSettle()
		ask := holder.paygo().Ask
		connect.AssertEqual(t, []any{ask.ThresholdText, ask.BillAtText, ask.CapText, ask.LimitId, ask.Revision != ""}, []any{"5", "50", "200", "", true})
		begun := []string{threshold, "5", billAt, "50", cap, "200"}
		for _, test := range []struct {
			limit, text, limitId, reasonId string
			nanoUsd                        int64
		}{
			{threshold, "", threshold, SidecarComputePaygoLimitAmount, 0},
			{threshold, "0", threshold, SidecarComputePaygoLimitAmount, 0},
			{threshold, "-5", threshold, SidecarComputePaygoLimitAmount, 0},
			{threshold, "1,000", threshold, SidecarComputePaygoLimitAmount, 0},
			{threshold, "500", "", "", 0},
			{threshold, "500.01", threshold, SidecarComputePaygoLimitMax, 500_000_000_000},
			{threshold, "2,5", "", "", 0},
			{billAt, "12", billAt, SidecarComputePaygoLimitStep, 5_000_000_000},
			{billAt, "55", billAt, SidecarComputePaygoLimitFirst, 50_000_000_000},
			{billAt, "x", billAt, SidecarComputePaygoLimitAmount, 0},
			{cap, "36", cap, SidecarComputePaygoLimitStep, 5_000_000_000},
			{cap, "30", cap, SidecarComputePaygoLimitAdded, 35_000_000_000},
			{cap, "35", "", "", 0},
		} {
			for i := 0; i < len(begun); i += 2 {
				holder.vc.SetPaygoLimit(begun[i], begun[i+1])
			}
			holder.vc.SetPaygoLimit(test.limit, test.text)
			sidecarViewSettle()
			ask := holder.paygo().Ask
			connect.AssertEqual(t, []any{test.limit, test.text, ask.LimitId, ask.LimitReasonId, ask.LimitNanoUsd, ask.Revision != ""},
				[]any{test.limit, test.text, test.limitId, test.reasonId, test.nanoUsd, test.limitId == ""})
			// a form that is made anew has what was typed
			connect.AssertEqual(t, map[string]string{threshold: ask.ThresholdText, billAt: ask.BillAtText, cap: ask.CapText}[test.limit], test.text)
		}
		connect.AssertEqual(t, len(source.paygoChanges), 0)

		// a first invoice was paid
		source.set(func(source *testComputePlansSource) { source.paygoMeter.firstPaid = true })
		holder.vc.Refresh()
		holder.vc.SetPaygoLimit(billAt, "55")
		sidecarViewSettle()
		connect.AssertEqual(t, holder.paygo().Ask.LimitId, "")

		// on already: the limits in force are nothing to send, others are
		source = newTestPaygoSource(SidecarComputePaygoOn)
		source.paygoMeter.limits.thresholdNanoUsd = 2_505_000_000
		holder = openTestPaygo(ownerCtx, t, ClientDistributionLinux, true, source)
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Ask.ThresholdText, holder.paygo().Ask.Revision}, []any{"2.505", ""})
		holder.vc.SetPaygoLimit(cap, "100")
		holder.vc.SetPaygoLimit(threshold, "2.505")
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Ask.ThresholdNanoUsd, holder.paygo().Ask.Revision != ""}, []any{int64(2_505_000_000), true})
	})
}

func TestSidecarComputeDollarsOf(t *testing.T) {
	for text, cents := range map[string]int64{
		"5": 500, " 200 ": 20000, "2.5": 250, "2,05": 205, "0.01": 1, "\u0662\u066b\u0665": 250, "\u06f1\u06f0": 1000, "\uff15": 500, "9999999": 999999900,
		"": 0, "0": 0, ".5": 0, "5.": 0, "1,000": 0, "1.000": 0, "1.2.3": 0, "$5": 0, "-5": 0, "5 0": 0, "1e3": 0, "99999999999": 0, "五": 0,
	} {
		connect.AssertEqual(t, []any{text, sidecarComputeDollarsOf(text)}, []any{text, cents * 10_000_000})
	}
	for nanoUsd, text := range map[int64]string{0: "", 5_000_000_000: "5", 2_500_000_000: "2.5", 2_050_000_000: "2.05", 1: "0.000000001", 200_000_000_000: "200"} {
		connect.AssertEqual(t, sidecarComputeDollarText(nanoUsd), text)
	}
}

// On opens the card company's page with the limits that were seen, and it is on
// when the service has them, not before.
func TestSidecarComputePaygoTurnsOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPaygoSource(SidecarComputePaygoOff)
		holder := openTestPaygo(ownerCtx, t, ClientDistributionLinux, true, source)
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		sidecarViewSettle()
		before := holder.paygo().Ask.Revision
		holder.vc.SetPaygoLimit(SidecarComputePaygoCap, "100")
		sidecarViewSettle()
		// a press on what was shown before sends nothing
		holder.vc.SendPaygo(before)
		sidecarViewSettle()
		ask := holder.paygo().Ask
		connect.AssertEqual(t, []any{ask.State, ask.ErrorId, len(source.paygoChanges)}, []any{SidecarComputeActionFailed, SidecarComputeErrorOfferChanged, 0})
		holder.vc.SendPaygo("")
		source.set(func(source *testComputePlansSource) { source.paygoDelay = time.Second })
		holder.vc.SendPaygo(ask.Revision)
		holder.vc.SendPaygo(ask.Revision)
		holder.vc.SetPaygoLimit(SidecarComputePaygoCap, "150")
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		connect.AssertEqual(t, []any{holder.paygo().Ask.State, holder.paygo().Ask.CapNanoUsd}, []any{SidecarComputeActionSending, int64(100_000_000_000)})
		sidecarViewSettle()
		connect.AssertEqual(t, source.paygoChanges, []string{"on 5000000000 50000000000 100000000000"})
		connect.AssertEqual(t, holder.take(SidecarComputeHandoffOpenUrl).Url, "https://checkout.stripe.com/c/pay/test")
		connect.AssertEqual(t, []any{holder.paygo().Ask.State, holder.paygo().State}, []any{SidecarComputeActionOpened, SidecarComputePaygoOff})

		// back without finishing, and then on with other limits, which somebody else set
		holder.vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, holder.paygo().Ask.State, SidecarComputeActionOpened)
		source.set(func(source *testComputePlansSource) { source.paygoMeter.state = SidecarComputePaygoOn })
		holder.vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Ask.State, source.counted("paygo_moved")}, []any{SidecarComputeActionOpened, 0})
		source.set(func(source *testComputePlansSource) { source.paygoMeter.limits.capNanoUsd = 100_000_000_000 })
		holder.vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Ask.State, holder.paygo().Ask.Revision, holder.paygo().CapNanoUsd, source.counted("paygo_moved")},
			[]any{SidecarComputeActionDone, "", int64(100_000_000_000), 1})
		holder.vc.ClosePaygo()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Open, *holder.paygo().Ask}, []any{false, SidecarComputePaygoAsk{}})
	})
}

// A setup that was finished and never counts ends the question that waits for it, with the reason, which stays beside
// the state wherever it can be set up again, and nowhere else.
func TestSidecarComputePaygoSetupIsntUsed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPaygoSource(SidecarComputePaygoOff)
		holder := openTestPaygo(ownerCtx, t, ClientDistributionLinux, true, source)
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		sidecarViewSettle()
		holder.vc.SendPaygo(holder.paygo().Ask.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Ask.State, holder.paygo().SetupRefusedId}, []any{SidecarComputeActionOpened, ""})
		source.set(func(source *testComputePlansSource) { source.paygoMeter.setupRefusedId = SidecarComputePaygoSetupCard })
		holder.vc.Refresh()
		sidecarViewSettle()
		ask := holder.paygo().Ask
		connect.AssertEqual(t, []any{ask.State, ask.ErrorId, holder.paygo().SetupRefusedId, ask.Revision != ""},
			[]any{SidecarComputeActionFailed, SidecarComputePaygoSetupCard, SidecarComputePaygoSetupCard, true})
		// the next page answers for itself: the service took the reason back when it opened
		source.set(func(source *testComputePlansSource) { source.paygoMeter.setupRefusedId = "" })
		holder.vc.SendPaygo(ask.Revision)
		sidecarViewSettle()
		holder.vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().Ask.State, holder.paygo().SetupRefusedId}, []any{SidecarComputeActionOpened, ""})

		refused := func(distribution string, inApps bool, change func(*sidecarComputePaygoMeter)) string {
			source := newTestPaygoSource(SidecarComputePaygoOff)
			source.paygoMeter.setupRefusedId = SidecarComputePaygoSetupChanged
			change(&source.paygoMeter)
			return openTestPaygo(ownerCtx, t, distribution, inApps, source).paygo().SetupRefusedId
		}
		as := func(*sidecarComputePaygoMeter) {}
		for distribution, direct := range testComputeBuilds {
			for _, inApps := range []bool{false, true} {
				want := ""
				if direct {
					want = SidecarComputePaygoSetupChanged
				}
				connect.AssertEqual(t, []any{distribution, inApps, refused(distribution, inApps, as)}, []any{distribution, inApps, want})
			}
		}
		connect.AssertEqual(t, refused(ClientDistributionLinux, true, func(meter *sidecarComputePaygoMeter) { meter.mayManage = false }), "")
		connect.AssertEqual(t, refused(ClientDistributionLinux, true, func(meter *sidecarComputePaygoMeter) { meter.salesOpen = false }), "")
	})
}

// What a form shows is what is sent: one that is made anew while the person types, or while it is sent, has what was
// typed, and one that is asked for again, also of a new controller, begins with the limits as they are.
func TestSidecarComputePaygoTextsAreWhatIsSent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPaygoSource(SidecarComputePaygoOff)
		holder := openTestPaygo(ownerCtx, t, ClientDistributionLinux, true, source)
		texts := func() []string {
			ask := holder.paygo().Ask
			return []string{ask.ThresholdText, ask.BillAtText, ask.CapText}
		}
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		holder.vc.SetPaygoLimit(SidecarComputePaygoBillAt, "20")
		holder.vc.SetPaygoLimit(SidecarComputePaygoCap, " 100,0")
		sidecarViewSettle()
		connect.AssertEqual(t, texts(), []string{"5", "20", " 100,0"})
		source.set(func(source *testComputePlansSource) { source.paygoDelay = time.Second })
		holder.vc.SendPaygo(holder.paygo().Ask.Revision)
		// it is closed and typed in while it is sent: neither counts, and it comes back as it was sent
		holder.vc.AskPaygo("")
		holder.vc.SetPaygoLimit(SidecarComputePaygoCap, "150")
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		connect.AssertEqual(t, holder.paygo().Ask.State, SidecarComputeActionSending)
		connect.AssertEqual(t, texts(), []string{"5", "20", " 100,0"})
		sidecarViewSettle()
		connect.AssertEqual(t, source.paygoChanges, []string{"on 5000000000 20000000000 100000000000"})
		connect.AssertEqual(t, texts(), []string{"5", "20", " 100,0"})
		// asked again, and by a controller that is new after a while in the browser
		holder.vc.AskPaygo("")
		sidecarViewSettle()
		connect.AssertEqual(t, texts(), []string{"", "", ""})
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		sidecarViewSettle()
		connect.AssertEqual(t, texts(), []string{"5", "50", "200"})
		holder = openTestPaygo(ownerCtx, t, ClientDistributionLinux, true, source)
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		sidecarViewSettle()
		connect.AssertEqual(t, texts(), []string{"5", "50", "200"})
	})
}

// No page means that nothing was set up, and one that would open over a question
// that was left doesn't.
func TestSidecarComputePaygoWithoutItsPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPaygoSource(SidecarComputePaygoOff)
		holder := openTestPaygo(ownerCtx, t, ClientDistributionMacDirect, true, source)
		send := func(err error) *SidecarComputePaygoAsk {
			source.set(func(source *testComputePlansSource) { source.paygoSetErr = err })
			holder.vc.AskPaygo(SidecarComputePaygoOn)
			sidecarViewSettle()
			holder.vc.SendPaygo(holder.paygo().Ask.Revision)
			sidecarViewSettle()
			return holder.paygo().Ask
		}
		ask := send(errors.New("lost"))
		connect.AssertEqual(t, []any{ask.State, ask.Revision != "", holder.vc.GetSnapshot().Handoffs.Len()}, []any{SidecarComputeActionFailed, true, 0})
		ask = send(&sidecarComputeActError{id: SidecarComputeErrorInvoiceUnpaid, refused: true})
		connect.AssertEqual(t, []any{ask.State, ask.ErrorId}, []any{SidecarComputeActionFailed, SidecarComputeErrorInvoiceUnpaid})

		// nothing here opens a page
		send(nil)
		holder.vc.HandoffDone(holder.take(SidecarComputeHandoffOpenUrl).HandoffId, SidecarComputeHandoffOpenUrl, SidecarComputeOutcomeFailed)
		sidecarViewSettle()
		ask = holder.paygo().Ask
		connect.AssertEqual(t, []any{ask.State, ask.ErrorId, holder.vc.GetSnapshot().ManageState}, []any{SidecarComputeActionFailed, SidecarComputeErrorNoBrowser, SidecarComputeActionNone})

		// left while it was sent
		source.set(func(source *testComputePlansSource) { source.paygoDelay = time.Second })
		holder.vc.AskPaygo(SidecarComputePaygoOn)
		sidecarViewSettle()
		holder.vc.SendPaygo(holder.paygo().Ask.Revision)
		holder.vc.ClosePaygo()
		time.Sleep(2 * time.Second)
		sidecarViewSettle()
		connect.AssertEqual(t, holder.vc.GetSnapshot().Handoffs.Len(), 0)

		// a guest could not sign back in to it
		sent := len(source.paygoChanges)
		holder.vc.SetGuest(SidecarComputeGuestYes)
		holder.vc.OpenPaygo()
		sidecarViewSettle()
		ask = send(nil)
		connect.AssertEqual(t, []any{ask.State, ask.ErrorId, len(source.paygoChanges)}, []any{SidecarComputeActionFailed, SidecarComputeErrorGuest, sent})
	})
}

// Off holds with the answer. One that was lost is not known, never failed, and what
// is read settles it.
func TestSidecarComputePaygoTurnsOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, state := range []string{SidecarComputePaygoOn, SidecarComputePaygoSuspended} {
			// a store's build too, where it only stops a cost
			source := newTestPaygoSource(state)
			holder := openTestPaygo(ownerCtx, t, ClientDistributionAppStore, true, source)
			ask := func() *SidecarComputePaygoAsk { return holder.paygo().Ask }
			holder.vc.AskPaygo(SidecarComputePaygoOff)
			sidecarViewSettle()
			revision := ask().Revision
			connect.AssertEqual(t, []any{revision != "", len(source.paygoChanges)}, []any{true, 0})

			source.set(func(source *testComputePlansSource) {
				source.paygoSetErr = &sidecarComputeActError{id: SidecarComputeErrorMayNotBuy, refused: true}
			})
			holder.vc.SendPaygo(revision)
			sidecarViewSettle()
			connect.AssertEqual(t, []any{ask().State, ask().ErrorId}, []any{SidecarComputeActionFailed, SidecarComputeErrorMayNotBuy})

			source.set(func(source *testComputePlansSource) { source.paygoSetErr = errors.New("lost") })
			holder.vc.SendPaygo(revision)
			sidecarViewSettle()
			connect.AssertEqual(t, []any{ask().State, ask().ErrorId, ask().Revision}, []any{SidecarComputeActionUnknown, SidecarComputeErrorUnanswered, revision})
			source.set(func(source *testComputePlansSource) { source.paygoMeter.state = SidecarComputePaygoOff })
			holder.vc.Refresh()
			sidecarViewSettle()
			connect.AssertEqual(t, []any{ask().State, ask().ErrorId, ask().Revision, holder.paygo().CanTurnOff}, []any{SidecarComputeActionDone, "", "", false})

			// and with its answer
			source = newTestPaygoSource(state)
			holder = openTestPaygo(ownerCtx, t, ClientDistributionPlay, true, source)
			holder.vc.AskPaygo(SidecarComputePaygoOff)
			sidecarViewSettle()
			holder.vc.SendPaygo(ask().Revision)
			sidecarViewSettle()
			holder.vc.SendPaygo(revision)
			sidecarViewSettle()
			connect.AssertEqual(t, []any{ask().State, source.paygoChanges, source.counted("paygo_moved")}, []any{SidecarComputeActionDone, []string{"off"}, 1})
			connect.AssertEqual(t, holder.vc.GetSnapshot().Handoffs.Len(), 0)
		}
	})
}

// The card company's page and ur.io's, and why one didn't open.
func TestSidecarComputePaygoPages(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPaygoSource(SidecarComputePaygoSuspended)
		holder := openTestPaygo(ownerCtx, t, ClientDistributionWindows, false, source)
		holder.vc.OpenPaygoWeb()
		connect.AssertEqual(t, holder.take(SidecarComputeHandoffOpenUrl).Url, SidecarComputeWebComputeUrl)
		holder.vc.OpenBilling()
		handoff := holder.take(SidecarComputeHandoffOpenUrl)
		connect.AssertEqual(t, handoff.Url, "https://billing.example/subscriptions")
		holder.vc.HandoffDone(handoff.HandoffId, SidecarComputeHandoffOpenUrl, SidecarComputeOutcomeFailed)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().PageState, holder.paygo().PageErrorId}, []any{SidecarComputeActionFailed, SidecarComputeErrorNoBrowser})
		source.set(func(source *testComputePlansSource) {
			source.manageErr = &sidecarComputeActError{id: SidecarComputeErrorNoCustomer, refused: true}
		})
		holder.vc.OpenBilling()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{holder.paygo().PageState, holder.paygo().PageErrorId, holder.vc.GetSnapshot().Handoffs.Len()},
			[]any{SidecarComputeActionFailed, SidecarComputeErrorNoCustomer, 0})

		// what can't be read shows nothing to press
		source.set(func(source *testComputePlansSource) { source.paygoErr = &sidecarReadError{offline: true} })
		holder = openTestPaygo(ownerCtx, t, ClientDistributionWindows, true, source)
		paygo := holder.paygo()
		connect.AssertEqual(t, []any{paygo.State, paygo.CanTurnOn, paygo.CanTurnOff, paygo.WebId, paygo.CanOpenBilling}, []any{"", false, false, "", false})
	})
}

// What is sent to the service, with the person's own sign-in, and which of its
// answers count.
func TestSidecarComputeApiPaygo(t *testing.T) {
	const read, set = "GET /compute/paygo", "POST /compute/paygo"
	const row = `"threshold_nano_usd":5000000000,"block_nano_usd":5000000000,"bill_at_nano_usd":50000000000,"cap_nano_usd":200000000000,"period_blocks_nano_usd":10000000000`
	service, api := newTestComputeApi(t)
	source := newSidecarComputePlansApiSource(t.Context(), api)
	service.set(read, 0, `{"state":"on",`+row+`,"first_paid":true,"may_manage":true,"sales_open":true,"first_bill_at_max_nano_usd":50000000000,"threshold_max_nano_usd":500000000000}`)
	meter, err := source.paygo(t.Context())
	connect.AssertEqual(t, err, nil)
	limits := sidecarComputePaygoLimits{thresholdNanoUsd: 5_000_000_000, billAtNanoUsd: 50_000_000_000, capNanoUsd: 200_000_000_000}
	connect.AssertEqual(t, *meter, sidecarComputePaygoMeter{
		state: SidecarComputePaygoOn, limits: limits, blockNanoUsd: 5_000_000_000, addedNanoUsd: 10_000_000_000, firstPaid: true, mayManage: true, salesOpen: true,
		firstBillAtNanoUsd: 50_000_000_000, thresholdMaxNanoUsd: 500_000_000_000,
	})
	for word, want := range map[string]string{"": "", "changed": SidecarComputePaygoSetupChanged, "card": SidecarComputePaygoSetupCard, "a later one": SidecarComputePaygoSetupChanged} {
		service.set(read, 0, `{"state":"off",`+row+`,"setup_refused":"`+word+`"}`)
		meter, err := source.paygo(t.Context())
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, []any{word, meter.setupRefusedId}, []any{word, want})
	}
	for _, answer := range []string{`{}`, `{"state":"later",` + row + `}`, `{"state":"on"}`} {
		service.set(read, 0, answer)
		if _, err := source.paygo(t.Context()); err == nil {
			t.Errorf("read %s", answer)
		}
	}

	service.set(set, 0, `{"state":"off",`+row+`,"checkout_url":"https://checkout.stripe.com/c/pay/test"}`)
	checkoutUrl, err := source.setPaygo(t.Context(), &limits)
	connect.AssertEqual(t, []any{checkoutUrl, err}, []any{"https://checkout.stripe.com/c/pay/test", nil})
	if _, err := source.setPaygo(t.Context(), nil); err == nil {
		t.Error("a page is no answer to off")
	}
	posted := service.posted()
	connect.AssertEqual(t, posted, []string{
		`/compute/paygo {"bill_at_nano_usd":50000000000,"cap_nano_usd":200000000000,"on":true,"threshold_nano_usd":5000000000}`, `/compute/paygo {"on":false}`,
	})
	for _, page := range []string{"", "http://checkout.stripe.com/c/pay/test", "https://checkout.stripe.example/c/pay/test", "https://a@checkout.stripe.com/c/pay/test"} {
		service.set(set, 0, `{"state":"on",`+row+`,"checkout_url":"`+page+`"}`)
		if _, err := source.setPaygo(t.Context(), &limits); err == nil {
			t.Errorf("opened %q", page)
		}
	}
	service.set(set, 0, `{"state":"off",`+row+`}`)
	_, err = source.setPaygo(t.Context(), nil)
	connect.AssertEqual(t, err, nil)
	service.set(set, 0, `{"state":"on",`+row+`}`)
	if _, err := source.setPaygo(t.Context(), nil); err == nil {
		t.Error("on is no answer to off")
	}
	for _, test := range []struct {
		status  int
		code    string
		id      string
		refused bool
	}{
		{http.StatusForbidden, "credential_refused", SidecarComputeErrorMayNotBuy, true},
		{http.StatusForbidden, "guest_sign_in_required", SidecarComputeErrorGuest, true},
		{http.StatusForbidden, "sign_in_again", SidecarComputeErrorSignInAgain, true},
		{http.StatusConflict, "invoice_unpaid", SidecarComputeErrorInvoiceUnpaid, true},
		{http.StatusServiceUnavailable, "unavailable", SidecarComputeErrorFailed, true},
		{http.StatusInternalServerError, "", SidecarComputeErrorFailed, false},
	} {
		service.set(set, test.status, `{"code":"`+test.code+`"}`)
		_, err := source.setPaygo(t.Context(), nil)
		id, refused := sidecarComputeActErrorOf(err)
		connect.AssertEqual(t, []any{test.status, id, refused}, []any{test.status, test.id, test.refused})
	}
}
