//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_instructions_read.go -- the instructions as the core gives them.

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// An answer that this build cannot place, so it is neither shown nor written.
var errSidecarAgentInstructionsAnswer = errors.New("the instructions cannot be read")

func sidecarAgentInstructionsOf(held *sidecar.HarnessInstructions) (*sidecarAgentInstructionsRead, error) {
	if held.MaxByteCount <= 0 {
		return nil, errSidecarAgentInstructionsAnswer
	}
	text := &sidecarAgentInstructionsRead{text: held.Text, maxByteCount: held.MaxByteCount, readOnly: sidecarMemberFilesReadOnly}
	if held.VaultId != (sidecar.Id{}) {
		text.vaultId = held.VaultId.String()
	}
	if !held.ChangedAt.IsZero() {
		text.changedMillis = held.ChangedAt.UnixMilli()
	}
	return text, nil
}
