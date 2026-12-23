//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_approvals_view_source_js.go -- sdk.wasm links no core: the page's own
// host reads and decides what waits.

import (
	"context"
)

// Opens Pending approvals.
func (self *Sidecar) OpenApprovalsViewController(api *Api) *SidecarApprovalsViewController {
	return newSidecarApprovalsViewController(self.ctx, nil, sidecarApprovalsNoSource{}, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

type sidecarApprovalsNoSource struct{}

func (self sidecarApprovalsNoSource) follow(ctx context.Context, changed func()) {
}

func (self sidecarApprovalsNoSource) pending(ctx context.Context) ([]*sidecarApprovalCard, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarApprovalsNoSource) decide(ctx context.Context, card *sidecarApprovalCard, decision string, eventIndexes []int64) (sidecarApprovalAnswer, error) {
	return sidecarApprovalAnswer{}, errSidecarViewUnavailable
}
