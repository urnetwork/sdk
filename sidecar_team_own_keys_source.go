//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_own_keys_source.go -- the switch over the core in this process, or
// over the daemon that owns it.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The daemon's two methods (the core's provider_key_daemon.go).
const (
	sidecarControlMethodProviderKeyMembers    = "provider_key.members"
	sidecarControlMethodProviderKeySetMembers = "provider_key.members.set"
)

type sidecarTeamOwnKeysParams struct {
	Network string `json:"network,omitempty"`
	Allowed bool   `json:"allowed"`
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	var members *sidecar.MemberProviderKeys
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		members, err = core.MemberProviderKeys()
	case remote != nil:
		members, err = sidecarDaemonCall[sidecar.MemberProviderKeys](ctx, remote, sidecarControlMethodProviderKeyMembers, false, func(network string) any {
			return &sidecarProviderKeyListParams{Network: network}
		})
	default:
		return &sidecarTeamOwnKeysNow{absent: true}, nil
	}
	return sidecarTeamOwnKeysOf(members, err)
}

// What the core's answer says. A network that takes no such rules, and a daemon from before them, have no switch. Rules
// that this device hasn't read yet are a read that failed: the row says so, and the next one follows the core's event.
func sidecarTeamOwnKeysOf(members *sidecar.MemberProviderKeys, err error) (*sidecarTeamOwnKeysNow, error) {
	var control *sidecarControlError
	switch {
	case err == nil:
	case sidecarProviderKeyIs(err, sidecar.ErrAuthFeatureOff), errors.As(err, &control) && control.Code == sidecarControlCodeMethodNotFound:
		return &sidecarTeamOwnKeysNow{absent: true}, nil
	default:
		return nil, err
	}
	now := &sidecarTeamOwnKeysNow{allowed: members.Allowed != sidecar.MemberProviderKeysNone, some: members.Allowed == sidecar.MemberProviderKeysSome}
	switch members.Reason {
	case "":
	case sidecar.MemberProviderKeysNotDevice:
		now.reason = SidecarTeamNotHere
	default:
		now.reason = SidecarTeamNotRole
	}
	return now, nil
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) setOwnKeys(ctx context.Context, allowed bool) error {
	if err := self.bound(); err != nil {
		return err
	}
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		err = core.SetMemberProviderKeys(ctx, allowed, sidecar.SidecarActConfirmed)
	case remote != nil:
		_, err = sidecarDaemonCall[struct{}](ctx, remote, sidecarControlMethodProviderKeySetMembers, true, func(network string) any {
			return &sidecarTeamOwnKeysParams{Network: network, Allowed: allowed}
		})
	default:
		return &sidecarTeamError{code: SidecarTeamErrorUnavailable}
	}
	switch {
	case err == nil:
		return nil
	case sidecarProviderKeyIs(err, sidecar.ErrMemberProviderKeysRefused):
		return &sidecarTeamError{code: SidecarTeamErrorRole}
	}
	// a save that failed on its way may have been taken
	return sidecarTeamWriteError(err)
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) listenOwnKeys(changed func()) Sub {
	return self.owner.AddEventListener(sidecarProviderKeysListening(changed))
}
