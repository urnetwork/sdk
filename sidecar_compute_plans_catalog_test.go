//go:build !ios_extension && !js

package sdk

// The rules of the plan sheets over fixture catalogs: what each build may sell,
// what a press agrees to, and what a store must be asked to replace. Ported from
// Android's ComputePlanTest, ComputeStorePlanTest and ComputeCardTest, which this
// replaces.

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const testComputeNetworkId = "00000000-0000-0000-0000-00000000a001"

func testComputeCatalog() *sidecarComputeCatalog {
	return &sidecarComputeCatalog{
		networkId: testComputeNetworkId, networkPlan: "team", salesOpen: true, creditOpen: true, mayBuy: true,
		plans: []sidecarComputePlan{
			{plan: "community", name: "Community"},
			{plan: "network_pro", name: "Pro", monthNanoUsd: 5_000_000_000, storageByteCount: 10_000_000_000},
			testComputeTier("mini", "Compute Mini", 14_990_000_000, 5),
			testComputeTier("pro", "Compute Pro", 29_990_000_000, 15),
			testComputeTier("ultra", "Compute Ultra", 99_990_000_000, 70),
			{plan: "team", name: "Team", monthNanoUsd: 10_000_000_000, storageByteCount: 10_000_000_000},
		},
		credits: &sidecarComputeCreditPrices{
			stepNanoUsd: 5_000_000_000, cardMinNanoUsd: 5_000_000_000, cardMaxNanoUsd: 500_000_000_000,
			cryptoMinNanoUsd: 5_000_000_000, cryptoMaxNanoUsd: 100_000_000_000,
		},
	}
}

func testComputeTier(tier string, name string, monthNanoUsd int64, credits int64) sidecarComputePlan {
	return sidecarComputePlan{
		plan: tier, tier: tier, name: name, monthNanoUsd: monthNanoUsd, computeCredits: credits,
		appleProductId: "compute." + tier + ".monthly", playProductId: "compute." + tier + ".monthly",
	}
}

func (self *sidecarComputeCatalog) testPaid(tier string, market string) *sidecarComputeCatalog {
	next := *self
	next.period = &sidecarComputePeriod{tier: tier, state: "active", market: market, startMillis: 10, endMillis: 25}
	return &next
}

func (self *sidecarComputeCatalog) testWith(change func(catalog *sidecarComputeCatalog)) *sidecarComputeCatalog {
	next := *self
	next.plans = slices.Clone(self.plans)
	change(&next)
	return &next
}

var (
	testComputeDirect = sidecarComputeBuildOf(ClientDistributionAndroidDirect, false)
	testComputePlay   = sidecarComputeBuildOf(ClientDistributionPlay, false)
	testComputeApple  = sidecarComputeBuildOf(ClientDistributionAppStore, false)
)

// A plan can be bought by one who may, whichever store bills the plan in force,
// and only up. Every refusal has its own reason, so no button is off without one.
func TestSidecarComputePlanReasonsUseCurrentRights(t *testing.T) {
	plans := testComputeCatalog()
	connect.AssertEqual(t, plans.currentPlan(), "team")
	mini := plans.testPaid("mini", "stripe")
	for i, test := range []struct {
		catalog *sidecarComputeCatalog
		build   sidecarComputeBuild
		plan    string
		reason  string
	}{
		{catalog: plans, build: testComputeDirect, plan: "mini"},
		{catalog: mini, build: testComputeDirect, plan: "pro"},
		{catalog: mini, build: testComputeDirect, plan: "mini", reason: SidecarComputeReasonCurrentPlan},
		{catalog: mini, build: testComputeDirect, plan: "team", reason: SidecarComputeReasonNoPlan},
		{catalog: mini, build: testComputeDirect, plan: "unknown", reason: SidecarComputeReasonNoPlan},
		{catalog: mini, build: testComputePlay, plan: "pro"},
		{catalog: plans.testPaid("mini", "app_store"), build: testComputeDirect, plan: "pro"},
		{catalog: plans.testPaid("mini", "app_store"), build: testComputeDirect, plan: "mini", reason: SidecarComputeReasonCurrentPlan},
		{catalog: plans.testPaid("pro", "app_store"), build: testComputeDirect, plan: "mini", reason: SidecarComputeReasonSmallerPlan},
		{catalog: plans.testPaid("pro", "stripe"), build: testComputeDirect, plan: "mini", reason: SidecarComputeReasonSmallerPlan},
		{catalog: mini.testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false }), build: testComputeDirect, plan: "pro", reason: SidecarComputeReasonMayNotBuy},
		{catalog: mini.testWith(func(catalog *sidecarComputeCatalog) { catalog.salesOpen = false }), build: testComputeDirect, plan: "pro", reason: SidecarComputeReasonPlansClosed},
		{catalog: mini.testWith(func(catalog *sidecarComputeCatalog) {
			catalog.salesOpen, catalog.notForSale = false, "own_storage"
		}), build: testComputeDirect, plan: "pro", reason: SidecarComputeReasonOwnStorage},
		// a reason this build has no words for
		{catalog: mini.testWith(func(catalog *sidecarComputeCatalog) {
			catalog.salesOpen, catalog.notForSale = false, "another"
		}), build: testComputeDirect, plan: "pro", reason: SidecarComputeReasonPlansClosed},
		{catalog: plans, build: sidecarComputeBuildOf(ClientDistributionPlay, true), plan: "mini", reason: SidecarComputeReasonBetaBuild},
		{catalog: plans, build: sidecarComputeBuildOf("unknown", false), plan: "mini", reason: SidecarComputeReasonNotSoldHere},
		{catalog: plans, build: sidecarComputeBuildOf("", false), plan: "mini", reason: SidecarComputeReasonNotSoldHere},
	} {
		if reason := test.catalog.planReason(test.build, test.plan); reason != test.reason {
			t.Errorf("case %d: %q for %q, want %q", i, reason, test.plan, test.reason)
		}
	}
}

