//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// A page has no program surface yet: unavailable, never an empty form.
type sidecarProgramScheduleNoSource struct{}

func newSidecarProgramScheduleSource(owner *Sidecar, api *Api, programId string) sidecarProgramScheduleSource {
	return sidecarProgramScheduleNoSource{}
}

func (self sidecarProgramScheduleNoSource) current() bool {
	return true
}

func (self sidecarProgramScheduleNoSource) page(ctx context.Context) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramScheduleNoSource) runners(ctx context.Context) ([]*SidecarProgramRunner, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramScheduleNoSource) review(ctx context.Context, options []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramScheduleNoSource) act(ctx context.Context, token string) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarProgramScheduleNoSource) disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText {
	return nil
}
