//go:build !ios_extension && !js

package sdk

// sidecar_compute_plans_source.go -- the plan sheets over the sidecar: the
// network's plans, balance, checkouts and requests, in process or through the
// daemon (sidecar_compute.go), and a store's proof over the app's own Api.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"

	"github.com/urnetwork/sidecar"
)

// Bound to the network the Sidecar was enrolled in when the sheets opened.
type sidecarComputePlansCoreSource struct {
	*sidecarNetworkMember
	compute *SidecarCompute
}

func newSidecarComputePlansSource(owner *Sidecar, api *Api) sidecarComputePlansSource {
	return newSidecarComputePlansCoreSource(owner, api)
}

func newSidecarComputePlansCoreSource(owner *Sidecar, api *Api) *sidecarComputePlansCoreSource {
	return &sidecarComputePlansCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api), compute: owner.Compute()}
}

// What a read's error tells the sheet.
func sidecarComputePlansReadError(err error) error {
	var refusal *sidecarComputeRefusalError
	var apiErr *sidecar.SidecarApiError
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errSidecarComputeNoCore), errors.Is(err, ErrSidecarComputeNotBuilt):
		return &sidecarReadError{state: SidecarReadUnavailable}
	case errors.As(err, &refusal):
		return &sidecarReadError{id: sidecarComputeErrorIdOf(refusal.code)}
	case errors.As(err, &apiErr) && apiErr.Code != "":
		return &sidecarReadError{id: sidecarComputeErrorIdOf(apiErr.Code)}
	case errors.Is(err, errSidecarRemoteOffline), errors.As(err, &netErr):
		return &sidecarReadError{offline: true}
	}
	return err
}

// What the error of an act tells. sent is whether the request may have left:
// one that did not, or that was refused, changed nothing.
func sidecarComputePlansActError(err error, sent bool) error {
	var refusal *sidecarComputeRefusalError
	var apiErr *sidecar.SidecarApiError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errSidecarComputeReviewMoved):
		return &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	case errors.As(err, &refusal):
		return &sidecarComputeActError{id: sidecarComputeErrorIdOf(refusal.code), refused: true}
	case errors.As(err, &apiErr) && apiErr.Code != "":
		return &sidecarComputeActError{id: sidecarComputeErrorIdOf(apiErr.Code), refused: true}
	}
	id, _ := sidecarComputeActErrorOf(sidecarComputePlansReadError(err))
	return &sidecarComputeActError{id: id, refused: !sent}
}

func (self *sidecarComputePlansCoreSource) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	word, plans, err := self.compute.tiers(ctx)
	if err == nil {
		if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
			err = &sidecarComputeRefusalError{code: refusal.Code}
		}
	}
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	return sidecarComputeCatalogOf(plans)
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

func sidecarComputeCatalogOf(plans *sidecar.ComputeTiers) (*sidecarComputeCatalog, error) {
	if plans == nil || plans.NetworkId == nil {
		return nil, errSidecarComputeRequest
	}
	prices := &sidecarComputePriceList{}
	if err := json.Unmarshal(plans.PriceList, prices); err != nil {
		return nil, err
	}
	catalog := &sidecarComputeCatalog{
		networkId: plans.NetworkId.String(), networkPlan: plans.NetworkPlan, salesOpen: plans.SalesOpen, mayBuy: plans.MayBuy,
		storageGbMonthNanoUsd: prices.StorageGbMonthNanoUsd, searchNanoUsd: prices.SearchNanoUsd, origin: plans,
	}
	for _, plan := range plans.Plans {
		if plan != nil {
			catalog.plans = append(catalog.plans, sidecarComputePlan{
				plan: plan.Plan, tier: plan.Tier, name: plan.Name, monthNanoUsd: plan.MonthNanoUsd, computeCredits: plan.ComputeCredits,
				appleProductId: plan.AppStoreProductId, playProductId: plan.PlayProductId,
			})
		}
	}
	if credits := prices.Credits; credits != nil {
		catalog.credits = &sidecarComputeCreditPrices{
			stepNanoUsd: credits.StepNanoUsd, cardMinNanoUsd: credits.CardMinNanoUsd, cardMaxNanoUsd: credits.CardMaxNanoUsd,
			cryptoMinNanoUsd: credits.CryptoMinNanoUsd, cryptoMaxNanoUsd: credits.CryptoMaxNanoUsd,
		}
	}
	for _, offer := range prices.EnclaveOffers {
		catalog.sellers = append(catalog.sellers, sidecarComputeSeller{
			shape: offer.Shape, provider: offer.Provider, hourNanoUsd: offer.HourNanoUsd, reserveNanoUsd: offer.ReserveNanoUsd,
		})
	}
	for _, month := range prices.Enclaves {
		catalog.shapeMonths = append(catalog.shapeMonths, sidecarComputeShapeMonth{shape: month.Shape, monthNanoUsd: month.MonthNanoUsd})
	}
	if period := plans.Period; period != nil {
		catalog.period = &sidecarComputePeriod{
			tier: period.Tier, state: period.State, market: period.Market, startMillis: period.StartMs, endMillis: period.EndMs,
		}
	}
	if paygo := plans.Paygo; paygo != nil {
		catalog.paygo = &sidecarComputePaygo{
			state: paygo.State, capNanoUsd: paygo.CapNanoUsd, blockNanoUsd: paygo.BlockNanoUsd, periodAddedNanoUsd: paygo.PeriodBlocksNanoUsd,
		}
	}
	for _, request := range plans.Requests {
		if request != nil {
			// this device has no name for a member yet, and the id is not one
			catalog.requests = append(catalog.requests, sidecarComputeRequest{
				memberId: request.MemberId, action: request.Action, plan: request.Plan, requestedMillis: request.RequestedMs,
			})
		}
	}
	return catalog, nil
}

