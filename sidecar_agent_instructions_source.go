//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_instructions_source.go -- the member's instructions as the core has them, for a screen.

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// An answer that this build cannot place, so it is neither shown nor written.
var errSidecarAgentInstructionsAnswer = errors.New("the instructions cannot be read")

func sidecarAgentInstructionsShownOf(read *sidecar.HarnessInstructions) (*sidecarAgentInstructionsRead, error) {
	if read.MaxByteCount <= 0 {
		return nil, errSidecarAgentInstructionsAnswer
	}
	text := &sidecarAgentInstructionsRead{text: read.Text, maxByteCount: read.MaxByteCount}
	if read.VaultId != (sidecar.Id{}) {
		text.vaultId = read.VaultId.String()
	}
	if !read.ChangedAt.IsZero() {
		text.changedMillis = read.ChangedAt.UnixMilli()
	}
	return text, nil
}

// What the core said of a write: that the text is another one now, or its own error.
func sidecarAgentInstructionsCoreError(err error) error {
	if errors.Is(err, sidecar.ErrHarnessInstructionsChanged) || errors.Is(err, sidecar.ErrHarnessConfigConflict) {
		return errSidecarAgentInstructionsChanged
	}
	return err
}
