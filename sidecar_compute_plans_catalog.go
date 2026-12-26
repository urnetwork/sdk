//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_catalog.go -- what the plan sheets (DESIGN-UI T63 to
// T66) may offer, decided from one read of the catalog: which plan is in
// force, which may be bought here and why not, which credits, and whether what
// the person saw is still what would be bought.
//
// Money is in nano-USD, a credit is one dollar, and nothing here rounds. A rule
// answers with an id, never with words. Nothing here imports the sidecar core:
// its answers come in as these types (sidecar_compute_plans_source.go).

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
)

const (
	sidecarComputeNanoUsd = int64(1_000_000_000)

	// the markets a compute plan renews in, as the server names them (§9.4).
	// Play is "google_play" there and was "play" in earlier answers
	sidecarComputeMarketStripe     = "stripe"
	sidecarComputeMarketApple      = "app_store"
	sidecarComputeMarketGoogle     = "google_play"
	sidecarComputeMarketGoogleOnce = "play"

	// its renewal is off, and it lasts until its paid days are over
	sidecarComputePeriodEnding = "ending"
	sidecarComputePeriodEnded  = "ended"

	// the network's plan with UR Pro and no compute plan
	sidecarComputePlanPro = "network_pro"

	// the credit method that is not a coin
	sidecarComputeMethodCard = "card"
)

// The compute plans, the smallest first.
var sidecarComputeTiers = []string{"mini", "pro", "ultra"}

// The coins an invoice can ask for, in the order they are offered.
var sidecarComputeCoins = []string{
	CryptoAssetUsdcSolana, CryptoAssetZec, CryptoAssetXmr, CryptoAssetTao, CryptoAssetBtc, CryptoAssetEth, CryptoAssetSol,
}

// The actions that can need compute (§48.15). An action's kind is all that is
// ever sent or shown of it, never the work.
var sidecarComputeActions = []string{"model", "enclave", "search", "storage"}

// One plan of the catalog, a network's or a compute plan.
type sidecarComputePlan struct {
	plan string
	// the compute plan's tier, equal to plan; "" for a network's plan
	tier           string
	name           string
	monthNanoUsd   int64
	computeCredits int64
	// what lies with URnetwork without credit, a Team's for each paid seat; 0 for
	// none, or not said
	storageByteCount int64
	appleProductId   string
	playProductId    string
}

// The compute plan being paid for.
type sidecarComputePeriod struct {
	tier        string
	state       string
	market      string
	startMillis int64
	endMillis   int64
}

// A compute plan that another store bills, beside the one in force (COMPUTE
// §48.6). Its paid days were added to that one.
type sidecarComputeOtherPlan struct {
	tier   string
	market string
	// a SidecarComputeRenewal* value
	renewal string
	// its next bill where it renews, else the end of its paid days
	endMillis int64
}

// What becomes of a compute plan's renewal in the store that bills it. Keep
// these untyped so gomobile exports them on every app platform.
const (
	// it bills again until the person ends it in its store
	SidecarComputeRenewalOn = "on"
	// the service ends it, so the person has nothing to do
	SidecarComputeRenewalStopping = "stopping"
	// it bills no more
	SidecarComputeRenewalOff = "off"
)

// Pay as you go, which is set up on the web.
type sidecarComputePaygo struct {
	state              string
	capNanoUsd         int64
	blockNanoUsd       int64
	periodAddedNanoUsd int64
}

// What credits may be bought: a range for a card, and one for a coin.
type sidecarComputeCreditPrices struct {
	stepNanoUsd      int64
	cardMinNanoUsd   int64
	cardMaxNanoUsd   int64
	cryptoMinNanoUsd int64
	cryptoMaxNanoUsd int64
}

// A seller's price for a shape: by the hour, and for the 30 days a reserve
// covers.
type sidecarComputeSeller struct {
	shape          string
	provider       string
	hourNanoUsd    int64
	reserveNanoUsd int64
}

// A shape's price in an average month, for the comparison alone. A reserve is
// exactly 30 days, and the two are never mixed.
type sidecarComputeShapeMonth struct {
	shape        string
	monthNanoUsd int64
}

