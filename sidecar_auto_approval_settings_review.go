//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// The observation for one target mode on its original native Sidecar.
type sidecarAutoApprovalSettingsReview struct {
	signIn *sidecarDisclosureSignIn
	review *sidecar.SafetyApprovalSettingsReview
	// in place of review where the daemon holds it
	remote       *sidecarRemoteReview
	settingsJson string
}

// Returns the prior mode and target_mode and, for Auto, the signed disclosure and its personal
// acknowledgment status. The disclosure has the locale actually selected for display. Ask has no disclosure
// status. This is the captured view. An ended review returns an empty string.
func (self *sidecarAutoApprovalSettingsReview) getSettingsJson() string {
	if self == nil || self.signIn == nil {
		return ""
	}
	owner := self.signIn.owner
	if !owner.beginLocalWork() {
		return ""
	}
	defer owner.localWork.Done()
	ctx, cancel := self.signIn.callContext()
	defer cancel()
	if self.checkCurrent(ctx) != nil {
		return ""
	}
	return self.settingsJson
}

func (self *sidecarAutoApprovalSettingsReview) checkCurrent(ctx context.Context) error {
	if self.remote != nil {
		return self.remote.current(ctx, sidecar.ErrSafetyApprovalSettingsChanged)
	}
	if err := self.signIn.local.CheckSafetyApprovalSettingsReviewCurrent(ctx, self.review); err != nil {
		return err
	}
	return self.signIn.withCurrent(nil)
}

// Prepares the change for display before the person confirms it. Pass the app's
// signed-in API, the expected network and member IDs and the intended mode ("ask" or "auto"). The review stays
// with that sign-in, this Sidecar and its current native enrollment.
func (self *Sidecar) reviewAutoApprovalSettings(api *Api, expectedNetworkId, expectedMemberId, mode, locale string) (*sidecarAutoApprovalSettingsReview, error) {
	return traceWithReturnError(func() (*sidecarAutoApprovalSettingsReview, error) {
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
		if !self.beginLocalWork() {
			return nil, sidecar.ErrSidecarClosed
		}
		defer self.localWork.Done()
		ctx, cancel := signIn.callContext()
		defer cancel()
		if signIn.daemon != nil {
			reply := &sidecar.MemberReviewAutoApprovalsReply{}
			opened, err := openSidecarRemoteReview(ctx, signIn, sidecar.DaemonMethodMemberReviewAutoApprovals,
				&sidecar.MemberReviewOpenParams{Mode: mode, Locale: locale}, reply)
			if err != nil {
				return nil, err
			}
			opened.reviewId = reply.Review
			data, err := json.Marshal(reply.View)
			if err != nil {
				return nil, err
			}
			return &sidecarAutoApprovalSettingsReview{signIn: signIn, remote: opened, settingsJson: string(data)}, nil
		}
		review, err := local.ReviewSafetyApprovalSettings(ctx, networkId, memberId, mode, locale)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(review.View())
		if err != nil {
			return nil, err
		}
		presentation := &sidecarAutoApprovalSettingsReview{signIn: signIn, review: review, settingsJson: string(data)}
		if err := presentation.checkCurrent(ctx); err != nil {
			return nil, err
		}
		return presentation, nil
	})
}

// Saves the exact reviewed mode on the person's confirmed tap. A save can
// commit before its answer becomes unavailable. On an error, refresh the original settings before offering
// another confirmation.
func (self *Sidecar) setAutoApprovalSettingsIfCurrent(review *sidecarAutoApprovalSettingsReview) error {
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
		if !self.beginLocalWork() {
			return sidecar.ErrSidecarClosed
		}
		defer self.localWork.Done()
		ctx, cancel := signIn.callContext()
		defer cancel()
		committed, err := review.set(ctx)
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

func (self *sidecarAutoApprovalSettingsReview) set(ctx context.Context) (bool, error) {
	if self.remote != nil {
		reply := &sidecar.MemberReviewAutoApprovalsSetReply{}
		err := self.remote.act(ctx, sidecar.DaemonMethodMemberReviewAutoApprovalsSet,
			&sidecar.MemberReviewParams{Network: self.signIn.daemon.network.String(), Review: self.remote.reviewId}, reply,
			sidecar.ErrSafetyApprovalSettingsUnconfirmed)
		return reply.Committed, err
	}
	return self.signIn.local.SetSafetyApprovalSettingsIfCurrent(ctx, &sidecar.MemberHarnessConfigUpdateArgs{
		Origin: sidecar.SidecarActConfirmed,
	}, self.review, self.signIn.withCurrent)
}

// The native Core, nil for one attached to a daemon. Checks the public owner's close flag, which precedes teardown of
// the native Core.
func (self *Sidecar) autoApprovalSettingsBackend() (*sidecar.Sidecar, error) {
	if self == nil {
		return nil, sidecar.ErrSidecarClosed
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || (self.ctx != nil && self.ctx.Err() != nil) {
		return nil, sidecar.ErrSidecarClosed
	}
	if self.local == nil && self.remote == nil {
		return nil, ErrSidecarComputeNotBuilt
	}
	return self.local, nil
}

// SidecarAutoApprovalSettingsReview holds one proposed mode on its opening app sign-in and native Sidecar.
type SidecarAutoApprovalSettingsReview struct {
	review *sidecarAutoApprovalSettingsReview
}

// ReviewAutoApprovalSettings prepares the intended mode for display before the person confirms it. Pass the
// app's signed-in API, expected network and member IDs, intended mode ("ask" or "auto") and display locale.
func (self *Sidecar) ReviewAutoApprovalSettings(api *Api, expectedNetworkId, expectedMemberId, mode, locale string) (*SidecarAutoApprovalSettingsReview, error) {
	review, err := self.reviewAutoApprovalSettings(api, expectedNetworkId, expectedMemberId, mode, locale)
	if err != nil {
		return nil, err
	}
	return &SidecarAutoApprovalSettingsReview{review: review}, nil
}

// GetSettingsJson returns the prior mode, target_mode and, for Auto, the signed disclosure and exact personal
// acknowledgment. An ended review returns an empty string.
func (self *SidecarAutoApprovalSettingsReview) GetSettingsJson() string {
	return self.nativeReview().getSettingsJson()
}

// SetAutoApprovalSettingsIfCurrent saves the reviewed mode on the person's confirmed tap. If the answer is
// unavailable, refresh the opening member's settings before offering another confirmation.
func (self *Sidecar) SetAutoApprovalSettingsIfCurrent(review *SidecarAutoApprovalSettingsReview) error {
	return self.setAutoApprovalSettingsIfCurrent(review.nativeReview())
}

func (self *SidecarAutoApprovalSettingsReview) nativeReview() *sidecarAutoApprovalSettingsReview {
	if self == nil {
		return nil
	}
	return self.review
}