func (self *sidecarComputePlansCoreSource) balance(ctx context.Context) (*sidecarComputeAmounts, error) {
	client, remote, err := self.compute.backend()
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	var balance *sidecar.ComputeBalance
	if remote == nil {
		balance, err = client.BalanceView(ctx)
	} else {
		var word string
		word, err = sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeBalance, &sidecarControlComputeParams{Network: sidecarSupportNetwork(remote)}, false)
		if refusal := sidecarComputeRemoteRefusal(word); err == nil && refusal != nil {
			err = &sidecarComputeRefusalError{code: refusal.Code}
		}
		if err == nil {
			balance = &sidecar.ComputeBalance{}
			err = json.Unmarshal([]byte(word), balance)
		}
	}
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	amounts := &sidecarComputeAmounts{availableNanoUsd: balance.AvailableNanoUsd, balanceNanoUsd: balance.BalanceNanoUsd}
	if balance.CreditExpireTime != nil {
		amounts.creditExpireMillis = balance.CreditExpireTime.UnixMilli()
	}
	for _, reserve := range balance.Reserves {
		if reserve != nil {
			amounts.reserves = append(amounts.reserves, sidecarComputeReserve{
				enclaveId: reserve.EnclaveId.String(), endMillis: reserve.PeriodEndMs, leftNanoUsd: reserve.LeftNanoUsd, open: reserve.Open,
			})
		}
	}
	return amounts, nil
}

