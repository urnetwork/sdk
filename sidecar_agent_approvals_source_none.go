//go:build !ios_extension && js && sidecar_page

package sdk

// What agents ask to be approved where no core decides it: sdk.wasm links none, and the page's own host reads and decides.

import (
	"context"
)

type sidecarAgentApprovalsNoSource struct{}

// What the member's agents ask this device to approve. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentApprovalsViewController(api *Api) *SidecarAgentApprovalsViewController {
	return newSidecarAgentApprovalsViewController(self.ctx, sidecarAgentApprovalsNoSource{}, newSidecarViewMember(self, api), defaultSidecarAgentApprovalsSettings())
}

func (self sidecarAgentApprovalsNoSource) follow(ctx context.Context, changed func()) {
}

func (self sidecarAgentApprovalsNoSource) pending(ctx context.Context) ([]*sidecarAgentApprovalCard, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarAgentApprovalsNoSource) decide(ctx context.Context, card *sidecarAgentApprovalCard, decision string) (sidecarApprovalAnswer, error) {
	return sidecarApprovalAnswer{}, &sidecarReadError{state: SidecarReadUnavailable}
}