// A member's request to those who may buy.
type sidecarComputeRequest struct {
	memberId string
	// as this device names the member, "" when it can't
	memberName      string
	action          string
	plan            string
	requestedMillis int64
}

// One read of the catalog, for the network it was read for. Never written once
// it is made.
type sidecarComputeCatalog struct {
	networkId   string
	networkPlan string
	salesOpen   bool
	// why no plan is sold to this network where others can buy one, "" for none
	notForSale string
	mayBuy     bool
	plans      []sidecarComputePlan
	// nil when the catalog sells none
	credits     *sidecarComputeCreditPrices
	sellers     []sidecarComputeSeller
	shapeMonths []sidecarComputeShapeMonth
	// the privacy tiers of the sellers, as the core says them
	tierIds sidecarModelTierIds
	// 0 when the catalog has no price
	storageGbMonthNanoUsd int64
	searchNanoUsd         int64
	// nil when no compute plan is paid for
	period *sidecarComputePeriod
	// nil when no other store bills a plan beside it
	other    *sidecarComputeOtherPlan
	paygo    *sidecarComputePaygo
	requests []sidecarComputeRequest
	// the source's own answer this was read from, only given back to it: what a
	// plan is bought by is the answer that was shown
	origin any
}

// The price list as the sheets use it. The rest of it is for others.
type sidecarComputePriceList struct {
	Credits *struct {
		StepNanoUsd      int64 `json:"step_nano_usd"`
		CardMinNanoUsd   int64 `json:"card_min_nano_usd"`
		CardMaxNanoUsd   int64 `json:"card_max_nano_usd"`
		CryptoMinNanoUsd int64 `json:"crypto_min_nano_usd"`
		CryptoMaxNanoUsd int64 `json:"crypto_max_nano_usd"`
	} `json:"credits"`
	EnclaveOffers []struct {
		Shape          string `json:"shape_id"`
		Provider       string `json:"provider"`
		HourNanoUsd    int64  `json:"hour_nano_usd"`
		ReserveNanoUsd int64  `json:"reserve_nano_usd"`
	} `json:"enclave_offers"`
	Enclaves []struct {
		Shape        string `json:"shape_id"`
		MonthNanoUsd int64  `json:"month_nano_usd"`
	} `json:"enclaves"`
	StorageGbMonthNanoUsd int64 `json:"storage_gb_month_nano_usd"`
	SearchNanoUsd         int64 `json:"search_nano_usd"`
}

// Reads the price list into the catalog as it is made. A range a sheet can't use
// is told apart where it is offered (creditRange).
func (self *sidecarComputeCatalog) setPrices(priceList json.RawMessage) error {
	prices := &sidecarComputePriceList{}
	if err := json.Unmarshal(priceList, prices); err != nil {
		return err
	}
	self.storageGbMonthNanoUsd, self.searchNanoUsd = prices.StorageGbMonthNanoUsd, prices.SearchNanoUsd
	if credits := prices.Credits; credits != nil {
		self.credits = &sidecarComputeCreditPrices{
			stepNanoUsd: credits.StepNanoUsd, cardMinNanoUsd: credits.CardMinNanoUsd, cardMaxNanoUsd: credits.CardMaxNanoUsd,
			cryptoMinNanoUsd: credits.CryptoMinNanoUsd, cryptoMaxNanoUsd: credits.CryptoMaxNanoUsd,
		}
	}
	for _, offer := range prices.EnclaveOffers {
		self.sellers = append(self.sellers, sidecarComputeSeller{
			shape: offer.Shape, provider: offer.Provider, hourNanoUsd: offer.HourNanoUsd, reserveNanoUsd: offer.ReserveNanoUsd,
		})
	}
	for _, month := range prices.Enclaves {
		self.shapeMonths = append(self.shapeMonths, sidecarComputeShapeMonth{shape: month.Shape, monthNanoUsd: month.MonthNanoUsd})
	}
	return nil
}

