//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_team_audit_decided_rows.go -- what a device took from a shortened log, as the audit page lists it
// (sidecar_team_audit_decided.go), from the versions of the config that a core verified: this device's, or the one in
// ur.io's page Worker.

import (
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

type sidecarControlAclLogEntry struct {
	TimeMs  int64                        `json:"time_ms"`
	Decided []*sidecar.ConfigBaseDecided `json:"decided,omitempty"`
}

// The versions of the config that a core of this process verified, oldest first.
func sidecarTeamConfigVersionsOf(entries []sidecar.AclLogEntry) []*sidecarControlAclLogEntry {
	versions := []*sidecarControlAclLogEntry{}
	for i := range entries {
		versions = append(versions, &sidecarControlAclLogEntry{TimeMs: entries[i].TimeMs, Decided: entries[i].Decided})
	}
	return versions
}

// The statements of versions, the newest first and each once. access names the Team's devices, and is asked only when
// there is one to name.
func sidecarTeamDecidedRows(versions []*sidecarControlAclLogEntry, names map[[16]byte]string, access func() (*sidecar.TeamAccess, error)) []*SidecarTeamAuditDecidedRow {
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
	if len(rows) == 0 {
		return rows
	}
	read, err := access()
	if err != nil {
		// the rows stand without them
		return rows
	}
	devices := map[string]string{}
	for _, device := range read.Devices {
		if device != nil {
			devices[device.SidecarId.String()] = sidecarViewLine(device.Name)
		}
	}
	for _, row := range rows {
		row.DeviceName, row.SignerDeviceName, row.ListDeviceName = devices[row.DeviceId], devices[row.SignerDeviceId], devices[row.ListDeviceId]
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
