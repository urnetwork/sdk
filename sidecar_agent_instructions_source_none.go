//go:build !ios_extension && js && sidecar_page

package sdk

// The instructions where the build has no device to keep them on.

import (
	"context"
)

type sidecarAgentInstructionsNoSource struct{}

func newSidecarAgentInstructionsSource(owner *Sidecar) sidecarAgentInstructionsSource {
	return sidecarAgentInstructionsNoSource{}
}

func (self sidecarAgentInstructionsNoSource) read(ctx context.Context) (*sidecarAgentInstructionsRead, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self sidecarAgentInstructionsNoSource) write(ctx context.Context, vaultId string, before string, text string) error {
	return &sidecarReadError{state: SidecarReadUnavailable}
}
