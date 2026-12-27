//go:build !ios_extension && sidecar_http && !js

package sdk

// sidecar_auto_approvals_view_source_none.go -- a build with no core of its own
// has no automatic approvals to set.

import (
	"context"
)

// Opens Automatic approvals.
func (self *Sidecar) OpenAutoApprovalsViewController(api *Api) *SidecarAutoApprovalsViewController {
	return newSidecarAutoApprovalsViewController(self.ctx, nil, sidecarAutoApprovalsNoSource{}, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

func (self *Sidecar) autoApprovalsSourceOf(api *Api) (sidecarViewMember, sidecarAutoApprovalsViewSource) {
	return nil, sidecarAutoApprovalsNoSource{}
}

type sidecarAutoApprovalsNoSource struct{}

func (self sidecarAutoApprovalsNoSource) settings(ctx context.Context) (sidecarAutoApprovalSettings, error) {
	return sidecarAutoApprovalSettings{}, errSidecarViewUnavailable
}

func (self sidecarAutoApprovalsNoSource) prepare(ctx context.Context, modeId string) (*sidecarAutoApprovalProposal, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarAutoApprovalsNoSource) save(ctx context.Context, proposal *sidecarAutoApprovalProposal) error {
	return errSidecarViewUnavailable
}

func (self sidecarAutoApprovalsNoSource) history(ctx context.Context) ([]*SidecarAutoApprovalRow, bool, error) {
	return nil, false, errSidecarViewUnavailable
}

func (self sidecarAutoApprovalsNoSource) check(ctx context.Context) (sidecarSafetyCheck, error) {
	return sidecarSafetyCheck{}, errSidecarViewUnavailable
}

func (self sidecarAutoApprovalsNoSource) changeCheck(ctx context.Context, get bool) (sidecarSafetyCheck, error) {
	return sidecarSafetyCheck{}, errSidecarViewUnavailable
}

func (self sidecarAutoApprovalsNoSource) mark(ctx context.Context, approvalId string) error {
	return errSidecarViewUnavailable
}
