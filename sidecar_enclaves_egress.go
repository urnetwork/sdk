//go:build !ios_extension && !js

// Review one route on the member's current device. The local gate separately
// requires kind 5 for a bridge change or kind 20 for direct.
package sdk

import "github.com/urnetwork/sidecar"

// The app shows the current route, the exact proposed exit, if any, and
// any warning about data received while internet access was disabled.
func (self *SidecarEnclaves) EgressPlan(name string, mode string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.egress.plan(name, mode, self.egressReview, nil)
	})
}

// A changed target, substituted mode or missing warning cannot be approved.
func (self *SidecarEnclaves) egressReview(name string, mode string) (*sidecar.EnclaveEgressReview, error) {
	ctx, err := self.context()
	if err != nil {
		return nil, err
	}
	if mode == "" {
		return nil, sidecar.ErrEnclaveEgressRefused
	}
	id, err := self.resolve(ctx, name)
	if err != nil {
		return nil, err
	}
	review := &sidecar.EnclaveEgressReview{}
	if self.args.local != nil {
		controller, err := self.args.local.EnclaveEgressChoices()
		if err != nil {
			return nil, err
		}
		review, err = controller.Plan(ctx, id, mode)
		if err != nil {
			return nil, err
		}
	} else {
		request := &sidecarEnclaveChoice[sidecar.EnclaveEgressReview]{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: id, Choice: mode}
		if err := self.args.remote.call(ctx, "enclave.egress_plan", request, false, review); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !review.Matches(name, id, mode) {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	return review, nil
}

// Consume the displayed decision and request exactly one signed change.
func (self *SidecarEnclaves) Egress(name string, mode string) error {
	return traceWithError(func() error {
		review := self.egress.take(name, mode)
		if review == nil {
			return sidecar.ErrEnclaveSettingsConflict
		}
		ctx, err := self.context()
		if err != nil {
			return err
		}
		if self.args.local != nil {
			controller, err := self.args.local.EnclaveEgressChoices()
			if err != nil {
				return err
			}
			return controller.Confirm(ctx, *review, sidecar.SidecarActConfirmed)
		}
		request := &sidecarEnclaveChoice[sidecar.EnclaveEgressReview]{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: review.Target.EnclaveId, Choice: mode, Review: review}
		// it waits for the person's approval for as long as they take, and the daemon goes on with it whoever gave it up
		return sidecarCallApart(ctx, self.args.remote, "enclave.egress", request, true, &struct{}{})
	})
}