// The catalog with only the plans that can be shown: named, priced and alone
// under their id. A plan this version does not know is left out rather than
// closing every purchase with it, so a seventh plan can be added on the server.
func (self *sidecarComputeCatalog) readable() *sidecarComputeCatalog {
	counts := map[string]int{}
	for _, plan := range self.plans {
		counts[plan.plan] += 1
	}
	next := *self
	next.plans = []sidecarComputePlan{}
	for _, id := range []string{"community", "network_pro", "mini", "pro", "ultra", "team"} {
		if counts[id] != 1 {
			continue
		}
		index := slices.IndexFunc(self.plans, func(plan sidecarComputePlan) bool { return plan.plan == id })
		plan := self.plans[index]
		compute := slices.Contains(sidecarComputeTiers, id)
		switch {
		case plan.name == "" || plan.monthNanoUsd < 0:
			continue
		case compute && (plan.tier != id || plan.computeCredits <= 0):
			continue
		case !compute && plan.tier != "":
			continue
		}
		next.plans = append(next.plans, plan)
	}
	return &next
}

// The plan, nil when the catalog has none by that id.
func (self *sidecarComputeCatalog) plan(id string) *sidecarComputePlan {
	for i := range self.plans {
		if self.plans[i].plan == id {
			return &self.plans[i]
		}
	}
	return nil
}

// The compute plan in force, nil for none. The server leaves out one that
// ended, and an older answer names it ended.
func (self *sidecarComputeCatalog) paid() *sidecarComputePeriod {
	if self.period == nil || self.period.state == sidecarComputePeriodEnded {
		return nil
	}
	return self.period
}

// The compute plan in force when it renews where this build buys, so another one
// is a change of it: the store prorates it, and no second plan begins. nil when
// there is none, or when another store bills it.
func (self *sidecarComputeCatalog) paidHere(build sidecarComputeBuild) *sidecarComputePeriod {
	if paid := self.paid(); paid != nil && build.sells(paid.market) {
		return paid
	}
	return nil
}

// The plan in force that another store bills, which a plan bought here takes
// over from: its paid days are added to the new one, and its renewal ends, by
// the service, or by the person where the store lets only them. It is said
// before the person pays. nil for none.
func (self *sidecarComputeCatalog) takesOver(build sidecarComputeBuild) *sidecarComputeOtherPlan {
	paid := self.paid()
	if paid == nil || build.market == "" || self.paidHere(build) != nil {
		return nil
	}
	left := &sidecarComputeOtherPlan{
		tier: paid.tier, market: sidecarComputeMarketOf(paid.market), renewal: SidecarComputeRenewalStopping, endMillis: paid.endMillis,
	}
	switch {
	case paid.state == sidecarComputePeriodEnding:
		left.renewal = SidecarComputeRenewalOff
	case left.market == sidecarComputeMarketApple:
		left.renewal = SidecarComputeRenewalOn
	}
	return left
}

// The plan in force: the compute plan, else the network's.
func (self *sidecarComputeCatalog) currentPlan() string {
	if paid := self.paid(); paid != nil {
		return paid.tier
	}
	return self.networkPlan
}

// The amounts of credits on sale, in dollars: none when the range is not whole
// steps. The bounds come from a price list read over the network, so they are
// checked before anything is counted from them.
type sidecarComputeCreditRange struct {
	min  int64
	max  int64
	step int64
}

func (self *sidecarComputeCreditRange) contains(credits int64) bool {
	return self != nil && self.min <= credits && credits <= self.max && credits%self.step == 0
}

// The nearest amount on sale at or under credits, the least one when all are
// above it.
func (self *sidecarComputeCreditRange) lowered(credits int64) int64 {
	credits = min(max(credits, self.min), self.max)
	return credits - credits%self.step
}

// The most steps a credit range may have. A catalog past it is not one of ours.
const sidecarComputeCreditStepMaxCount = 100

// Whether credits are sold: with the plans, and also to a network whose own devices
// hold its storage, since credits need none of it with URnetwork.
func (self *sidecarComputeCatalog) creditsOpen() bool {
	return self.salesOpen || self.notForSale == SidecarComputeReasonOwnStorage
}

