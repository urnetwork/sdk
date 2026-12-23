//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// Templates on a page, whose core has no enclave to install one in: unavailable.
type sidecarTemplatesNoSource struct{}

func newSidecarTemplatesSource(owner *Sidecar, api *Api) sidecarTemplatesSource {
	return sidecarTemplatesNoSource{}
}

func (self sidecarTemplatesNoSource) current() bool {
	return true
}

func (self sidecarTemplatesNoSource) templates(ctx context.Context) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarTemplatesNoSource) page(ctx context.Context, programId string) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarTemplatesNoSource) preview(ctx context.Context, request []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarTemplatesNoSource) install(ctx context.Context, request []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarTemplatesNoSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}
