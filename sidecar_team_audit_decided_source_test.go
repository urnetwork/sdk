//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Each statement stands once, the newest version's first, with the people that are known by name.
func TestSidecarTeamDecidedRowsNameWhoAndWhat(t *testing.T) {
	device, person, signer, signerPerson, lister, listerPerson := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	added := &sidecar.ConfigBaseDecided{StatementId: []byte{0xaa}, SignedType: uint32(bridge.SignedType_SIGNED_SIDECAR_ADMIT), N: 7, SignerId: &signer, SignerMemberId: &signerPerson,
		SidecarId: &device, MemberId: &person, Took: true, BaseN: 9, BaseSignerId: lister, BaseSignerMemberId: &listerPerson}
	removed := &sidecar.ConfigBaseDecided{StatementId: []byte{0xbb}, SignedType: uint32(bridge.SignedType_SIGNED_MEMBER_REVOKE), N: 8, MemberId: &person, BaseN: 12, BaseSignerId: lister}
	names := map[[16]byte]string{person: "person@team.example", signerPerson: "admin@team.example"}
	rows := sidecarTeamDecidedRows([]*sidecarControlAclLogEntry{
		{TimeMs: 1000, Decided: []*sidecar.ConfigBaseDecided{added, nil}}, nil, {TimeMs: 2000, Decided: []*sidecar.ConfigBaseDecided{added, removed}},
	}, names)
	if len(rows) != 2 {
		t.Fatalf("%d rows", len(rows))
	}
	if row := rows[0]; row.KindId != SidecarTeamDecidedRemovePerson || row.Took || row.DeviceId != "" || row.PersonName != "person@team.example" || row.SignerDeviceId != "" ||
		row.ListDeviceId != lister.String() || row.ListPersonId != "" || row.ListMillis != 2000 {
		t.Errorf("the removal: %+v", row)
	}
	if row := rows[1]; row.Key != "7-aa" || row.KindId != SidecarTeamDecidedAddDevice || !row.Took || row.DeviceId != device.String() || row.PersonId != person.String() ||
		row.SignerDeviceId != signer.String() || row.SignerPersonName != "admin@team.example" || row.ListPersonId != listerPerson.String() || row.ListPersonName != "" || row.ListMillis != 2000 {
		t.Errorf("the addition: %+v", row)
	}
}

// The method and the reply are ur's.
func TestSidecarTeamRemoteAuditMethodMatchesUr(t *testing.T) {
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_acl.go"))
	for name, holds := range map[string]string{
		"urMethodAclLog": strconv.Quote(sidecarControlMethodAclLog), "urAclLogReply": `json:"entries"`,
	} {
		if !strings.Contains(cli[name], holds) {
			t.Errorf("%s lacks %s: %s", name, holds, cli[name])
		}
	}
	for _, field := range []string{`json:"time_ms"`, `json:"decided,omitempty"`} {
		if !strings.Contains(cli["urAclLogEntry"], field) {
			t.Errorf("urAclLogEntry lacks %s", field)
		}
	}
}
