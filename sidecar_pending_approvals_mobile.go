//go:build sdk_mobile_bind && !ios_extension && !sidecar_http && !js

package sdk

// SidecarPendingApprovalsReview holds the pending authority inventory on the app sign-in that opened it.
type SidecarPendingApprovalsReview struct {
	review *sidecarPendingApprovalsReview
}

// GetPendingForMemberWithApi opens the authority inventory for the expected network and member's local enrollment.
// It uses the app's opening signed-in API.
func (self *Sidecar) GetPendingForMemberWithApi(api *Api, expectedNetworkId string, expectedMemberId string) (*SidecarPendingApprovalsReview, error) {
	review, err := self.getPendingForMemberWithApi(api, expectedNetworkId, expectedMemberId)
	if err != nil {
		return nil, err
	}
	return &SidecarPendingApprovalsReview{review: review}, nil
}

// Json returns the authority cards and independent coverage for authority, record and directory.
// Each group's status is complete, unavailable, or not_applicable. Decisions describe eligibility on the shown card.
func (self *SidecarPendingApprovalsReview) Json() (string, error) {
	if self == nil {
		return "", errSidecarPendingApprovalsChanged
	}
	return self.review.json()
}