// What a card, or the coin, can buy here; nil for nothing.
func (self *sidecarComputeCatalog) creditRange(build sidecarComputeBuild, method string) *sidecarComputeCreditRange {
	prices := self.credits
	if !self.mayBuy || !self.creditsOpen() || !build.direct || prices == nil {
		return nil
	}
	step := prices.stepNanoUsd
	if step <= 0 || step%sidecarComputeNanoUsd != 0 ||
		prices.cardMinNanoUsd < step || prices.cardMinNanoUsd%step != 0 ||
		prices.cardMaxNanoUsd < prices.cardMinNanoUsd || prices.cardMaxNanoUsd%step != 0 ||
		sidecarComputeCreditStepMaxCount < prices.cardMaxNanoUsd/step {
		return nil
	}
	least, most := prices.cardMinNanoUsd, prices.cardMaxNanoUsd
	if method != sidecarComputeMethodCard {
		if !slices.Contains(sidecarComputeCoins, method) || prices.cryptoMinNanoUsd <= 0 ||
			prices.cryptoMaxNanoUsd < prices.cryptoMinNanoUsd || most < prices.cryptoMinNanoUsd {
			return nil
		}
		// a coin sells the card's amounts that are inside its own range
		least = max(least, (prices.cryptoMinNanoUsd+step-1)/step*step)
		most = min(most, prices.cryptoMaxNanoUsd/step*step)
		if most < least {
			return nil
		}
	}
	return &sidecarComputeCreditRange{
		min:  least / sidecarComputeNanoUsd,
		max:  most / sidecarComputeNanoUsd,
		step: step / sidecarComputeNanoUsd,
	}
}

// What this build may sell. It is decided from how the build reached the
// device, never from what an app says it may do.
type sidecarComputeBuild struct {
	// the market a plan bought here renews in, "" when this build sells none
	market string
	// a card checkout, a coin and a link to the web are allowed. A store build
	// has none of them
	direct bool
	// it is ur.io's own page
	page bool
	// the service takes pay as you go's change from an app too
	paygoInApps bool
	// a store's test build, in which nothing can be bought
	beta bool
}

func sidecarComputeBuildOf(distribution string, beta bool) sidecarComputeBuild {
	switch distribution {
	case ClientDistributionPlay:
		return sidecarComputeBuild{market: sidecarComputeMarketGoogle, beta: beta}
	case ClientDistributionAppStore:
		return sidecarComputeBuild{market: sidecarComputeMarketApple, beta: beta}
	case ClientDistributionMacDirect, ClientDistributionAndroidDirect, ClientDistributionSolanaDapp, ClientDistributionEthosDapp,
		ClientDistributionWindows, ClientDistributionLinux, ClientDistributionLinuxAppimage, ClientDistributionLinuxFlatpak:
		return sidecarComputeBuild{market: sidecarComputeMarketStripe, direct: true}
	case ClientDistributionWeb:
		return sidecarComputeBuild{market: sidecarComputeMarketStripe, direct: true, page: true}
	}
	return sidecarComputeBuild{}
}

// Whether a store sells for this build.
func (self sidecarComputeBuild) store() bool {
	return self.market == sidecarComputeMarketGoogle || self.market == sidecarComputeMarketApple
}

// Whether the card company's own page may open from here. A store's build has no
// link to it, and what a card pays for is managed on ur.io, as Account does it.
func (self sidecarComputeBuild) opensCardPage() bool {
	return self.direct
}

// Whether a plan of market is changed where this build buys.
func (self sidecarComputeBuild) sells(market string) bool {
	return self.market != "" && sidecarComputeMarketOf(market) == self.market
}

// Whether store, as the subscription balance names the one that renews UR Pro,
// is the one this build buys in.
func (self sidecarComputeBuild) renewsPro(store string) bool {
	return self.store() && self.market == sidecarComputeProMarket(store)
}

