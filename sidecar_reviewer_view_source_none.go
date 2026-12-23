//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// The reviewers of a page, which runs nothing unattended: unavailable.
type sidecarReviewerNoSource struct{}

func newSidecarReviewerSource(owner *Sidecar, api *Api) sidecarReviewerSource {
	return sidecarReviewerNoSource{}
}

func (self sidecarReviewerNoSource) none() ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarReviewerNoSource) current() bool {
	return true
}

func (self sidecarReviewerNoSource) reviewers(ctx context.Context) ([]byte, error) {
	return self.none()
}

func (self sidecarReviewerNoSource) program(ctx context.Context, programId string) ([]byte, error) {
	return self.none()
}

func (self sidecarReviewerNoSource) quote(ctx context.Context, target sidecarReviewerTarget, model string) ([]byte, error) {
	return self.none()
}

func (self sidecarReviewerNoSource) setReviewer(ctx context.Context, target sidecarReviewerTarget, model string, quote string) error {
	_, err := self.none()
	return err
}

func (self sidecarReviewerNoSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}
