//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_agent_instructions_source_js.go -- the instructions as the core in ur.io's page Worker reads them.

import (
	"context"
)

// See sidecarAgentInstructionsSource.
type sidecarAgentInstructionsPageSource struct {
	owner *Sidecar
}

func newSidecarAgentInstructionsSource(owner *Sidecar) sidecarAgentInstructionsSource {
	return &sidecarAgentInstructionsPageSource{owner: owner}
}

func (self *sidecarAgentInstructionsPageSource) read(ctx context.Context) (*sidecarAgentInstructionsRead, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	held, err := core.HarnessInstructions(ctx)
	if err != nil {
		return nil, sidecarHarnessMemoryError(err)
	}
	return sidecarAgentInstructionsOf(held)
}

// The controller asks for none of a text that is only read (sidecarMemberFilesReadOnly).
func (self *sidecarAgentInstructionsPageSource) write(ctx context.Context, vaultId string, before string, text string) error {
	return &sidecarReadError{state: SidecarReadNotAllowed}
}
