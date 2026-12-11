//go:build sdk_mobile_bind && !ios_extension && !sidecar_http && !js

package sdk

// SidecarNetworkDisclosureReview holds the network disclosures on the app sign-in and enrollment that opened them.
type SidecarNetworkDisclosureReview struct {
	review *sidecarNetworkDisclosureReview
}

// OpenNetworkDisclosureReview opens the current signed disclosures for the expected member, network and
// enrollment. Use the same review when the person confirms the text.
func (self *Sidecar) OpenNetworkDisclosureReview(api *Api, expectedNetworkId, expectedMemberId string,
	expectedGeneration int64, locale string) (*SidecarNetworkDisclosureReview, error) {
	review, err := self.openNetworkDisclosureReview(api, expectedNetworkId, expectedMemberId, expectedGeneration, locale)
	if err != nil {
		return nil, err
	}
	return &SidecarNetworkDisclosureReview{review: review}, nil
}

// Disclosures returns the signed disclosure list as JSON with the displayed locale and acknowledgment of each text.
func (self *SidecarNetworkDisclosureReview) Disclosures() (string, error) {
	return self.nativeReview().getDisclosures()
}

// AckShown acknowledges the exact network disclosure the app displayed and its Owner or Admin confirmed.
// Reopen the review to read the result.
func (self *SidecarNetworkDisclosureReview) AckShown(id string, version, revision int64, locale string) error {
	return self.nativeReview().ackShown(id, version, revision, locale)
}

func (self *SidecarNetworkDisclosureReview) nativeReview() *sidecarNetworkDisclosureReview {
	if self == nil {
		return nil
	}
	return self.review
}
