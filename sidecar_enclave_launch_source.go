//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_enclave_launch_source.go -- the start of an enclave over the sidecar: the saved
// enclaves, the verified listing, and a start's terms and approval (sidecar_enclaves.go);
// and the plans' and the balance's answers as its rules and the plan sheets have them.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarComputeEnclaveSource: what an app's plan sheets and ur.io's page share of it.
type sidecarEnclaveLaunchCore struct {
	// for the calls of one act, which ends with ctx
	enclaveCalls func(ctx context.Context) *SidecarEnclaves
	// the core is in this process, and not the daemon's
	here bool
}

func (self *sidecarEnclaveLaunchCore) enclaves(ctx context.Context) ([]sidecarComputeEnclave, error) {
	word, err := self.enclaveCalls(ctx).List()
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	summaries := []*sidecar.EnclaveSummary{}
	if err := json.Unmarshal([]byte(word), &summaries); err != nil {
		return nil, err
	}
	enclaves := []sidecarComputeEnclave{}
	for _, summary := range summaries {
		if summary != nil {
			enclaves = append(enclaves, sidecarComputeEnclave{
				enclaveId: summary.EnclaveId.String(), name: summary.Name, state: summary.State, incarnation: int64(summary.Incarnation),
				role: summary.Role, shape: summary.Shape, provider: summary.Provider, keeper: summary.Keeper != nil,
				tierId: sidecarModelTierIdOf(summary.Tier), tierOff: summary.TierOff,
			})
		}
	}
	return enclaves, nil
}

func (self *sidecarEnclaveLaunchCore) indexerShape(ctx context.Context) (string, error) {
	shape, err := self.enclaveCalls(ctx).IndexerShape()
	if sidecarComputeNoRoom(err) {
		// the clouds the person connected are compared for the same machine
		return sidecar.DefaultEnclaveIndexerShapeSettings().DefaultShapeId, nil
	}
	return shape, sidecarComputePlansReadError(err)
}

func (self *sidecarEnclaveLaunchCore) machines(ctx context.Context) ([]sidecarComputeMachine, error) {
	word, err := self.enclaveCalls(ctx).Machines()
	if sidecarComputeNoRoom(err) {
		return nil, errSidecarComputeNoRoom
	}
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	shapes := []*sidecar.EnclaveShape{}
	if err := json.Unmarshal([]byte(word), &shapes); err != nil {
		return nil, err
	}
	machines := []sidecarComputeMachine{}
	for _, shape := range shapes {
		if shape != nil {
			machines = append(machines, sidecarComputeMachine{
				shape: shape.ShapeId, provider: shape.Provider, hourNanoUsd: shape.HourNanoUsd, label: shape.Label, regionClaim: shape.RegionClaim,
			})
		}
	}
	return machines, nil
}

func (self *sidecarEnclaveLaunchCore) launchPlan(ctx context.Context, spec sidecarComputeLaunchSpec) (*sidecarComputeLaunchPlan, error) {
	reserve := spec.reserve
	request := &sidecar.EnclaveLaunchSpec{Name: spec.name, Shape: spec.shape, Provider: spec.provider, Role: spec.role, ReserveMonth: &reserve}
	if spec.startId != "" {
		startId, err := sidecar.ParseId(spec.startId)
		if err != nil {
			return nil, err
		}
		request.StartId = startId
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	word, err := self.enclaveCalls(ctx).LaunchPlan(string(encoded))
	if errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	}
	if refused := sidecarComputeTierRefusal(err); refused != nil {
		return nil, refused
	}
	if refused := sidecarComputeRoomRefusal(err); refused != nil {
		return nil, refused
	}
	if err != nil {
		return nil, sidecarComputePlansActError(err, false)
	}
	return sidecarComputeLaunchPlanOf(word)
}

// Whether the core rents this network no cloud computer, since the network keeps its
// own log.
func sidecarComputeNoRoom(err error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, sidecar.ErrEnclaveOwnStorage) || errors.As(err, &refusal) && refusal.Reason == sidecar.DaemonReasonOwnStorage
}

// Why nothing was started, where that has words of its own: the balance doesn't cover
// the month to set aside, or the plan's devices are all in use. Nil for any other error.
func sidecarComputeRoomRefusal(err error) error {
	control := &sidecarControlError{}
	errors.As(err, &control)
	full := &sidecar.EnclaveDeviceLimitError{Limit: control.Limit}
	switch {
	case errors.Is(err, sidecar.ErrEnclaveCreditFirst) || control.Reason == sidecar.DaemonReasonCreditFirst:
		return &sidecarComputeActError{id: SidecarComputeErrorCreditFirst, refused: true}
	case errors.As(err, &full) || control.Reason == sidecar.DaemonReasonDeviceLimit:
		return &sidecarComputeActError{id: SidecarComputeErrorDeviceLimit, refused: true, deviceLimit: full.Limit}
	}
	return nil
}

