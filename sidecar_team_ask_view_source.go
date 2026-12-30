//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_ask_view_source.go -- where asking to be let into a Team goes: the
// member device, on either backend, which holds the network's verified config and
// this device's key. Nothing here says who is let in.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// See sidecarTeamAskSource.
func (self *sidecarTeamCoreSource) wholeInvite(invite string) bool {
	parsed, err := sidecar.ParseMemberInvite(invite, nil)
	if err != nil {
		return false
	}
	defer parsed.Erase()
	return parsed.Fragment() != nil
}

// See sidecarTeamAskSource.
func (self *sidecarTeamCoreSource) askDevice(ctx context.Context) (*sidecarTeamAskDevice, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	state, err := self.team.core.joinState(ctx)
	if err != nil {
		return nil, sidecarTeamAskError(err, SidecarTeamErrorFailed)
	}
	if !state.LetIn && !state.Waits && self.askKept(ctx) {
		if state, err = self.team.core.joinState(ctx); err != nil {
			return nil, sidecarTeamAskError(err, SidecarTeamErrorFailed)
		}
	}
	return &sidecarTeamAskDevice{letIn: state.LetIn, waits: state.Waits, safetyNumber: state.SafetyNumber, keyRefused: state.KeyRefused}, nil
}

// Asks by the invite that the person accepted in this app, where it still waits for this device: the app may have
// stopped since. True once it asked. A store or a device that can't now leaves it for the next look, and a link into
// another team than this network's is no use to anybody.
func (self *sidecarTeamCoreSource) askKept(ctx context.Context) bool {
	networkId, _ := self.team.core.networkId()
	invite, err := self.team.keptJoin()
	if err != nil || !self.wholeInvite(invite) {
		return false
	}
	err = self.ask(ctx, invite)
	if refusal := sidecarTeamErrorOf(err); refusal != nil && refusal.code == SidecarTeamAskOtherTeam {
		self.team.dropJoin(networkId)
	}
	return err == nil
}

// See sidecarTeamAskSource: as the membership the person signed in with.
func (self *sidecarTeamCoreSource) ask(ctx context.Context, invite string) error {
	if err := self.bound(); err != nil {
		return err
	}
	networkId, _ := self.team.core.networkId()
	networkCredential, refusal := self.team.credentialOf(self.api)
	if refusal != nil {
		return &sidecarTeamError{code: refusal.Code}
	}
	memberId := sidecarTeamCredentialOf(networkCredential).memberId
	if memberId == nil {
		return &sidecarTeamError{code: SidecarTeamErrorWrongNetwork}
	}
	if err := self.team.core.askToJoin(ctx, invite, sidecar.Id(memberId.id)); err != nil {
		return sidecarTeamAskError(err, SidecarTeamErrorUnknown)
	}
	self.team.dropJoin(networkId)
	return nil
}

// What a failure of the member device's says, nil for none; other is the id of one
// that says nothing of itself, whose cause stays behind it.
func sidecarTeamAskError(err error, other string) error {
	if err == nil {
		return nil
	}
	var refusal *sidecarControlError
	remote := errors.As(err, &refusal)
	is := func(target error) bool {
		return errors.Is(err, target) || remote && strings.Contains(refusal.Message, target.Error())
	}
	switch {
	case errors.Is(err, errSidecarTeamNoInvites):
		return &sidecarTeamError{code: SidecarTeamErrorUnavailable}
	case is(sidecar.ErrSidecarAnchorMismatch):
		return &sidecarTeamError{code: SidecarTeamAskOtherTeam}
	case is(sidecar.ErrSidecarNoIdentity), is(sidecar.ErrSidecarStoreAbsent):
		// this device is still being set up in the Team's network
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return sidecarFixedError(&sidecarTeamError{code: other}, err)
}