// The core's own rule of which sheet an action needs, on the catalog held.
func sidecarComputeCorePrompt(catalog *sidecarComputeCatalog, build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt {
	tiers := &sidecar.ComputeTiers{MayBuy: catalog.mayBuy, SalesOpen: catalog.salesOpen}
	if period := catalog.period; period != nil {
		tiers.Period = &sidecar.ComputePeriod{Tier: period.tier, State: period.state, Market: period.market, StartMs: period.startMillis, EndMs: period.endMillis}
	}
	if paygo := catalog.paygo; paygo != nil {
		tiers.Paygo = &sidecar.ComputePaygo{
			State: paygo.state, CapNanoUsd: paygo.capNanoUsd, BlockNanoUsd: paygo.blockNanoUsd, PeriodBlocksNanoUsd: paygo.periodAddedNanoUsd,
		}
	}
	input := sidecar.ComputeAction{
		Action: action, Reason: "balance", CanLink: build.direct,
		CanBuyCredits: catalog.creditRange(build, sidecarComputeMethodCard) != nil,
	}
	upsell := tiers.Upsell(input)
	if asked && upsell.Sheet == "" {
		// pay as you go covers the work. The person still asked to see the plans
		tiers.Paygo = nil
		upsell = tiers.Upsell(input)
	}
	return sidecarComputePrompt{sheet: upsell.Sheet, plan: upsell.Plan, raiseCap: upsell.RaiseCap}
}

func (self *sidecarComputePlansCoreSource) prompt(catalog *sidecarComputeCatalog, build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt {
	return sidecarComputeCorePrompt(catalog, build, action, asked)
}

func (self *sidecarComputePlansCoreSource) subscribe(ctx context.Context, shown *sidecarComputeCatalog, plan string) (*sidecarComputePage, error) {
	tier, ok := sidecar.ParseComputeTier(plan)
	plans, _ := shown.origin.(*sidecar.ComputeTiers)
	if !ok || plans == nil {
		return nil, sidecarComputePlansActError(errSidecarComputeReviewMoved, false)
	}
	finish := self.compute.beginChange()
	checkout, sent, err := self.compute.subscribe(ctx, tier, plans.Review(tier))
	finish(err == nil && checkout.Url == "")
	if err != nil {
		return nil, sidecarComputePlansActError(err, sent)
	}
	return sidecarComputePageOf(checkout), nil
}

func sidecarComputePageOf(checkout *sidecar.ComputeCheckout) *sidecarComputePage {
	page := &sidecarComputePage{url: checkout.Url}
	if !checkout.ExpireTime.IsZero() {
		page.expiresMillis = checkout.ExpireTime.UnixMilli()
	}
	return page
}

func (self *sidecarComputePlansCoreSource) buyCredits(ctx context.Context, credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
	settings := sidecar.DefaultComputeClientSettings()
	if !sidecar.ComputeCreditsSold(settings, credits) {
		return nil, nil, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	if method == sidecarComputeMethodCard {
		checkout, err := self.compute.checkout(ctx, &sidecar.ComputeCheckoutArgs{Credits: credits}, nil)
		if err != nil {
			return nil, nil, sidecarComputePlansActError(err, true)
		}
		return sidecarComputePageOf(checkout), nil, nil
	}
	quantity, err := sidecar.ComputeInvoiceQuantity(settings, credits, method)
	if err != nil {
		return nil, nil, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	client, remote, err := self.compute.backend()
	if err != nil {
		return nil, nil, sidecarComputePlansActError(err, false)
	}
	var invoice *sidecar.ComputeInvoice
	if remote == nil {
		invoice, err = client.Invoice(ctx, credits, method)
	} else {
		var word string
		word, err = sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeInvoice, &sidecarControlComputeInvoice{
			Network: sidecarSupportNetwork(remote), Asset: method, Usd: credits,
		}, false)
		if refusal := sidecarComputeRemoteRefusal(word); err == nil && refusal != nil {
			err = &sidecarComputeRefusalError{code: refusal.Code}
		}
		if err == nil {
			invoice, err = sidecar.ReadComputeInvoice([]byte(word), method, quantity)
		}
	}
	if err != nil {
		return nil, nil, sidecarComputePlansActError(err, true)
	}
	return nil, &sidecarComputeInvoiceAnswer{
		intentId: invoice.IntentId, asset: invoice.Asset, quantity: invoice.Quantity, network: invoice.Network,
		networkWarning: invoice.NetworkWarning, amount: invoice.Amount, address: invoice.Address, memo: invoice.Memo,
		uri: invoice.Uri, expiresMillis: invoice.ExpiresAt.UnixMilli(),
	}, nil
}

func (self *sidecarComputePlansCoreSource) request(ctx context.Context, action string) error {
	return sidecarComputePlansActError(self.compute.Request(action), true)
}

func (self *sidecarComputePlansCoreSource) notNow(ctx context.Context, action string) error {
	return self.compute.NotNow(action)
}

func (self *sidecarComputePlansCoreSource) storage(byteCount int64) *sidecarComputeStorageCost {
	estimate := sidecar.DefaultComputeStoragePrice().Estimate(byteCount)
	if estimate == nil {
		return nil
	}
	return &sidecarComputeStorageCost{
		byteCount: estimate.ByteCount, retentionNanoUsd: estimate.RetentionNanoUsd, monthNanoUsd: estimate.MonthNanoUsd,
	}
}

func (self *sidecarComputePlansCoreSource) report(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error) {
	if api == nil {
		return "", "", errSidecarComputeRequest
	}
	finish := self.compute.beginChange()
	credited := false
	defer func() { finish(credited) }()
	answer, err := sidecarComputeStorePurchaseReport(ctx, api, market, purchaseJson)
	if err != nil {
		return "", "", sidecarComputePlansReadError(err)
	}
	credited = answer.Status == PurchaseReportStatusCredited
	return answer.Status, answer.Finalize, nil
}

// Hears the balance and the events of the enrollment the sheets opened for.
type sidecarComputePlansListening struct {
	source  *sidecarComputePlansCoreSource
	changed func()
	needed  func(action string)
	kept    func(byteCount int64)
}

func (self *sidecarComputePlansListening) OnComputeChanged() {
	self.changed()
}

func (self *sidecarComputePlansListening) SidecarEventReceived(event *SidecarEvent) {
	switch event.Kind {
	case string(sidecar.SidecarEventComputeNeeded), string(sidecar.SidecarEventStorageEstimate):
	default:
		return
	}
	if event.Generation <= 0 || event.Generation != self.source.generation() {
		return
	}
	if event.Kind == string(sidecar.SidecarEventComputeNeeded) {
		self.needed(event.Outcome)
	} else if byteCount, err := strconv.ParseInt(event.Outcome, 10, 64); err == nil {
		self.kept(byteCount)
	}
}

func (self *sidecarComputePlansCoreSource) listen(changed func(), needed func(action string), kept func(byteCount int64)) Sub {
	listening := &sidecarComputePlansListening{source: self, changed: changed, needed: needed, kept: kept}
	computeSub := self.compute.AddListener(listening)
	eventSub := self.owner.AddEventListener(listening)
	return newSub(func() {
		computeSub.Close()
		eventSub.Close()
	})
}
