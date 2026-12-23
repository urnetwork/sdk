//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// A program from a file on a page, which has no program surface yet:
// unavailable.
type sidecarProgramImportNoSource struct{}

func newSidecarProgramImportSource(owner *Sidecar, api *Api) sidecarProgramImportSource {
	return sidecarProgramImportNoSource{}
}

func (self sidecarProgramImportNoSource) current() bool {
	return true
}

func (self sidecarProgramImportNoSource) review(ctx context.Context, path string) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramImportNoSource) act(ctx context.Context, token string, choices []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramImportNoSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}