// Credits are sold by their own answer, whatever closes the plans: a network whose own
// devices hold its storage, or an enclave that can't run yet. In the second case what
// needs compute, and a member's request for a plan, lead to the credits, while the
// person who opens the plans finds them there with their reason.
func TestSidecarComputeCreditsAreSoldWithoutThePlans(t *testing.T) {
	request := sidecarComputeRequest{memberId: "member", action: "search", plan: "mini", requestedMillis: 1}
	for _, test := range []struct {
		notForSale string
		creditOpen bool
		reason     string
		sheet      string
	}{
		{creditOpen: true, reason: SidecarComputeReasonPlansClosed, sheet: SidecarComputeSheetCredits},
		{reason: SidecarComputeReasonPlansClosed, sheet: SidecarComputeSheetPlans},
		{notForSale: SidecarComputeReasonOwnStorage, creditOpen: true, reason: SidecarComputeReasonOwnStorage, sheet: SidecarComputeSheetPlans},
		{notForSale: SidecarComputeReasonOwnStorage, reason: SidecarComputeReasonOwnStorage, sheet: SidecarComputeSheetPlans},
	} {
		catalog := testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
			catalog.salesOpen, catalog.creditOpen, catalog.notForSale = false, test.creditOpen, test.notForSale
			catalog.requests = []sidecarComputeRequest{request}
		})
		connect.AssertEqual(t, catalog.creditRange(testComputeDirect, sidecarComputeMethodCard) != nil, test.creditOpen)
		connect.AssertEqual(t, catalog.creditRange(testComputePlay, sidecarComputeMethodCard) == nil, true)
		for _, build := range []sidecarComputeBuild{testComputeDirect, testComputePlay} {
			connect.AssertEqual(t, catalog.planReason(build, "mini"), test.reason)
		}
		connect.AssertEqual(t, catalog.actionPrompt(testComputeDirect, "search", false).sheet, test.sheet)
		connect.AssertEqual(t, catalog.requestPrompt(testComputeDirect, request).sheet, test.sheet)
		// a store sells no credits by themselves
		connect.AssertEqual(t, catalog.actionPrompt(testComputePlay, "search", false).sheet, SidecarComputeSheetPlans)
	}
	// the plan in force covers what was asked for, whatever is on sale
	covered := testComputeCatalog().testPaid("pro", "stripe").testWith(func(catalog *sidecarComputeCatalog) {
		catalog.salesOpen, catalog.requests = false, []sidecarComputeRequest{request}
	})
	connect.AssertEqual(t, covered.requestPrompt(testComputeDirect, request), sidecarComputePrompt{})
}

// A plan that ended is no plan in force, whichever store sold it.
func TestSidecarComputePlanEndedPeriod(t *testing.T) {
	ended := func(market string) *sidecarComputeCatalog {
		catalog := testComputeCatalog().testPaid("pro", market)
		catalog.period.state = "ended"
		return catalog
	}
	connect.AssertEqual(t, ended("stripe").currentPlan(), "team")
	connect.AssertEqual(t, ended("stripe").planReason(testComputeDirect, "mini"), SidecarComputeReasonNone)
	connect.AssertEqual(t, ended("app_store").planReason(testComputeDirect, "mini"), SidecarComputeReasonNone)
	connect.AssertEqual(t, ended("stripe").planReason(testComputePlay, "mini"), SidecarComputeReasonNone)
	connect.AssertEqual(t, ended("stripe").changeNanoUsd(testComputeDirect, "ultra"), int64(0))
	connect.AssertEqual(t, ended("app_store").takesOver(testComputeDirect) == nil, true)
}

