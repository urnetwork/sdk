//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_waiting_source_test.go -- whose a waiting device is, by the sign-in
// of the person who looks: their own in a Team, and in a network of their own.

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarTeamAdmissionIsThePersonsOwn(t *testing.T) {
	idOf := func(text string) *Id {
		id, err := ParseId(text)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, each := range []struct {
		name     string
		memberId string
		admitted string
		mine     bool
		reads    string
	}{
		{"a Team's member", teamTestMemberId, teamTestMemberId, true, SidecarTeamDeviceReadsMailAndPasswords},
		{"a colleague", teamTestMemberId, teamTestOtherMemberId, false, ""},
		// a Team's sign-in names the member, and the user is somebody else's id
		{"a Team's user", teamTestMemberId, credentialTestUserId, false, ""},
		{"a network of their own", "", credentialTestUserId, true, SidecarTeamDeviceReadsAll},
		{"another in it", "", teamTestOtherUserId, false, ""},
	} {
		server := newTeamTestServer()
		core := &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}
		team, api, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, each.memberId))
		source := &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}
		pending := &SidecarApprovalList{}
		pending.Add(&SidecarApprovalItem{
			Kind: SidecarApprovalKindAdmission, ApprovalId: NewId(), SidecarId: NewId(), MemberId: idOf(each.admitted), SafetyNumber: testSafetyNumber,
		})
		admissions := source.admissionsOf(pending)
		if len(admissions) != 1 || admissions[0].mine != each.mine || admissions[0].reads() != each.reads {
			t.Errorf("%s: %+v", each.name, admissions)
		}
		// a browser carries what is said before the yes, and nothing else does
		if admissions[0].browserNoteId != "" || admissions[0].browserNoteText != "" {
			t.Errorf("%s: a device that is no browser says %q", each.name, admissions[0].browserNoteText)
		}
		pending.Get(0).Browser = true
		note := sidecar.ApprovalBrowserMeaning()
		if admissions = source.admissionsOf(pending); admissions[0].browserNoteId != SidecarApprovalNoteDoesAdmitBrowser || admissions[0].browserNoteText != note.Text {
			t.Errorf("%s: a browser: %+v", each.name, admissions)
		}
	}
}
