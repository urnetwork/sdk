//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// A program's file or share on a page, which has no program surface yet:
// unavailable.
type sidecarProgramArchiveNoSource struct{}

func newSidecarProgramArchiveSource(owner *Sidecar, api *Api, act string, programId string) sidecarProgramArchiveSource {
	return sidecarProgramArchiveNoSource{}
}

func (self sidecarProgramArchiveNoSource) current() bool {
	return true
}

func (self sidecarProgramArchiveNoSource) reviewEditor(ctx context.Context, options []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramArchiveNoSource) propose(ctx context.Context, options []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramArchiveNoSource) decide(ctx context.Context, token string, decision string, instructions map[string]string, plans map[string]string) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramArchiveNoSource) acknowledge(ctx context.Context, disclosureId string, version int64) error {
	return &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramArchiveNoSource) review(ctx context.Context, programId string, options []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramArchiveNoSource) act(ctx context.Context, token string, path string) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramArchiveNoSource) deviceNames(ctx context.Context) map[string]string {
	return nil
}

func (self sidecarProgramArchiveNoSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}