// A plan that was cancelled on Stripe is chosen again where Stripe sells, and
// renews. One that renews is not, nor one that a store has to renew; a smaller
// plan still waits. A larger plan is shown before it.
func TestSidecarComputeCancelledPlanIsChosenAgain(t *testing.T) {
	paid := func(tier string, market string, state string) *sidecarComputeCatalog {
		catalog := testComputeCatalog().testPaid(tier, market)
		catalog.period.state = state
		return catalog
	}
	for i, test := range []struct {
		catalog   *sidecarComputeCatalog
		build     sidecarComputeBuild
		plan      string
		reason    string
		suggested string
	}{
		{catalog: paid("pro", "stripe", "ending"), build: testComputeDirect, plan: "pro", suggested: "ultra"},
		{catalog: paid("ultra", "stripe", "ending"), build: testComputeDirect, plan: "ultra", suggested: "ultra"},
		{catalog: paid("pro", "stripe", "ending"), build: testComputeDirect, plan: "mini", reason: SidecarComputeReasonSmallerPlan, suggested: "ultra"},
		{catalog: paid("pro", "stripe", "active"), build: testComputeDirect, plan: "pro", reason: SidecarComputeReasonCurrentPlan, suggested: "ultra"},
		{catalog: paid("pro", "stripe", "ending"), build: testComputePlay, plan: "pro", reason: SidecarComputeReasonCurrentPlan, suggested: "ultra"},
		{catalog: paid("pro", "google_play", "ending"), build: testComputePlay, plan: "pro", reason: SidecarComputeReasonCurrentPlan, suggested: "ultra"},
	} {
		if reason := test.catalog.planReason(test.build, test.plan); reason != test.reason {
			t.Errorf("case %d: the reason is %q, want %q", i, reason, test.reason)
		}
		if suggested := test.catalog.suggested(test.build, ""); suggested != test.suggested {
			t.Errorf("case %d: %q is shown first, want %q", i, suggested, test.suggested)
		}
	}
}

// A plan bought where another store bills the one in force takes over from it.
// What is said before the payment is that plan, its store and its days, and who
// ends its renewal: the service, or the person in the App Store. The new plan
// begins with its whole price, and only a change in the same store is prorated.
func TestSidecarComputeTakesOverFromAnotherStore(t *testing.T) {
	plans := testComputeCatalog()
	ending := func(catalog *sidecarComputeCatalog) *sidecarComputeCatalog {
		catalog.period.state = "ending"
		return catalog
	}
	for i, test := range []struct {
		catalog *sidecarComputeCatalog
		build   sidecarComputeBuild
		left    *sidecarComputeOtherPlan
		change  int64
	}{
		{catalog: plans, build: testComputeDirect},
		{catalog: plans.testPaid("mini", "stripe"), build: testComputeDirect, change: 15_000_000_000},
		{catalog: plans.testPaid("mini", "play"), build: testComputePlay, change: 15_000_000_000},
		{catalog: plans.testPaid("mini", "app_store"), build: testComputeDirect, left: &sidecarComputeOtherPlan{"mini", "app_store", "on", 25}},
		{catalog: plans.testPaid("mini", "google_play"), build: testComputeDirect, left: &sidecarComputeOtherPlan{"mini", "google_play", "stopping", 25}},
		{catalog: plans.testPaid("mini", "play"), build: testComputeApple, left: &sidecarComputeOtherPlan{"mini", "google_play", "stopping", 25}},
		{catalog: plans.testPaid("mini", "stripe"), build: testComputePlay, left: &sidecarComputeOtherPlan{"mini", "stripe", "stopping", 25}},
		{catalog: ending(plans.testPaid("mini", "app_store")), build: testComputePlay, left: &sidecarComputeOtherPlan{"mini", "app_store", "off", 25}},
		{catalog: plans.testPaid("mini", "stripe"), build: sidecarComputeBuildOf("unknown", false)},
	} {
		connect.AssertEqual(t, test.catalog.takesOver(test.build), test.left)
		if change := test.catalog.changeNanoUsd(test.build, "pro"); change != test.change {
			t.Errorf("case %d: a change adds %d, want %d", i, change, test.change)
		}
	}
}

