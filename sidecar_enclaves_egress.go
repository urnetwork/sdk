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
	return self.egressReviewOf(ctx, id, name, mode)
}

// Consume the displayed decision and request exactly one signed change. It comes back once the person answered the
// request.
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
		return self.egressChange(ctx, review)
	})
}