// The market of a store that renews UR Pro, as the subscription details name
// it. "" for one that sells no compute plan.
func sidecarComputeProMarket(store string) string {
	switch store {
	case "google":
		return sidecarComputeMarketGoogle
	case "apple":
		return sidecarComputeMarketApple
	case "stripe":
		return sidecarComputeMarketStripe
	}
	return ""
}

// UR Pro's renewal in one store.
type sidecarComputeProRenewal struct {
	market      string
	renewMillis int64
}

// The renewals of UR Pro that go on beside the compute plan in force, which
// includes Pro, the next first. Each is ended where it was bought, and the
// plan's own store ended its own. Nothing is said before a compute plan is paid
// for ("Paying is always easy"), nor to a person who may not buy.
func (self *sidecarComputeCatalog) proRenewals(renewals []sidecarComputeProRenewal) []sidecarComputeProRenewal {
	paid := self.paid()
	if paid == nil || !self.mayBuy {
		return nil
	}
	market := sidecarComputeMarketOf(paid.market)
	kept := slices.DeleteFunc(slices.Clone(renewals), func(renewal sidecarComputeProRenewal) bool {
		return renewal.market == market
	})
	slices.SortFunc(kept, func(a sidecarComputeProRenewal, b sidecarComputeProRenewal) int {
		return cmp.Or(cmp.Compare(a.renewMillis, b.renewMillis), cmp.Compare(a.market, b.market))
	})
	return kept
}

// The market by its one name.
func sidecarComputeMarketOf(market string) string {
	if market == sidecarComputeMarketGoogleOnce {
		return sidecarComputeMarketGoogle
	}
	return market
}

// The store's product of the plan for this build, "" when the catalog names
// another. A store sells the monthly compute plans and nothing else, so an id
// that is not the plan's own is never opened.
func (self sidecarComputeBuild) productId(catalog *sidecarComputeCatalog, plan *sidecarComputePlan) string {
	productOf := func(plan *sidecarComputePlan) string {
		if self.market == sidecarComputeMarketApple {
			return plan.appleProductId
		}
		return plan.playProductId
	}
	productId := productOf(plan)
	if !self.store() || plan.tier == "" || productId != "compute."+plan.tier+".monthly" {
		return ""
	}
	for i := range catalog.plans {
		if other := &catalog.plans[i]; other.plan != plan.plan && productOf(other) == productId {
			return ""
		}
	}
	return productId
}

// Why a plan can't be bought with one press here, "" when it can. An app has
// one line of words for each.
const (
	SidecarComputeReasonNone = ""
	// the catalog has no such plan, or none is chosen
	SidecarComputeReasonNoPlan = "no_plan"
	// the person may not buy for this network: T66 asks those who may
	SidecarComputeReasonMayNotBuy   = "may_not_buy"
	SidecarComputeReasonSalesClosed = "sales_closed"
	// the network's own devices hold its settings and files, and a plan needs them
	// with URnetwork, where they can't be moved yet. A Team's page says it too
	SidecarComputeReasonOwnStorage = "own_storage"
	// it is the plan in force
	SidecarComputeReasonCurrentPlan = "current_plan"
	// it is smaller than the plan in force. Only a larger one starts now
	SidecarComputeReasonSmallerPlan = "smaller_plan"
	// a store's test build sells nothing
	SidecarComputeReasonBetaBuild = "beta_build"
	// this build has no way to sell
	SidecarComputeReasonNotSoldHere = "not_sold_here"
	// the store does not have the plan
	SidecarComputeReasonStoreMissing = "store_missing"
	// the service did not say the plan's price, or that of the plan in force, which
	// it must be larger than. Its row says so (SidecarComputePriceMissing)
	SidecarComputeReasonNoPrice = "no_price"
)

