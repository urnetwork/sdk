//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_sale.go -- what the plan sheets sell in this build, and which
// sheet an action or a member's request needs. ur.io's page sells in the account's
// own program, and its Worker needs only the catalog's prices of machines
// (sidecar_enclave_launch.go).

import "slices"

// The coins an invoice can ask for, in the order they are offered.
var sidecarComputeCoins = []string{
	CryptoAssetUsdcSolana, CryptoAssetZec, CryptoAssetXmr, CryptoAssetTao, CryptoAssetBtc, CryptoAssetEth, CryptoAssetSol,
}

// The actions that can need compute (§48.15). An action's kind is all that is
// ever sent or shown of it, never the work.
var sidecarComputeActions = []string{"model", "enclave", "search", "storage"}

// What a card, or the coin, can buy here; nil for nothing.
func (self *sidecarComputeCatalog) creditRange(build sidecarComputeBuild, method string) *sidecarComputeCreditRange {
	prices := self.credits
	if !self.mayBuy || !self.creditOpen || !build.direct || prices == nil {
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

// Whether credits are sold while no compute plan is, since the enclave a plan
// promises can't run yet. What needs compute leads to credits then.
func (self *sidecarComputeCatalog) creditsAlone(build sidecarComputeBuild) bool {
	return !self.salesOpen && self.notForSale == "" && self.creditRange(build, sidecarComputeMethodCard) != nil
}

func sidecarComputeBuildOf(distribution string, beta bool) sidecarComputeBuild {
	switch distribution {
	case ClientDistributionPlay:
		return sidecarComputeBuild{market: sidecarComputeMarketGoogle, beta: beta, storePaygo: sidecarComputePaygoInPlay}
	case ClientDistributionAppStore:
		return sidecarComputeBuild{market: sidecarComputeMarketApple, beta: beta, storePaygo: sidecarComputePaygoInAppStore}
	case ClientDistributionMacDirect, ClientDistributionAndroidDirect, ClientDistributionSolanaDapp, ClientDistributionEthosDapp,
		ClientDistributionWindows, ClientDistributionLinux, ClientDistributionLinuxAppimage, ClientDistributionLinuxFlatpak:
		return sidecarComputeBuild{market: sidecarComputeMarketStripe, direct: true}
	case ClientDistributionWeb:
		return sidecarComputeBuild{market: sidecarComputeMarketStripe, direct: true, page: true}
	}
	return sidecarComputeBuild{}
}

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
	case self.creditsAlone(build):
		prompt.sheet, prompt.plan = SidecarComputeSheetCredits, "credits"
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
	if plan == nil || plan.tier == "" {
		return none
	}
	if paid != nil {
		if current := self.plan(paid.tier); current == nil || plan.monthNanoUsd != 0 && plan.monthNanoUsd <= current.monthNanoUsd {
			return none
		}
	}
	switch {
	case self.creditsAlone(build):
		return sidecarComputePrompt{sheet: SidecarComputeSheetCredits}
	case paid == nil:
		return sidecarComputePrompt{sheet: SidecarComputeSheetPlans, plan: plan.tier}
	}
	return sidecarComputePrompt{sheet: SidecarComputeSheetUpgrade, plan: plan.tier}
}