// A plan this version does not know is not shown, and closes nothing. The app
// refused the whole catalog for one before, so a seventh plan would have ended
// every purchase in the apps already installed. A plan named twice, or priced or
// tiered wrongly, is still never sold.
func TestSidecarComputeCatalogReadsAroundAPlanItDoesNotKnow(t *testing.T) {
	plans := testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) {
		catalog.plans = append(catalog.plans, testComputeTier("mega", "Compute Mega", 199_990_000_000, 150))
	}).readable()
	connect.AssertEqual(t, len(plans.plans), 6)
	connect.AssertEqual(t, plans.planReason(testComputeDirect, "mini"), SidecarComputeReasonNone)
	connect.AssertEqual(t, plans.planReason(testComputeDirect, "mega"), SidecarComputeReasonNoPlan)

	for i, change := range []func(catalog *sidecarComputeCatalog){
		func(catalog *sidecarComputeCatalog) { catalog.plans[5].plan = "ultra" },
		func(catalog *sidecarComputeCatalog) { catalog.plans[4].monthNanoUsd = -1 },
		func(catalog *sidecarComputeCatalog) { catalog.plans[4].computeCredits = 0 },
		func(catalog *sidecarComputeCatalog) { catalog.plans[4].tier = "pro" },
		func(catalog *sidecarComputeCatalog) { catalog.plans[4].name = "" },
	} {
		changed := testComputeCatalog().testWith(change).readable()
		if reason := changed.planReason(testComputeDirect, "ultra"); reason != SidecarComputeReasonNoPlan {
			t.Errorf("case %d sells ultra: %q", i, reason)
		}
		connect.AssertEqual(t, changed.planReason(testComputeDirect, "mini"), SidecarComputeReasonNone)
	}
}

// A plan can come without a price, where the service has none to say. It stays in
// the list, is never called free, and is not sold. The others sell on.
func TestSidecarComputePlansWithoutAPriceStay(t *testing.T) {
	without := func(plans ...string) func(catalog *sidecarComputeCatalog) {
		return func(catalog *sidecarComputeCatalog) {
			for i := range catalog.plans {
				if slices.Contains(plans, catalog.plans[i].plan) {
					catalog.plans[i].monthNanoUsd = 0
				}
			}
		}
	}
	catalog := testComputeCatalog().testWith(without("network_pro", "pro", "team")).readable()
	states := map[string]string{}
	for i := range catalog.plans {
		states[catalog.plans[i].plan] = catalog.plans[i].priceState()
	}
	connect.AssertEqual(t, states, map[string]string{
		"community": SidecarComputePriceFree, "network_pro": SidecarComputePriceMissing, "team": SidecarComputePriceMissing,
		"mini": SidecarComputePriceMonth, "pro": SidecarComputePriceMissing, "ultra": SidecarComputePriceMonth,
	})
	paid := testComputeCatalog().testPaid("mini", "stripe")
	for i, test := range []struct {
		catalog *sidecarComputeCatalog
		plan    string
		reason  string
	}{
		{catalog: catalog, plan: "mini"},
		{catalog: catalog, plan: "ultra"},
		{catalog: catalog, plan: "pro", reason: SidecarComputeReasonNoPrice},
		{catalog: catalog, plan: "team", reason: SidecarComputeReasonNoPlan},
		// what isn't known to be larger is not sold as larger
		{catalog: paid.testWith(without("mini")).readable(), plan: "ultra", reason: SidecarComputeReasonNoPrice},
		{catalog: paid.testWith(without("pro")).readable(), plan: "pro", reason: SidecarComputeReasonNoPrice},
		{catalog: paid.testWith(without("pro")).readable(), plan: "ultra"},
		// one who may not buy still asks for it
		{
			catalog: catalog.testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false }), plan: "pro",
			reason: SidecarComputeReasonMayNotBuy,
		},
	} {
		if reason := test.catalog.planReason(testComputeDirect, test.plan); reason != test.reason {
			t.Errorf("case %d: %q for %q, want %q", i, reason, test.plan, test.reason)
		}
		if test.reason == SidecarComputeReasonNoPrice {
			connect.AssertEqual(t, test.catalog.changeNanoUsd(testComputeDirect, test.plan), int64(0))
		}
	}
	connect.AssertEqual(t, catalog.suggested(testComputeDirect, "pro"), "mini")
}

