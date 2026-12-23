//go:build !ios_extension && js && sidecar_page

package sdk

// The run card where the build has no harness.

import (
	"context"
)

type sidecarRunDeadlineNoSource struct{}

func newSidecarRunDeadlineSource(owner *Sidecar) sidecarRunDeadlineSource {
	return sidecarRunDeadlineNoSource{}
}

func (self sidecarRunDeadlineNoSource) read(ctx context.Context, agentId string) (*SidecarRunCard, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarRunDeadlineNoSource) change(ctx context.Context, agentId string, change *sidecarRunChange) error {
	return &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarRunDeadlineNoSource) watch(agentId string, changed func()) Sub {
	return newSub(func() {})
}
