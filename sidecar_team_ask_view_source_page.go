//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_ask_view_source_page.go -- where ur.io's page Worker asks to be let
// into a Team: its own core, which holds this browser's key. The Worker has no
// sign-in of the person's, so it asks as the member that its enrollment is of.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarTeamAskSource.
func (self *sidecarTeamAccessPageSource) wholeInvite(invite string) bool {
	parsed, err := sidecar.ParseMemberInvite(invite, nil)
	if err != nil {
		return false
	}
	defer parsed.Erase()
	return parsed.Fragment() != nil
}

// See sidecarTeamAskSource.
func (self *sidecarTeamAccessPageSource) askDevice(ctx context.Context) (*sidecarTeamAskDevice, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	state, err := core.JoinState(ctx)
	if err != nil {
		return nil, sidecarFixedError(&sidecarTeamError{code: SidecarTeamErrorFailed}, err)
	}
	return &sidecarTeamAskDevice{letIn: state.LetIn, waits: state.Waits, safetyNumber: state.SafetyNumber, keyRefused: state.KeyRefused}, nil
}

// See sidecarTeamAskSource.
func (self *sidecarTeamAccessPageSource) ask(ctx context.Context, invite string) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	parsed, err := sidecar.ParseMemberInvite(invite, nil)
	if err != nil {
		return &sidecarTeamError{code: SidecarTeamFieldInvalid}
	}
	err = core.AskToJoinAsBound(ctx, parsed)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrSidecarAnchorMismatch):
		return &sidecarTeamError{code: SidecarTeamAskOtherTeam}
	case errors.Is(err, sidecar.ErrSidecarNoIdentity), errors.Is(err, sidecar.ErrSidecarStoreAbsent):
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return sidecarFixedError(&sidecarTeamError{code: SidecarTeamErrorUnknown}, err)
}
