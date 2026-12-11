//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// SidecarAutoApprovalSettingsReview is an observation for one target mode on its original native Sidecar.
type SidecarAutoApprovalSettingsReview struct {
	signIn       *sidecarDisclosureSignIn
	review       *sidecar.SafetyApprovalSettingsReview
	settingsJson string
}

// GetSettingsJson returns the prior mode and target_mode and, for Auto, the signed disclosure and its personal
// acknowledgment status. The disclosure has the locale actually selected for display. Ask has no disclosure
// status. This is the captured view. An ended review returns an empty string.
func (self *SidecarAutoApprovalSettingsReview) GetSettingsJson() string {
	if self == nil || self.signIn == nil {
		return ""
	}
	ctx, cancel := self.signIn.callContext()
	defer cancel()
	if self.checkCurrent(ctx) != nil {
		return ""
	}
	return self.settingsJson
}

func (self *SidecarAutoApprovalSettingsReview) checkCurrent(ctx context.Context) error {
	if err := self.signIn.local.CheckSafetyApprovalSettingsReviewCurrent(ctx, self.review); err != nil {
		return err
	}
	return self.signIn.withCurrent(nil)
}

// ReviewAutoApprovalSettings prepares the change for display before the person confirms it. Pass the app's
// signed-in API, the expected network and member IDs and the intended mode ("ask" or "auto"). The review stays
// with that sign-in, this Sidecar and its current native enrollment.
func (self *Sidecar) ReviewAutoApprovalSettings(api *Api, expectedNetworkId, expectedMemberId, mode, locale string) (*SidecarAutoApprovalSettingsReview, error) {
	return traceWithReturnError(func() (*SidecarAutoApprovalSettingsReview, error) {
		local, err := self.autoApprovalSettingsBackend()
		if err != nil {
			return nil, err
		}
		networkId, networkErr := sidecar.ParseId(expectedNetworkId)
		memberId, memberErr := sidecar.ParseId(expectedMemberId)
		if networkErr != nil || memberErr != nil || networkId == (sidecar.Id{}) || memberId == (sidecar.Id{}) {
			return nil, fmt.Errorf("%w: network and member IDs are required", sidecar.ErrHarnessConfigEdit)
		}
		signIn := captureSidecarDisclosureSignIn(self, local, api, networkId, memberId)
		if signIn == nil {
			return nil, errSidecarDisclosureSignInChanged
		}
		ctx, cancel := signIn.callContext()
		defer cancel()
		review, err := local.ReviewSafetyApprovalSettings(ctx, networkId, memberId, mode, locale)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(review.View())
		if err != nil {
			return nil, err
		}
		presentation := &SidecarAutoApprovalSettingsReview{signIn: signIn, review: review, settingsJson: string(data)}
		if err := presentation.checkCurrent(ctx); err != nil {
			return nil, err
		}
		return presentation, nil
	})
}

// SetAutoApprovalSettingsIfCurrent saves the exact reviewed mode on the person's confirmed tap. A save can
// commit before its answer becomes unavailable. On an error, refresh the original settings before offering
// another confirmation.
func (self *Sidecar) SetAutoApprovalSettingsIfCurrent(review *SidecarAutoApprovalSettingsReview) error {
	return traceWithError(func() error {
		local, err := self.autoApprovalSettingsBackend()
		if err != nil {
			return err
		}
		if review == nil || review.signIn == nil || review.signIn.owner != self || review.signIn.local != local {
			return sidecar.ErrSafetyApprovalSettingsChanged
		}
		signIn := review.signIn
		if err := signIn.withCurrent(nil); err != nil {
			return err
		}
		ctx, cancel := signIn.callContext()
		defer cancel()
		committed, err := local.SetSafetyApprovalSettingsIfCurrent(ctx, &sidecar.MemberHarnessConfigUpdateArgs{
			Origin: sidecar.SidecarActConfirmed,
		}, review.review, signIn.withCurrent)
		if err != nil {
			return err
		}
		err = signIn.withCurrent(nil)
		if err != nil && committed {
			return fmt.Errorf("%w: %w", sidecar.ErrSafetyApprovalSettingsCommitted, err)
		}
		return err
	})
}

// Checks the public owner's close flag, which precedes teardown of the native Core.
func (self *Sidecar) autoApprovalSettingsBackend() (*sidecar.Sidecar, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || (self.ctx != nil && self.ctx.Err() != nil) {
		return nil, sidecar.ErrSidecarClosed
	}
	if self.local == nil {
		return nil, ErrSidecarComputeNotBuilt
	}
	return self.local, nil
}
