//go:build !ios_extension && !js

package sdk

// sidecar_approvals_signs_out_decide.go -- a yes that names the browsers its
// person was shown as signed out by it (sidecar_approvals_signs_out.go). The
// core signs out exactly these; another list is APPROVAL_CHANGED, with nothing
// signed. A Decide by an id alone names none, and signs out nobody.

import (
	"context"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Approves approvalId, whose page showed signsOut, nil for nobody.
func (self *SidecarApprovals) approveSigningOut(approvalId *Id, signsOut *sidecar.SidecarSignsOut, callback SidecarResultCallback) {
	trace(func() {
		sidecarApprovalsAnswerWithin(self, self.decideTimeout(SidecarDecisionApprove), func(ctx context.Context) *SidecarResult {
			value, err := self.decideWithCtx(sidecar.WithSignsOutShown(ctx, signsOut.Ids()), approvalId, SidecarDecisionApprove, nil, nil)
			return sidecarApprovalsResultIn(ctx, value, err)
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// The browsers that the decision's person was shown, as a control method takes
// them: nil where nothing says.
func sidecarControlSignsOut(ctx context.Context) *[]sidecar.Id {
	if ids, told := sidecar.SignsOutShown(ctx); told {
		ids = append([]sidecar.Id{}, ids...)
		return &ids
	}
	return nil
}