// A press is for the plan, price, network and paid period it was drawn with.
func TestSidecarComputeReviewCannotMoveToANewNetworkPriceOrPeriod(t *testing.T) {
	reviewed := testComputeCatalog().testPaid("mini", "stripe")
	connect.AssertEqual(t, reviewed.matchesReview(reviewed, "pro"), true)
	connect.AssertEqual(t, reviewed.matchesReview(nil, "pro"), false)
	connect.AssertEqual(t, reviewed.matchesReview(reviewed, "unknown"), false)
	connect.AssertEqual(t, reviewed.matchesReview(reviewed, "community"), false)
	nowhere := reviewed.testWith(func(catalog *sidecarComputeCatalog) { catalog.networkId = "" })
	connect.AssertEqual(t, nowhere.matchesReview(nowhere, "pro"), false)

	offerId := reviewed.planOfferId("pro", "")
	seen := map[string]bool{offerId: true}
	for i, change := range []func(catalog *sidecarComputeCatalog){
		func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false },
		func(catalog *sidecarComputeCatalog) { catalog.salesOpen = false },
		func(catalog *sidecarComputeCatalog) { catalog.networkId = "network-b" },
		func(catalog *sidecarComputeCatalog) { catalog.networkPlan = "community" },
		func(catalog *sidecarComputeCatalog) { catalog.period = nil },
		func(catalog *sidecarComputeCatalog) {
			catalog.period = &sidecarComputePeriod{tier: "mini", state: "active", market: "stripe", startMillis: 11, endMillis: 25}
		},
		func(catalog *sidecarComputeCatalog) {
			catalog.period = &sidecarComputePeriod{tier: "mini", state: "active", market: "app_store", startMillis: 10, endMillis: 25}
		},
		func(catalog *sidecarComputeCatalog) { catalog.plans[3].monthNanoUsd += 1 },
		func(catalog *sidecarComputeCatalog) { catalog.plans[3].computeCredits -= 1 },
	} {
		fresh := reviewed.testWith(change)
		if fresh.matchesReview(reviewed, "pro") || reviewed.matchesReview(fresh, "pro") {
			t.Errorf("case %d still matches", i)
		}
		if changedId := fresh.planOfferId("pro", ""); seen[changedId] {
			t.Errorf("case %d has an offer id seen before", i)
		} else {
			seen[changedId] = true
		}
	}
	// another plan's price is no part of this one's offer
	other := reviewed.testWith(func(catalog *sidecarComputeCatalog) { catalog.plans[4].monthNanoUsd += 1 })
	connect.AssertEqual(t, other.planOfferId("pro", ""), offerId)
	connect.AssertEqual(t, reviewed.planOfferId("pro", "31,99 €") == offerId, false)
}

// Credits are sold in whole steps within the card's range, and within the
// coin's as well for a coin. A store build, a person who may not buy and a
// closed sale have none.
func TestSidecarComputeCreditsUseTheCatalogAndTheCurrentRight(t *testing.T) {
	plans := testComputeCatalog()
	card := plans.creditRange(testComputeDirect, "card")
	connect.AssertEqual(t, *card, sidecarComputeCreditRange{min: 5, max: 500, step: 5})
	for _, coin := range sidecarComputeCoins {
		connect.AssertEqual(t, *plans.creditRange(testComputeDirect, coin), sidecarComputeCreditRange{min: 5, max: 100, step: 5})
	}
	for _, credits := range []int64{5, 10, 500} {
		connect.AssertEqual(t, card.contains(credits), true)
	}
	for _, credits := range []int64{-5, 0, 4, 12, 505, math.MaxInt64} {
		connect.AssertEqual(t, card.contains(credits), false)
	}
	for _, step := range [][2]int64{{-5, 5}, {0, 5}, {7, 5}, {104, 100}, {9999, 500}} {
		connect.AssertEqual(t, card.lowered(step[0]), step[1])
	}

	none := (*sidecarComputeCreditRange)(nil)
	connect.AssertEqual(t, none.contains(5), false)
	for i, test := range []struct {
		build  sidecarComputeBuild
		method string
		change func(catalog *sidecarComputeCatalog)
	}{
		{build: testComputePlay, method: "card"},
		{build: testComputeApple, method: "card"},
		{build: sidecarComputeBuildOf("unknown", false), method: "card"},
		{build: testComputeDirect, method: "doge"},
		{build: testComputeDirect, method: ""},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false }},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.creditOpen = false }},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.credits = nil }},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.credits.cardMaxNanoUsd = math.MaxInt64 }},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.credits.cardMaxNanoUsd = 505_000_000_000 }},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.credits.cardMinNanoUsd = 6_000_000_000 }},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.credits.stepNanoUsd = 0 }},
		{build: testComputeDirect, method: "card", change: func(catalog *sidecarComputeCatalog) { catalog.credits.stepNanoUsd = 5_000_000_001 }},
		{build: testComputeDirect, method: "btc", change: func(catalog *sidecarComputeCatalog) { catalog.credits.cryptoMaxNanoUsd = 4_000_000_000 }},
	} {
		catalog := testComputeCatalog()
		if test.change != nil {
			test.change(catalog)
		}
		if creditRange := catalog.creditRange(test.build, test.method); creditRange != nil {
			t.Errorf("case %d sells %+v", i, *creditRange)
		}
	}
}

