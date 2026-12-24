//go:build !ios_extension && !js

// A keeper review is made on the sponsor's own device. The app can
// display an unverified proposal, but only a current appointment or an
// explicit withdrawal may be confirmed.
package sdk

import "github.com/urnetwork/sidecar"

// Wire shape for an appointment or withdrawal.
type sidecarEnclaveKeeper = sidecarEnclaveChoice[sidecar.EnclaveKeeperReview]

// The display includes restart restrictions, the unchanged current
// commitment and a month's price if known, and the monthly default on a
// future start. Where the device can't be the keeper, eligible is false and
// refusal says why and what to do.
func (self *SidecarEnclaves) KeeperPlan(name string, sidecarId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.keeper.plan(name, sidecarId, self.keeperReview, func(review *sidecar.EnclaveKeeperReview) bool {
			return review.Eligible
		})
	})
}

// Obtain and check the proposal without making a change.
func (self *SidecarEnclaves) keeperReview(name string, sidecarId string) (*sidecar.EnclaveKeeperReview, error) {
	ctx, err := self.context()
	if err != nil {
		return nil, err
	}
	if sidecarId != "off" {
		device, err := sidecar.ParseId(sidecarId)
		if err != nil || device == (sidecar.Id{}) || device.String() != sidecarId {
			return nil, sidecar.ErrEnclaveSettingsInvalid
		}
	}
	id, err := self.resolve(ctx, name)
	if err != nil {
		return nil, err
	}
	review := &sidecar.EnclaveKeeperReview{}
	if self.args.local != nil {
		keeper, err := self.args.local.EnclaveKeeperSettings()
		if err != nil {
			return nil, err
		}
		review, err = keeper.Plan(ctx, id, sidecarId)
		if err != nil {
			return nil, err
		}
	} else {
		request := &sidecarEnclaveKeeper{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: id, Choice: sidecarId}
		if err := self.args.remote.call(ctx, "enclave.keeper_plan", request, false, review); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !review.Matches(name, id, sidecarId) {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	return review, nil
}

// Consume one displayed appointment or withdrawal. The word off is an
// explicit choice, and an empty device id never disables a keeper.
func (self *SidecarEnclaves) Keeper(name string, sidecarId string) error {
	return traceWithError(func() error {
		review := self.keeper.take(name, sidecarId)
		if review == nil {
			return sidecar.ErrEnclaveSettingsConflict
		}
		ctx, err := self.context()
		if err != nil {
			return err
		}
		if self.args.local != nil {
			keeper, err := self.args.local.EnclaveKeeperSettings()
			if err != nil {
				return err
			}
			return keeper.Confirm(ctx, *review, sidecar.SidecarActConfirmed)
		}
		request := &sidecarEnclaveKeeper{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: review.EnclaveId, Choice: sidecarId, Review: review}
		return self.args.remote.call(ctx, "enclave.keeper", request, true, &struct{}{})
	})
}
