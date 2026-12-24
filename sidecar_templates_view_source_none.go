//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Templates on a page. The release's can be read; its core has no enclave to install
// one in, whoever provides one elsewhere, and the rest is unavailable.
type sidecarTemplatesNoSource struct{}

func newSidecarTemplatesSource(owner *Sidecar, api *Api) sidecarTemplatesSource {
	return sidecarTemplatesNoSource{}
}

func (self sidecarTemplatesNoSource) current() bool {
	return true
}

func (self sidecarTemplatesNoSource) installState(ctx context.Context) (string, error) {
	return SidecarInstallNotYet, nil
}

func (self sidecarTemplatesNoSource) templates(ctx context.Context) ([]byte, error) {
	return sidecarProgramsAnswer(sidecarProgramsJson(sidecar.ProgramTemplates(), nil))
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