// Play and the App Store sell the plan's own monthly product, to the person who
// may buy, outside a test build. Any other product id, or one two plans share, is
// never opened.
func TestSidecarComputeStoresOnlyOfferTheMatchingMonthlyProduct(t *testing.T) {
	plans := testComputeCatalog()
	for _, build := range []sidecarComputeBuild{testComputePlay, testComputeApple} {
		upgrade := plans.testPaid("mini", build.market)
		connect.AssertEqual(t, build.productId(plans, plans.plan("mini")), "compute.mini.monthly")
		connect.AssertEqual(t, plans.planReason(build, "mini"), SidecarComputeReasonNone)
		connect.AssertEqual(t, upgrade.planReason(build, "pro"), SidecarComputeReasonNone)
		connect.AssertEqual(t, upgrade.planReason(build, "mini"), SidecarComputeReasonCurrentPlan)
		connect.AssertEqual(t, plans.testPaid("mini", "stripe").planReason(build, "pro"), SidecarComputeReasonNone)
		for _, productId := range []string{"compute.credits_10", "team", "supporter", "compute.mini.yearly", "compute.pro.monthly", ""} {
			changed := plans.testWith(func(catalog *sidecarComputeCatalog) {
				catalog.plans[2].playProductId = productId
				catalog.plans[2].appleProductId = productId
			})
			if reason := changed.planReason(build, "mini"); reason != SidecarComputeReasonStoreMissing {
				t.Errorf("%s opens %q: %q", build.market, productId, reason)
			}
		}
		shared := plans.testWith(func(catalog *sidecarComputeCatalog) {
			catalog.plans[5].playProductId = "compute.mini.monthly"
			catalog.plans[5].appleProductId = "compute.mini.monthly"
		})
		connect.AssertEqual(t, shared.planReason(build, "mini"), SidecarComputeReasonStoreMissing)
	}
	// an earlier server's name of Play
	connect.AssertEqual(t, plans.testPaid("mini", "play").planReason(testComputePlay, "pro"), SidecarComputeReasonNone)
	connect.AssertEqual(t, testComputeDirect.productId(plans, plans.plan("mini")), "")
}

// A new plan takes the place of the one subscription that is this network's. A
// second one, another network's or one the store is still finishing is never
// paid over, and each says which it was.
func TestSidecarComputeReplacementNeedsOnePurchaseOfThisNetwork(t *testing.T) {
	plans := testComputeCatalog().testWith(func(catalog *sidecarComputeCatalog) { catalog.networkPlan = "community" })
	upgrade := plans.testPaid("mini", "google_play")
	mini := sidecarComputeStoreOwned{productId: "compute.mini.monthly", accountId: testComputeNetworkId}
	supporter := sidecarComputeStoreOwned{productId: "supporter", accountId: testComputeNetworkId}
	team := sidecarComputeStoreOwned{productId: "team", accountId: testComputeNetworkId}
	pending := mini
	pending.pending = true
	otherNetwork := mini
	otherNetwork.accountId = "network-b"
	mega := sidecarComputeStoreOwned{productId: "compute.mega.monthly", accountId: testComputeNetworkId}
	unnamed := mini
	unnamed.accountId = ""
	for i, test := range []struct {
		catalog    *sidecarComputeCatalog
		owned      []sidecarComputeStoreOwned
		expectsPro bool
		productId  string
		mode       string
		errorId    string
	}{
		{catalog: plans},
		{catalog: plans, owned: []sidecarComputeStoreOwned{team}},
		{catalog: upgrade, owned: []sidecarComputeStoreOwned{mini, team}, productId: "compute.mini.monthly", mode: SidecarComputeReplaceProrated},
		{catalog: plans, owned: []sidecarComputeStoreOwned{supporter, team}, expectsPro: true, productId: "supporter", mode: SidecarComputeReplaceFullPrice},
		{catalog: plans, owned: []sidecarComputeStoreOwned{team}, expectsPro: true, errorId: SidecarComputeErrorStoreOtherAccount},
		{catalog: plans, owned: []sidecarComputeStoreOwned{mini}, errorId: SidecarComputeErrorStorePending},
		{catalog: plans, owned: []sidecarComputeStoreOwned{otherNetwork}, errorId: SidecarComputeErrorStoreOtherNetwork},
		{catalog: plans, owned: []sidecarComputeStoreOwned{mega}, errorId: SidecarComputeErrorStorePending},
		{catalog: upgrade, owned: []sidecarComputeStoreOwned{mini, otherNetwork}, errorId: SidecarComputeErrorStoreOtherNetwork},
		{catalog: upgrade, errorId: SidecarComputeErrorStoreOtherAccount},
		{catalog: upgrade, owned: []sidecarComputeStoreOwned{mini, supporter}, errorId: SidecarComputeErrorStoreTwoPlans},
		{catalog: upgrade, owned: []sidecarComputeStoreOwned{supporter}, errorId: SidecarComputeErrorStoreOtherAccount},
		{catalog: upgrade, owned: []sidecarComputeStoreOwned{otherNetwork}, errorId: SidecarComputeErrorStoreOtherNetwork},
		{catalog: upgrade, owned: []sidecarComputeStoreOwned{pending}, errorId: SidecarComputeErrorStorePending},
		{catalog: upgrade, owned: []sidecarComputeStoreOwned{unnamed}, errorId: SidecarComputeErrorStoreOtherNetwork},
		{catalog: plans.testWith(func(catalog *sidecarComputeCatalog) { catalog.networkId = "" }), errorId: SidecarComputeErrorFailed},
	} {
		productId, mode, errorId := test.catalog.replacement(testComputePlay, test.owned, test.expectsPro)
		if productId != test.productId || mode != test.mode || errorId != test.errorId {
			t.Errorf("case %d: %q %q %q, want %q %q %q", i, productId, mode, errorId, test.productId, test.mode, test.errorId)
		}
	}
}

