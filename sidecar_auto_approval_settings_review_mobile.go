//go:build sdk_mobile_bind && !ios_extension && !sidecar_http && !js

package sdk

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
