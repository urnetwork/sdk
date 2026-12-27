//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_audit_decided_source.go -- where the audit page reads what this
// device took from a shortened log (sidecar_team_audit_decided.go): the core of
// this device, in place or through `ur daemon`. No server is asked.

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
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

type sidecarControlAclLogEntry struct {
	TimeMs  int64                        `json:"time_ms"`
	Decided []*sidecar.ConfigBaseDecided `json:"decided,omitempty"`
}

func (self *sidecarTeamLocalCore) configVersions(ctx context.Context) ([]*sidecarControlAclLogEntry, error) {
	entries, err := self.local.AclLog()
	if err != nil {
		return nil, err
	}
	versions := []*sidecarControlAclLogEntry{}
	for i := range entries {
		versions = append(versions, &sidecarControlAclLogEntry{TimeMs: entries[i].TimeMs, Decided: entries[i].Decided})
	}
	return versions, nil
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
	return sidecarTeamDecidedRows(versions, names), nil
}

// The statements of versions, the newest first and each once.
func sidecarTeamDecidedRows(versions []*sidecarControlAclLogEntry, names map[[16]byte]string) []*SidecarTeamAuditDecidedRow {
	rows := []*SidecarTeamAuditDecidedRow{}
	shown := map[string]bool{}
	text := func(id *sidecar.Id) string {
		if id == nil {
			return ""
		}
		return id.String()
	}
	name := func(id *sidecar.Id) string {
		if id == nil {
			return ""
		}
		return names[*id]
	}
	for _, version := range slices.Backward(versions) {
		if version == nil {
			continue
		}
		for _, decided := range slices.Backward(version.Decided) {
			if decided == nil {
				continue
			}
			key := fmt.Sprintf("%d-%s", decided.N, hex.EncodeToString(decided.StatementId))
			if shown[key] {
				continue
			}
			shown[key] = true
			rows = append(rows, &SidecarTeamAuditDecidedRow{
				Key: key, KindId: sidecarTeamDecidedKind(bridge.SignedType(decided.SignedType)), Took: decided.Took,
				DeviceId: text(decided.SidecarId), PersonId: text(decided.MemberId), PersonName: name(decided.MemberId),
				SignerDeviceId: text(decided.SignerId), SignerPersonId: text(decided.SignerMemberId), SignerPersonName: name(decided.SignerMemberId),
				ListDeviceId: decided.BaseSignerId.String(), ListPersonId: text(decided.BaseSignerMemberId), ListPersonName: name(decided.BaseSignerMemberId),
				ListMillis: version.TimeMs,
			})
		}
	}
	return rows
}

func sidecarTeamDecidedKind(signedType bridge.SignedType) string {
	switch signedType {
	case bridge.SignedType_SIGNED_SIDECAR_ADMIT:
		return SidecarTeamDecidedAddDevice
	case bridge.SignedType_SIGNED_ADMISSION_CONFIRM:
		return SidecarTeamDecidedConfirmDevice
	case bridge.SignedType_SIGNED_SIDECAR_REVOKE:
		return SidecarTeamDecidedRemoveDevice
	case bridge.SignedType_SIGNED_MEMBER_REVOKE:
		return SidecarTeamDecidedRemovePerson
	}
	return SidecarTeamDecidedOther
}
