//go:build sdk_mobile_bind && !ios_extension && !sidecar_http && !js

package sdk

// SidecarPersonalDisclosureReview holds the signed disclosures from the app sign-in and enrollment that opened them.
type SidecarPersonalDisclosureReview struct {
	review *sidecarPersonalDisclosureReview
}

// OpenPersonalDisclosureReview reads the signed disclosures for the expected network, member and native enrollment.
// Pass the opening app's signed-in API and display locale.
func (self *Sidecar) OpenPersonalDisclosureReview(api *Api, expectedNetworkId, expectedMemberId string,
	expectedGeneration int64, locale string) (*SidecarPersonalDisclosureReview, error) {
	review, err := self.openPersonalDisclosureReview(api, expectedNetworkId, expectedMemberId, expectedGeneration, locale)
	if err != nil {
		return nil, err
	}
	return &SidecarPersonalDisclosureReview{review: review}, nil
}

// Disclosures returns this review's personal disclosure list as JSON. The locale on each row is the text shown.
func (self *SidecarPersonalDisclosureReview) Disclosures() (string, error) {
	return self.nativeReview().disclosures()
}

// OpenShown clears the local changed mark for the exact text shown by this review.
func (self *SidecarPersonalDisclosureReview) OpenShown(id string, version, revision int64, locale string) error {
	return self.nativeReview().openShown(id, version, revision, locale)
}

// AckShown records the person's confirmed acknowledgment of the exact text shown by this review.
func (self *SidecarPersonalDisclosureReview) AckShown(id string, version, revision int64, locale string) error {
	return self.nativeReview().ackShown(id, version, revision, locale)
}

func (self *SidecarPersonalDisclosureReview) nativeReview() *sidecarPersonalDisclosureReview {
	if self == nil {
		return nil
	}
	return self.review
}
