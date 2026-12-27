//go:build !ios_extension && !js

package sdk

// sidecar_compute_change_source.go -- another monthly plan from the next renewal
// (sidecar_compute_change.go) over the sidecar: the core reads the plans once more and
// holds them to what the person saw, and the service does the same with its own.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func (self *sidecarComputePlansCoreSource) changeAtRenewal(ctx context.Context, shown *sidecarComputeCatalog, plan string) (int64, error) {
	tier, ok := sidecar.ParseComputeTier(plan)
	plans, _ := shown.origin.(*sidecar.ComputeTiers)
	if !ok || plans == nil {
		return 0, sidecarComputePlansActError(errSidecarComputeReviewMoved, false)
	}
	change := self.compute.changeAtRenewal
	if shown.buysSignedIn {
		person, err := self.person(shown)
		if err != nil {
			return 0, err
		}
		// the service says of the person whether they may, and the core reads it again
		// before it asks
		own := *plans
		own.MayBuy = true
		plans = &own
		change = func(ctx context.Context, reviewed *sidecar.ComputeTierReview) (*sidecar.ComputeCheckout, bool, error) {
			return person.Checkout(ctx, reviewed.CheckoutArgs(), reviewed)
		}
	}
	reviewed := plans.ReviewAtRenewal(tier)
	if reviewed == nil {
		return 0, sidecarComputePlansActError(errSidecarComputeReviewMoved, false)
	}
	finish := self.compute.beginChange()
	checkout, sent, err := change(ctx, reviewed)
	finish(err == nil)
	if err != nil {
		return 0, sidecarComputePlansActError(err, sent)
	}
	return checkout.StartMs, nil
}

// Has the plan renew as reviewed says, the exact change that the person saw. sent is
// whether it was asked for: before that nothing changed.
func (self *SidecarCompute) changeAtRenewal(ctx context.Context, reviewed *sidecar.ComputeTierReview) (checkout *sidecar.ComputeCheckout, sent bool, err error) {
	word, plans, err := self.tiers(ctx)
	if err != nil {
		return nil, false, err
	}
	if refusal := sidecarComputeRemoteRefusal(word); refusal != nil {
		return nil, false, sidecarComputeRefusalErrorOf(refusal)
	}
	if err := plans.RenewalRefusal(reviewed.Tier); err != nil {
		return nil, false, err
	}
	if current := plans.ReviewAtRenewal(reviewed.Tier); current == nil || *current != *reviewed {
		return nil, false, errSidecarComputeReviewMoved
	}
	checkout, err = self.checkout(ctx, reviewed.CheckoutArgs(), plans)
	return checkout, true, err
}
