//go:build !ios_extension && !js

package sdk

// sidecar_compute_plans_source.go -- the plan sheets over the sidecar: the
// network's plans, balance, checkouts and requests, in process or through the
// daemon (sidecar_compute.go), and a store's proof over the app's own Api.

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/urnetwork/sidecar"
)

// Bound to the network the Sidecar was enrolled in when the sheets opened.
type sidecarComputePlansCoreSource struct {
	*sidecarNetworkMember
	*sidecarEnclaveLaunchCore
	compute *SidecarCompute
	api     *Api
	// what the person's own sign-in reads and changes, and no device is needed
	// for: the credits and pay as you go. nil without an Api
	added *sidecarComputePlansApiSource
}

func newSidecarComputePlansSource(owner *Sidecar, api *Api) sidecarComputePlansSource {
	return newSidecarComputePlansCoreSource(owner, api)
}

func newSidecarComputePlansCoreSource(owner *Sidecar, api *Api) *sidecarComputePlansCoreSource {
	member := newSidecarNetworkMember(owner, api)
	self := &sidecarComputePlansCoreSource{
		sidecarNetworkMember: member,
		sidecarEnclaveLaunchCore: &sidecarEnclaveLaunchCore{
			enclaveCalls: func(ctx context.Context) *SidecarEnclaves { return owner.Enclaves() },
			here:         member.core != nil,
		},
		compute: owner.Compute(), api: api,
	}
	if api != nil {
		// a network that keeps its own log takes the person's own sign-in for what is bought and read there
		self.compute.SetApi(api)
		self.added = newSidecarComputePlansApiSource(owner.ctx, api)
	}
	return self
}

func (self *sidecarComputePlansCoreSource) tiers(ctx context.Context) (*sidecarComputeCatalog, error) {
	word, plans, err := self.compute.tiers(ctx)
	if err == nil {
		if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
			err = sidecarComputeRefusalErrorOf(refusal)
		}
	}
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	catalog, err := sidecarComputeCatalogOf(plans)
	if err != nil {
		return nil, err
	}
	catalog.accountFirst = catalog.buysSignedIn && !self.holdsAccountSignIn()
	catalog.tierIds = self.modelTierIds(ctx)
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
			err = sidecarComputeRefusalErrorOf(refusal)
		}
		if err == nil {
			balance = &sidecar.ComputeBalance{}
			err = json.Unmarshal([]byte(word), balance)
		}
	}
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	return sidecarComputeAmountsOf(balance), nil
}

// The core's own rule of which sheet an action needs, on the catalog held.
func sidecarComputeCorePrompt(catalog *sidecarComputeCatalog, build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt {
	tiers := &sidecar.ComputeTiers{MayBuy: catalog.mayBuy, SalesOpen: catalog.salesOpen, CreditOpen: catalog.creditOpen, NotForSale: catalog.notForSale}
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
	buy := self.compute.subscribe
	if shown.buysSignedIn {
		person, err := self.person(shown)
		if err != nil {
			return nil, err
		}
		// the service says of the person whether they may, and the core reads it
		// again before it buys
		own := *plans
		own.MayBuy = true
		plans = &own
		buy = func(ctx context.Context, tier sidecar.ComputeTier, reviewed *sidecar.ComputeTierReview) (*sidecar.ComputeCheckout, bool, error) {
			if reviewed == nil {
				return nil, false, errSidecarComputeReviewMoved
			}
			return person.Checkout(ctx, &sidecar.ComputeCheckoutArgs{Tier: tier}, reviewed)
		}
	}
	finish := self.compute.beginChange()
	checkout, sent, err := buy(ctx, tier, plans.Review(tier))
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

func (self *sidecarComputePlansCoreSource) holdsAccountSignIn() bool {
	return self.api != nil && self.api.computeAccountSignIn() != ""
}

// The person who buys with the account's own sign-in for the network of shown.
func (self *sidecarComputePlansCoreSource) person(shown *sidecarComputeCatalog) (*sidecar.ComputePersonClient, error) {
	if self.api == nil {
		return nil, errSidecarComputeAccountSignIn
	}
	byJwt := self.api.computeAccountSignIn()
	networkId, ok := credentialNetworkId(byJwt)
	if !ok || networkId.String() != shown.networkId {
		return nil, errSidecarComputeAccountSignIn
	}
	send := func(ctx context.Context, method string, path string, body []byte) (int, []byte, error) {
		return self.api.computeSendAs(ctx, byJwt, method, path, body)
	}
	return sidecar.NewComputePersonClient(sidecar.Id(networkId), nil, send), nil
}

func (self *sidecarComputePlansCoreSource) buyCredits(ctx context.Context, shown *sidecarComputeCatalog, credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error) {
	settings := sidecar.DefaultComputeClientSettings()
	if !sidecar.ComputeCreditsSold(settings, credits) {
		return nil, nil, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	}
	var person *sidecar.ComputePersonClient
	if shown.buysSignedIn {
		var err error
		if person, err = self.person(shown); err != nil {
			return nil, nil, err
		}
	}
	if method == sidecarComputeMethodCard {
		args := &sidecar.ComputeCheckoutArgs{Credits: credits}
		var checkout *sidecar.ComputeCheckout
		var err error
		if person != nil {
			checkout, _, err = person.Checkout(ctx, args, nil)
		} else {
			checkout, err = self.compute.checkout(ctx, args, nil)
		}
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
	// the service's refusal of the device
	var refused *sidecarComputeRefusal
	if person != nil {
		invoice, err = person.Invoice(ctx, credits, method)
	} else if remote == nil {
		invoice, err = client.Invoice(ctx, credits, method)
		if reply := sidecarComputeRefusalOf(err); reply != nil {
			refused = reply.Refusal
		}
	} else {
		var word string
		word, err = sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeInvoice, &sidecarControlComputeInvoice{
			Network: sidecarSupportNetwork(remote), Asset: method, Usd: credits,
		}, false)
		if refusal := sidecarComputeRemoteRefusal(word); err == nil && refusal != nil {
			err, refused = sidecarComputeRefusalErrorOf(refusal), refusal
		}
		if err == nil {
			invoice, err = sidecar.ReadComputeInvoice([]byte(word), method, quantity)
		}
	}
	if refused != nil && slices.Contains(computeSignInRefusalCodes, refused.Code) {
		// it can't tell the person by this device, and may take their own sign-in (SidecarCompute.SetApi)
		invoice, err = self.compute.invoiceSignedIn(ctx, refused, method, quantity)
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

func (self *sidecarComputePlansCoreSource) managePage(ctx context.Context) (string, error) {
	return sidecarComputeStripePage(ctx, self.api)
}

func (self *sidecarComputePlansCoreSource) paygo(ctx context.Context) (*sidecarComputePaygoMeter, error) {
	if self.added == nil {
		return nil, errSidecarComputeNoDevice
	}
	return self.added.paygo(ctx)
}

func (self *sidecarComputePlansCoreSource) setPaygo(ctx context.Context, limits *sidecarComputePaygoLimits) (string, error) {
	if self.added == nil {
		return "", &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
	}
	return self.added.setPaygo(ctx, limits)
}

func (self *sidecarComputePlansCoreSource) paygoMoved() {
	self.compute.beginChange()(true)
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

// See sidecarComputePlansAccountSource.
func (self *sidecarComputePlansCoreSource) readAccount(ctx context.Context) (*sidecarComputePlansAccount, error) {
	if self.added == nil {
		return nil, nil
	}
	return self.added.readAccount(ctx)
}
