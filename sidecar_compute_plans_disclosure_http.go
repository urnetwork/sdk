//go:build !ios_extension && sidecar_http && !js

package sdk

// sidecar_compute_plans_disclosure_http.go -- this build has no reader of the
// personal disclosures, so an enclave that needs one acknowledged is not
// started here.

import (
	"context"
)

func (self *sidecarComputePlansCoreSource) disclosure(ctx context.Context, member sidecarComputeMember, provider string, version int64) (*sidecarComputeDisclosure, error) {
	return nil, ErrSidecarComputeNotBuilt
}

func (self *sidecarComputePlansCoreSource) markDisclosure(ctx context.Context, disclosure *sidecarComputeDisclosure, acknowledged bool) error {
	return ErrSidecarComputeNotBuilt
}