// An invoice is shown when it is for exactly what was asked and carries the
// warning of its chain.
func TestSidecarComputeInvoiceMatchesTheReviewedStepsAndRequiresTheWarning(t *testing.T) {
	answer := sidecarComputeInvoiceAnswer{
		intentId: "test", asset: CryptoAssetBtc, quantity: 2, network: "test", networkWarning: "only on this chain",
		amount: "0.2", address: "fixture", memo: "memo", uri: "fixture", expiresMillis: 1_798_761_600_000,
	}
	step := int64(5_000_000_000)
	invoice := sidecarComputeInvoiceOf(answer, 10, CryptoAssetBtc, step)
	connect.AssertEqual(t, invoice.amount, "0.2")
	connect.AssertEqual(t, invoice.memo, "memo")
	connect.AssertEqual(t, invoice.credits, int64(10))
	// this uri is not the coin's, so no wallet is opened with it
	connect.AssertEqual(t, invoice.walletUri, "")
	for i, change := range []func(answer *sidecarComputeInvoiceAnswer){
		func(answer *sidecarComputeInvoiceAnswer) { answer.quantity = 1 },
		func(answer *sidecarComputeInvoiceAnswer) { answer.networkWarning = "" },
		func(answer *sidecarComputeInvoiceAnswer) { answer.asset = CryptoAssetEth },
		func(answer *sidecarComputeInvoiceAnswer) { answer.intentId = "" },
		func(answer *sidecarComputeInvoiceAnswer) { answer.network = "" },
		func(answer *sidecarComputeInvoiceAnswer) { answer.amount = "" },
		func(answer *sidecarComputeInvoiceAnswer) { answer.address = "" },
		func(answer *sidecarComputeInvoiceAnswer) { answer.expiresMillis = 0 },
	} {
		changed := answer
		change(&changed)
		if sidecarComputeInvoiceOf(changed, 10, CryptoAssetBtc, step) != nil {
			t.Errorf("case %d is shown", i)
		}
	}
	for _, page := range []string{"http://checkout.example/", "https:///pay", "checkout.example/pay", "javascript:alert(1)", ""} {
		connect.AssertEqual(t, sidecarComputeUrlOpens(page), false)
	}
	connect.AssertEqual(t, sidecarComputeUrlOpens("https://checkout.example/pay"), true)
}

// Credits are said to be there when their one expiry moved, or the balance rose
// by all of them. Work takes from the balance meanwhile, so less proves nothing.
func TestSidecarComputeCreditsAreClaimedOnlyWhenKnown(t *testing.T) {
	before := &sidecarComputeAmounts{balanceNanoUsd: 2_000_000_000, creditExpireMillis: 100}
	for i, test := range []struct {
		before   *sidecarComputeAmounts
		now      *sidecarComputeAmounts
		credited bool
	}{
		{before: before, now: before},
		{before: before, now: &sidecarComputeAmounts{balanceNanoUsd: 11_999_999_999, creditExpireMillis: 100}},
		{before: before, now: &sidecarComputeAmounts{balanceNanoUsd: 12_000_000_000, creditExpireMillis: 100}, credited: true},
		{before: before, now: &sidecarComputeAmounts{balanceNanoUsd: 1_000_000_000, creditExpireMillis: 101}, credited: true},
		{before: nil, now: &sidecarComputeAmounts{balanceNanoUsd: 12_000_000_000}},
		{before: before, now: nil},
	} {
		if credited := test.now.credited(test.before, 10); credited != test.credited {
			t.Errorf("case %d: %v", i, credited)
		}
	}
}

