//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// What let a device in is said as the core reads it, other people's words as one plain line, and nothing where the log
// can't tell or tells of a way that this app doesn't know.
func TestSidecarTeamKeyLetADeviceIn(t *testing.T) {
	for _, letIn := range []*sidecar.DeviceLetIn{nil, {Way: ""}, {Way: "by_a_later_way", KeyName: "CI"}} {
		if row := sidecarDeviceLetInOf(letIn); row != nil {
			t.Errorf("%+v is said as %+v", letIn, row)
		}
	}
	for way, want := range map[string]string{
		sidecar.DeviceLetInFirst: SidecarLetInFirst, sidecar.DeviceLetInOwn: SidecarLetInOwn,
		sidecar.DeviceLetInPerson: SidecarLetInPerson, sidecar.DeviceLetInKey: SidecarLetInKey,
	} {
		row := sidecarDeviceLetInOf(&sidecar.DeviceLetIn{Way: way, Person: "ana@team.example", KeyName: "CI\nrunners", Role: "build", AtMs: 7, KeyStands: true})
		if row == nil || row.WayId != want || row.Person != "ana@team.example" || strings.Contains(row.KeyName, "\n") || row.Role != "build" || row.AtMillis != 7 || !row.KeyStands {
			t.Errorf("%s is said as %+v", way, row)
		}
	}
}

// Of what the log's Delegations admit, a key's alone counts: none of a Go app or of a device that forwards, and none that
// ended or was used up.
func TestSidecarTeamKeyStatementsThatLetDevicesIn(t *testing.T) {
	key := &sidecar.DelegationState{DelegationId: []byte{1}, AdmissionsLeft: 2}
	states := sidecarTeamLettingIn([]*sidecar.DelegationState{
		{DelegationId: []byte{2}, AdmissionsLeft: 2, GoApp: true}, {DelegationId: []byte{3}, AdmissionsLeft: 2, ForwardSidecarId: []byte{9}},
		key, {DelegationId: []byte{4}, AdmissionsLeft: 2, EndedAt: 5}, {DelegationId: []byte{5}},
	})
	if len(states) != 1 || states[0] != key {
		t.Errorf("%d statements count as a key's", len(states))
	}
}