// Why the plan can't be bought here now, "" when it can. A plan another store
// bills stops nothing (takesOver).
func (self *sidecarComputeCatalog) planReason(build sidecarComputeBuild, planId string) string {
	plan := self.plan(planId)
	paid := self.paid()
	switch {
	case plan == nil || plan.tier == "":
		return SidecarComputeReasonNoPlan
	case !self.mayBuy:
		return SidecarComputeReasonMayNotBuy
	case !self.salesOpen && self.notForSale == SidecarComputeReasonOwnStorage:
		return SidecarComputeReasonOwnStorage
	case !self.salesOpen:
		return SidecarComputeReasonSalesClosed
	case paid != nil && paid.tier == plan.tier:
		return SidecarComputeReasonCurrentPlan
	case build.beta:
		return SidecarComputeReasonBetaBuild
	case build.market == "":
		return SidecarComputeReasonNotSoldHere
	case plan.monthNanoUsd == 0:
		return SidecarComputeReasonNoPrice
	}
	if paid != nil {
		current := self.plan(paid.tier)
		switch {
		case current == nil:
			return SidecarComputeReasonNoPlan
		case current.monthNanoUsd == 0:
			return SidecarComputeReasonNoPrice
		case plan.monthNanoUsd <= current.monthNanoUsd:
			return SidecarComputeReasonSmallerPlan
		}
	}
	if build.store() && build.productId(self, plan) == "" {
		return SidecarComputeReasonStoreMissing
	}
	return SidecarComputeReasonNone
}

// The most a change to the plan can add to this month: the difference of the
// two prices. The market takes off the part of the month that is gone. 0 when
// no compute plan is in force, or another store bills it: the new one then
// starts with a month of its own.
func (self *sidecarComputeCatalog) changeNanoUsd(build sidecarComputeBuild, planId string) int64 {
	paid := self.paidHere(build)
	if paid == nil {
		return 0
	}
	plan, current := self.plan(planId), self.plan(paid.tier)
	if plan == nil || current == nil || plan.monthNanoUsd == 0 || current.monthNanoUsd == 0 {
		return 0
	}
	return max(0, plan.monthNanoUsd-current.monthNanoUsd)
}

// Everything the person agrees to with one press, as one value: the plan, its
// price and credits, the network it is for, and the plan it takes the place of
// (QD-1983). storePrice is the store's own price as it was shown.
func (self *sidecarComputeCatalog) planOfferId(planId string, storePrice string) string {
	plan := self.plan(planId)
	if plan == nil {
		return ""
	}
	period := sidecarComputePeriod{}
	if self.period != nil {
		period = *self.period
	}
	return sidecarDigestOf(
		"plan", self.networkId, self.networkPlan, self.mayBuy, self.salesOpen,
		*plan, period, storePrice,
	)
}

// The same for credits.
func (self *sidecarComputeCatalog) creditsOfferId(credits int64, method string) string {
	return sidecarDigestOf("credits", self.networkId, credits, method)
}

// Whether the plan may be bought from this catalog on what the person saw of
// reviewed: the same plan at the same price, for the same network and the same
// paid period.
func (self *sidecarComputeCatalog) matchesReview(reviewed *sidecarComputeCatalog, planId string) bool {
	if reviewed == nil || self.networkId == "" || self.networkId != reviewed.networkId ||
		!self.mayBuy || !self.salesOpen || !reviewed.mayBuy || !reviewed.salesOpen {
		return false
	}
	plan, shown := self.plan(planId), reviewed.plan(planId)
	if plan == nil || shown == nil || plan.tier == "" || *plan != *shown || self.networkPlan != reviewed.networkPlan {
		return false
	}
	if self.period == nil || reviewed.period == nil {
		return self.period == nil && reviewed.period == nil
	}
	return *self.period == *reviewed.period
}

// The sheets, each a screen of DESIGN-UI. Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarComputeSheetNone = ""
	// T63, the compute plans
	SidecarComputeSheetPlans = "tiers"
	// T64, the next plan
	SidecarComputeSheetUpgrade = "upgrade"
	// T65, credits, and the invoice of a coin
	SidecarComputeSheetCredits = "credits"
	// T64's last line, where nothing more can be bought here: when the month
	// starts again
	SidecarComputeSheetRenewal = "renewal"
	// T66, ask those who may buy
	SidecarComputeSheetRequest = "request"
	// what keeping a file costs, before it is kept
	SidecarComputeSheetStorage = "storage"
	// T67, a new enclave for mail and search, or one for agents
	SidecarComputeSheetIndexer = "enclave"
	SidecarComputeSheetTask    = "task"
)