// What a member asked for opens a plan for one who may buy, while it stands and
// while the network's plan does not cover it. It never buys.
func TestSidecarComputeOnlyAnOutstandingRequestOpensAPlan(t *testing.T) {
	request := sidecarComputeRequest{memberId: "member", action: "model", plan: "pro", requestedMillis: 1_800_000_000_000}
	plans := testComputeCatalog()
	plans.requests = []sidecarComputeRequest{request}
	connect.AssertEqual(t, plans.requestPrompt(testComputeDirect, request), sidecarComputePrompt{sheet: SidecarComputeSheetPlans, plan: "pro"})
	connect.AssertEqual(t, plans.testPaid("mini", "stripe").requestPrompt(testComputeDirect, request),
		sidecarComputePrompt{sheet: SidecarComputeSheetUpgrade, plan: "pro"})

	later := request
	later.requestedMillis += 1
	none := sidecarComputePrompt{}
	connect.AssertEqual(t, plans.requestPrompt(testComputeDirect, later), none)
	connect.AssertEqual(t, plans.testPaid("pro", "stripe").requestPrompt(testComputeDirect, request), none)
	connect.AssertEqual(t, plans.testWith(func(catalog *sidecarComputeCatalog) { catalog.mayBuy = false }).requestPrompt(testComputeDirect, request), none)
	connect.AssertEqual(t, plans.testWith(func(catalog *sidecarComputeCatalog) { catalog.requests = nil }).requestPrompt(testComputeDirect, request), none)

	credits := sidecarComputeRequest{memberId: "member", action: "search", plan: "credits", requestedMillis: 1}
	plans.requests = append(plans.requests, credits)
	connect.AssertEqual(t, plans.requestPrompt(testComputeDirect, credits), none)
	connect.AssertEqual(t, plans.testPaid("ultra", "stripe").requestPrompt(testComputeDirect, credits), sidecarComputePrompt{sheet: SidecarComputeSheetCredits})
	connect.AssertEqual(t, plans.testPaid("ultra", "google_play").requestPrompt(testComputePlay, credits),
		sidecarComputePrompt{sheet: SidecarComputeSheetRenewal, plan: "ultra"})
}

// The suggestions go on by use, or by two dismissals.
func TestSidecarComputeSuggestionNeedsUseOrTwoDismissals(t *testing.T) {
	first := SidecarComputeSuggestionBurner
	connect.AssertEqual(t, sidecarComputeSuggestionAfter(first, false), SidecarComputeSuggestionBot)
	connect.AssertEqual(t, sidecarComputeSuggestionAfter(SidecarComputeSuggestionBot, false), SidecarComputeSuggestionCompute)
	connect.AssertEqual(t, sidecarComputeSuggestionAfter(first, true), SidecarComputeSuggestionCompute)
	connect.AssertEqual(t, sidecarComputeSuggestionAfter(SidecarComputeSuggestionCompute, false), SidecarComputeSuggestionDone)
	connect.AssertEqual(t, sidecarComputeSuggestionAfter(SidecarComputeSuggestionDone, true), SidecarComputeSuggestionDone)
}

// The core's answer reads into the same catalog, over the fixture the server's
// tests share. The average month of the comparison is not the reserve's 30 days.
func TestSidecarComputeCatalogOfTheCoresAnswer(t *testing.T) {
	encoded, err := os.ReadFile("testdata/app/compute/tiers-owner.json")
	if err != nil {
		t.Fatal(err)
	}
	plans := &sidecar.ComputeTiers{}
	if err := json.Unmarshal(encoded, plans); err != nil {
		t.Fatal(err)
	}
	if _, err := sidecarComputeCatalogOf(plans); err == nil {
		t.Fatal("a catalog of no network is read")
	}
	networkId := sidecar.NewId()
	plans.NetworkId = &networkId
	catalog, err := sidecarComputeCatalogOf(plans)
	if err != nil {
		t.Fatal(err)
	}
	catalog = catalog.readable()
	connect.AssertEqual(t, len(catalog.plans), 6)
	connect.AssertEqual(t, catalog.networkId, networkId.String())
	connect.AssertEqual(t, catalog.currentPlan(), "mini")
	connect.AssertEqual(t, catalog.planReason(testComputePlay, "pro"), SidecarComputeReasonNone)
	connect.AssertEqual(t, catalog.changeNanoUsd(testComputePlay, "pro"), int64(15_000_000_000))
	// Google Play bills the plan, so one bought elsewhere starts a month of its own
	connect.AssertEqual(t, catalog.changeNanoUsd(testComputeDirect, "pro"), int64(0))
	connect.AssertEqual(t, *catalog.creditRange(testComputeDirect, "card"), sidecarComputeCreditRange{min: 5, max: 500, step: 5})
	connect.AssertEqual(t, catalog.shapeMonths[0].monthNanoUsd, int64(4_380_000_000))
	connect.AssertEqual(t, catalog.sellers[0].reserveNanoUsd, int64(4_320_000_000))

	// a store's plan is changed on the device that bought it, by the name the core verified
	connect.AssertEqual(t, catalog.paid().storeDevice, "")
	plans.Period.StoreDevice = "Dana's\nphone"
	if catalog, err = sidecarComputeCatalogOf(plans); err != nil {
		t.Fatal(err)
	}
	state := &sidecarComputePlansState{catalog: catalog, build: testComputeDirect}
	connect.AssertEqual(t, state.snapshot(1).PaidDeviceName, "Dana's phone")
}
