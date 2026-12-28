//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_waiting_source_test.go -- whose a waiting device is, by the sign-in
// of the person who looks: their own in a Team, and in a network of their own.
// And what the page says of the browsers that a yes signs out, which the core names.

import (
	"context"
	"slices"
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

// Which browsers it signs out is said before the yes too, also for one that only reads, and the yes names those that were
// said. Another list is another request, whose page says it again.
func TestSidecarTeamWaitingSaysWhichBrowsersItSignsOut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		browsers := []sidecar.SidecarSignedOutBrowser{{SidecarId: sidecar.NewId(), Name: "Firefox on Linux", LastUseMs: 1}, {SidecarId: sidecar.NewId(), LastUseMs: 2}}
		reader := testTeamAdmission(1)
		reader.signsOut = sidecarTeamSignsOutText(&sidecar.SidecarSignsOut{Browsers: browsers[:1], Days: 90, Mine: true})
		source := newTestTeamWaitingSource(reader, testTeamAdmission(2))
		view := openTestTeamWaitingView(t, ownerCtx, source)
		if request := view.request(2); request.SignsOutNoteId != "" || request.SignsOutBrowsers.Len() != 0 || !request.CanApprove {
			t.Fatalf("one that signs out nobody: %s", sidecarTestJson(t, request))
		}
		before := view.request(1)
		if before.SignsOutNoteId != "signs_out_browser" || before.SignsOutDays != 90 || before.SignsOutBrowsers.Len() != 1 ||
			before.SignsOutBrowsers.Get(0).Name != "Firefox on Linux" || before.CanApprove {
			t.Fatalf("one: %s", sidecarTestJson(t, before))
		}
		view.SayBrowserNoteShown(before.Id)
		sidecarViewSettle()
		if !view.GetSnapshot().Request.CanApprove {
			t.Fatal("shown, and still no yes")
		}
		reader.signsOut = sidecarTeamSignsOutText(&sidecar.SidecarSignsOut{Browsers: browsers, Days: 90, Mine: true})
		source.say(reader)
		sidecarViewSettle()
		after := view.GetSnapshot().Request
		if after.Id == before.Id || after.CanApprove || after.SignsOutNoteId != "signs_out_browsers" ||
			after.SignsOutBrowsers.Get(1).Name != browsers[1].SidecarId.String()[:8] {
			t.Fatalf("the changed list: %s", sidecarTestJson(t, after))
		}
		view.SayBrowserNoteShown(after.Id)
		view.Approve(after.Id)
		sidecarViewSettle()
		if !slices.Equal(source.signedOut, []string{reader.signsOut}) {
			t.Fatalf("the yes names %v", source.signedOut)
		}
	})
}