// The core's refusal of an enclave by its privacy tier: the page is to be accepted
// first, or the tier is off. Nil for any other error.
func sidecarComputeTierRefusal(err error) error {
	switch {
	case sidecarNeedsModelTiers(err):
		return errSidecarModelTiersNeeded
	case sidecarModelTierOffRefused(err):
		return &sidecarComputeActError{id: SidecarComputeErrorTierOff, refused: true}
	}
	return nil
}

// The plan with the device's whole answer beside its terms: the answer as it
// came is what starts it.
func sidecarComputeLaunchPlanOf(word string) (*sidecarComputeLaunchPlan, error) {
	answer := &sidecarEnclaveLaunch{}
	if err := json.Unmarshal([]byte(word), answer); err != nil {
		return nil, err
	}
	review := answer.Review
	if review == nil {
		return nil, &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	}
	readers := ""
	if review.Role == sidecarEnclaveRoleIndexer {
		readers = sidecarMailReadersOf(review.Provider)
	}
	return &sidecarComputeLaunchPlan{
		restart: answer.Spec.StartId != (sidecar.Id{}),
		origin:  word,
		terms: &sidecarComputeLaunchTerms{
			enclaveId: review.EnclaveId.String(), name: review.Name, incarnation: int64(review.Incarnation), shape: review.Shape,
			role: review.Role, provider: review.Provider, label: review.Label, regionClaim: review.RegionClaim, egress: review.Egress,
			keeper: review.Keeper, readers: readers, hourNanoUsd: review.HourNanoUsd, reserveMonth: review.ReserveMonth,
			reserveNanoUsd: int64(review.ReserveNanoUsd), disclosureVersion: int64(review.DisclosureVersion), needsDisclosure: review.NeedsDisclosure,
		},
	}, nil
}

func (self *sidecarEnclaveLaunchCore) launch(ctx context.Context, plan *sidecarComputeLaunchPlan) error {
	word, _ := plan.origin.(string)
	enclaves := self.enclaveCalls(ctx)
	var err error
	if plan.restart {
		_, err = enclaves.Start(word)
	} else {
		_, err = enclaves.Create(word)
	}
	if self.here && errors.Is(err, sidecar.ErrEnclaveLaunchChanged) {
		// this device checked the terms again before it did anything. A daemon's
		// answer can be of a start that ran
		return &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	}
	if refused := sidecarComputeTierRefusal(err); refused != nil {
		return refused
	}
	if refused := sidecarComputeRoomRefusal(err); refused != nil {
		return refused
	}
	if errors.Is(err, errSidecarPresenceRefused) {
		// the person closed what asked them, and their request is taken back
		return &sidecarComputeActError{refused: true}
	}
	// with no approval to ask for, nothing was started
	return sidecarComputePlansActError(err, !errors.Is(err, sidecar.ErrSidecarGateDenied))
}

// The network's plans and prices, as the core read them.
func sidecarComputeCatalogOf(plans *sidecar.ComputeTiers) (*sidecarComputeCatalog, error) {
	if plans == nil || plans.NetworkId == nil {
		return nil, errSidecarComputeRequest
	}
	catalog := &sidecarComputeCatalog{
		networkId: plans.NetworkId.String(), networkPlan: plans.NetworkPlan, salesOpen: plans.SalesOpen, creditOpen: plans.CreditOpen, notForSale: plans.NotForSale,
		mayBuy: plans.MayBuy || plans.BuysSignedIn, buysSignedIn: plans.BuysSignedIn,
		origin: plans,
	}
	if err := catalog.setPrices(plans.PriceList); err != nil {
		return nil, err
	}
	for _, plan := range plans.Plans {
		if plan != nil {
			catalog.plans = append(catalog.plans, sidecarComputePlan{
				plan: plan.Plan, tier: plan.Tier, name: plan.Name, monthNanoUsd: plan.MonthNanoUsd, computeCredits: plan.ComputeCredits,
				storageByteCount: max(0, plan.StorageByteCount), appleProductId: plan.AppStoreProductId, playProductId: plan.PlayProductId,
			})
		}
	}
	if period := plans.Period; period != nil {
		catalog.period = &sidecarComputePeriod{
			tier: period.Tier, state: period.State, market: period.Market, startMillis: period.StartMs, endMillis: period.EndMs,
			nextTier: period.NextTier, nextStartMillis: period.NextStartMs,
			storeDevice: sidecarViewLine(period.StoreDevice),
		}
	}
	if other := plans.OtherPlan; other != nil {
		catalog.other = &sidecarComputeOtherPlan{tier: other.Tier, market: other.Market, renewal: other.Renewal, endMillis: other.EndMs}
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

// The balance, as the core read it.
func sidecarComputeAmountsOf(balance *sidecar.ComputeBalance) *sidecarComputeAmounts {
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
	return amounts
}