// What a sheet opens with.
type sidecarComputePrompt struct {
	sheet string
	// the plan it suggests, "credits" where the largest plan is in force
	plan string
	// pay as you go reached its cap, which is raised on the web
	raiseCap bool
}

// Which sheet the action needs, where no core is linked to say it: the core's
// own rule (ComputeTiers.Upsell), which a test holds this to. asked is whether
// the person opened it: something then always opens, also while pay as you go
// covers it.
func (self *sidecarComputeCatalog) actionPrompt(build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt {
	if !slices.Contains(sidecarComputeActions, action) {
		return sidecarComputePrompt{}
	}
	raiseCap := false
	if paygo := self.paygo; paygo != nil && paygo.state == "on" {
		covered := 0 < paygo.blockNanoUsd && paygo.blockNanoUsd <= paygo.capNanoUsd-paygo.periodAddedNanoUsd
		if covered && !asked {
			return sidecarComputePrompt{}
		}
		raiseCap = !covered && self.mayBuy && build.direct
	}
	paid := self.paid()
	next := ""
	switch {
	case paid == nil && action == "model":
		next = "pro"
	case paid == nil:
		next = "mini"
	case paid.tier == "mini":
		next = "pro"
	case paid.tier == "pro":
		next = "ultra"
	case paid.tier == "ultra":
		next = "credits"
	default:
		return sidecarComputePrompt{}
	}
	prompt := sidecarComputePrompt{plan: next, raiseCap: raiseCap}
	switch {
	case !self.mayBuy:
		prompt.sheet = SidecarComputeSheetRequest
	case paid == nil:
		prompt.sheet = SidecarComputeSheetPlans
	case next != "credits":
		prompt.sheet = SidecarComputeSheetUpgrade
	case self.creditRange(build, sidecarComputeMethodCard) != nil:
		prompt.sheet = SidecarComputeSheetCredits
	default:
		prompt.sheet, prompt.plan = SidecarComputeSheetRenewal, paid.tier
	}
	return prompt
}

// What a member's request opens for one who may buy. It shows a plan and
// confirms nothing. Sheet is empty for a request that no longer stands or that
// the network's plan covers now.
func (self *sidecarComputeCatalog) requestPrompt(build sidecarComputeBuild, request sidecarComputeRequest) sidecarComputePrompt {
	none := sidecarComputePrompt{}
	if !self.mayBuy || !slices.Contains(self.requests, request) || request.requestedMillis <= 0 || request.memberId == "" ||
		!slices.Contains(sidecarComputeActions, request.action) {
		return none
	}
	paid := self.paid()
	if request.plan == "credits" {
		switch {
		case paid == nil || paid.tier != "ultra":
			return none
		case self.creditRange(build, sidecarComputeMethodCard) != nil:
			return sidecarComputePrompt{sheet: SidecarComputeSheetCredits}
		}
		return sidecarComputePrompt{sheet: SidecarComputeSheetRenewal, plan: paid.tier}
	}
	plan := self.plan(request.plan)
	switch {
	case plan == nil || plan.tier == "":
		return none
	case paid == nil:
		return sidecarComputePrompt{sheet: SidecarComputeSheetPlans, plan: plan.tier}
	}
	if current := self.plan(paid.tier); current == nil || plan.monthNanoUsd != 0 && plan.monthNanoUsd <= current.monthNanoUsd {
		return none
	}
	return sidecarComputePrompt{sheet: SidecarComputeSheetUpgrade, plan: plan.tier}
}

// Dollars as nano-USD, the most there is when they do not fit.
func sidecarComputeCreditsNanoUsd(credits int64) int64 {
	if math.MaxInt64/sidecarComputeNanoUsd < credits {
		return math.MaxInt64
	}
	return credits * sidecarComputeNanoUsd
}
