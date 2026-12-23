//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_support_view_source_js.go -- sdk.wasm links no core and its Sidecar
// answers no support conversation, so the Support tab says it is unavailable.

import (
	"context"
)

// Opens the Support tab's controller.
func (self *Sidecar) OpenSupportViewController(api *Api) *SidecarSupportViewController {
	return newSidecarSupportViewController(self.ctx, nil, sidecarSupportNoSource{}, defaultSidecarSupportViewSettings())
}

type sidecarSupportNoSource struct{}

func (self sidecarSupportNoSource) ownerId() string {
	return ""
}

func (self sidecarSupportNoSource) follow(ctx context.Context, changed sidecarSupportChanged) {
}

func (self sidecarSupportNoSource) page(ctx context.Context, cursor string, itemCount int, status string) (*sidecarSupportItemPage, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) counts(ctx context.Context) (SidecarSupportCounts, error) {
	return SidecarSupportCounts{}, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) service(ctx context.Context) (sidecarSupportService, error) {
	return sidecarSupportService{}, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) wake(ctx context.Context) {
}

func (self sidecarSupportNoSource) notice(ctx context.Context) (*SidecarDisclosureText, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) openNotice(ctx context.Context, shown *SidecarDisclosureText) error {
	return errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) ackNotice(ctx context.Context, shown *SidecarDisclosureText) error {
	return errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) checkFile(ctx context.Context, root string, files []SidecarSupportFile, file SidecarSupportFile) (int64, error) {
	return 0, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) bundle(ctx context.Context, entry string) (*SidecarSupportBundle, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) send(ctx context.Context, message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) resend(ctx context.Context, clientRef string) (*sidecarSupportSent, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) discard(ctx context.Context, clientRef string) error {
	return errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) delete(ctx context.Context, entry string) error {
	return errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) eraseRecord(ctx context.Context, entry string) (*sidecarSupportErasureState, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) erasure(ctx context.Context, erasureId string) (*sidecarSupportErasureState, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) markRead(ctx context.Context, entry string, seq int64) error {
	return errSidecarViewUnavailable
}

func (self sidecarSupportNoSource) setAgents(ctx context.Context, mayWrite bool, mayAttach bool) error {
	return errSidecarViewUnavailable
}
