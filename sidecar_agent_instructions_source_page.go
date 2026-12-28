//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_agent_instructions_source_page.go -- the instructions from the core of ur.io's page Worker.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// See sidecarAgentInstructionsSource.
type sidecarAgentInstructionsPageSource struct {
	owner *Sidecar
}

func newSidecarAgentInstructionsSource(owner *Sidecar) sidecarAgentInstructionsSource {
	return &sidecarAgentInstructionsPageSource{owner: owner}
}

// See sidecarAgentInstructionsSource.
func (self *sidecarAgentInstructionsPageSource) read(ctx context.Context) (*sidecarAgentInstructionsRead, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	instructions, err := core.HarnessInstructions(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarAgentInstructionsShownOf(instructions)
}

// See sidecarAgentInstructionsSource.
func (self *sidecarAgentInstructionsPageSource) write(ctx context.Context, vaultId string, before string, text string) error {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	vault, err := sidecar.ParseId(vaultId)
	if err != nil {
		return err
	}
	return sidecarAgentInstructionsCoreError(core.SetHarnessInstructions(ctx, self.owner.harnessSaveArgs(), vault, before, text))
}
