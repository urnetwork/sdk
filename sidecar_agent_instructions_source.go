//go:build !ios_extension && !js

package sdk

// sidecar_agent_instructions_source.go -- the instructions from the member's harness config. Reading them opens no bot.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarAgentInstructionsSource.
type sidecarAgentInstructionsConfigSource struct {
	owner *Sidecar
}

func newSidecarAgentInstructionsSource(owner *Sidecar) sidecarAgentInstructionsSource {
	return &sidecarAgentInstructionsConfigSource{owner: owner}
}

// An answer that this build cannot place, so it is neither shown nor written.
var errSidecarAgentInstructionsAnswer = errors.New("the instructions cannot be read")

// The member's config, whose calls end with ctx. It opens no harness.
func (self *sidecarAgentInstructionsConfigSource) config(ctx context.Context) *SidecarHarness {
	args := *self.owner.computeArgs()
	args.ctx = ctx
	return &SidecarHarness{args: &args}
}

// See sidecarAgentInstructionsSource.
func (self *sidecarAgentInstructionsConfigSource) read(ctx context.Context) (*sidecarAgentInstructionsRead, error) {
	textJson, err := self.config(ctx).Instructions()
	switch {
	case errors.Is(err, errSidecarHarnessNoCore):
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	case err != nil:
		return nil, err
	}
	return sidecarAgentInstructionsReadOf(textJson)
}

func sidecarAgentInstructionsReadOf(textJson string) (*sidecarAgentInstructionsRead, error) {
	read := struct {
		sidecar.HarnessInstructions
		// another page's: one that a later version writes otherwise leaves the text
		Parallel json.RawMessage `json:"parallel"`
		Deadline json.RawMessage `json:"deadline"`
	}{}
	if err := json.Unmarshal([]byte(textJson), &read); err != nil {
		return nil, err
	}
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

// See sidecarAgentInstructionsSource.
func (self *sidecarAgentInstructionsConfigSource) write(ctx context.Context, vaultId string, before string, text string) error {
	return sidecarAgentInstructionsWriteError(self.config(ctx).SetInstructions(vaultId, before, text, true), self.owner.computeArgs().local != nil)
}

// What became of a write. The core here, and a daemon's refusal, answer that nothing was done; a daemon that went away
// in the middle of it did not.
func sidecarAgentInstructionsWriteError(err error, isLocal bool) error {
	var refusal *sidecarControlError
	isRefusal := errors.As(err, &refusal)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrHarnessInstructionsChanged), errors.Is(err, sidecar.ErrHarnessConfigConflict):
		return errSidecarAgentInstructionsChanged
	case isRefusal && refusal.Code == sidecarControlCodeTimeout:
		return errors.Join(errSidecarAgentInstructionsUnsure, err)
	case isLocal, isRefusal, errors.Is(err, errSidecarRemoteNotSent), errors.Is(err, errSidecarHarnessNoCore):
		return err
	}
	return errors.Join(errSidecarAgentInstructionsUnsure, err)
}
