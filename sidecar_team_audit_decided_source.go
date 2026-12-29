//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_audit_decided_source.go -- where the audit page reads what this
// device took from a shortened log (sidecar_team_audit_decided.go): the core of
// this device, in place or through `ur daemon`. No server is asked.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The member device's side.
type sidecarTeamAuditCore interface {
	// The versions of the config this device verified, oldest first.
	configVersions(ctx context.Context) ([]*sidecarControlAclLogEntry, error)
}

// The daemon's method; TestSidecarTeamRemoteAuditMethodMatchesUr holds it and its reply to ur's source.
const sidecarControlMethodAclLog = "acl.log"

// acl.log's reply, as urAclLogReply names it.
type sidecarControlAclLogReply struct {
	Entries []*sidecarControlAclLogEntry `json:"entries"`
}

func (self *sidecarTeamLocalCore) configVersions(ctx context.Context) ([]*sidecarControlAclLogEntry, error) {
	entries, err := self.local.AclLog()
	if err != nil {
		return nil, err
	}
	return sidecarTeamConfigVersionsOf(entries), nil
}

func (self *sidecarTeamRemoteCore) configVersions(ctx context.Context) ([]*sidecarControlAclLogEntry, error) {
	reply := &sidecarControlAclLogReply{}
	if err := self.remote.call(ctx, sidecarControlMethodAclLog, nil, false, reply); err != nil {
		return nil, err
	}
	return reply.Entries, nil
}

// See sidecarTeamAuditSource.
func (self *sidecarTeamCoreSource) decided(ctx context.Context) ([]*SidecarTeamAuditDecidedRow, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	core, ok := self.team.core.(sidecarTeamAuditCore)
	if !ok {
		return nil, &sidecarTeamError{code: SidecarViewNotBuilt}
	}
	versions, err := core.configVersions(ctx)
	if err != nil {
		return nil, err
	}
	names, _ := self.names()
	return sidecarTeamDecidedRows(versions, names, func() (*sidecar.TeamAccess, error) {
		if core, ok := self.team.core.(sidecarTeamAccessCore); ok {
			return core.teamAccess(ctx)
		}
		return nil, sidecar.ErrTeamAccessNotHeld
	}), nil
}
