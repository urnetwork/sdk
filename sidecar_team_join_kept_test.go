//go:build !ios_extension && !js && !sidecar_page

package sdk

// sidecar_team_join_kept_test.go -- the invitation that a person joined with stays
// on this device for the Team's own Sidecar, whole and once; somebody who is in the
// Team can open it all the same; and one who is there already is told so.

import (
	"context"
	"testing"

	"github.com/urnetwork/connect"
)

// A source that keeps invitations, or can't.
type testTeamJoinKeptSource struct {
	*testTeamJoinSource
	kept  []string
	fails bool
}

func (self *testTeamJoinKeptSource) keep(ctx context.Context, networkId string, invite string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.kept = append(self.kept, networkId+" "+invite)
	return !self.fails
}

func openTestTeamJoinKeptView(t *testing.T, ownerCtx context.Context, source *testTeamJoinKeptSource) *SidecarTeamJoinViewController {
	t.Helper()
	view := newSidecarTeamJoinViewController(ownerCtx, source, &testTeamMember{})
	view.Start()
	sidecarViewSettle()
	return view
}

func TestSidecarTeamJoinKeepsTheInvitation(t *testing.T) {
	invite := testTeamInvite(7)
	link := "https://app.example/c#" + invite + "%23Abc-_9"
	already := &sidecarTeamError{code: "invite_already_member"}
	for name, test := range map[string]struct {
		change func(source *testTeamJoinKeptSource)
		text   string
		kept   []string
		// what the page then says
		state     string
		errorId   string
		role      string
		wasMember bool
		notKept   bool
	}{
		"with the part that only this device may have": {
			func(source *testTeamJoinKeptSource) {}, link, []string{testTeamNetworkId + " " + invite + "#Abc-_9"},
			SidecarTeamStepDone, "", SidecarTeamRoleAuditor, false, false,
		},
		"one that has no such part": {
			func(source *testTeamJoinKeptSource) {}, invite, []string{testTeamNetworkId + " " + invite},
			SidecarTeamStepDone, "", SidecarTeamRoleAuditor, false, false,
		},
		"the store does not take it": {
			func(source *testTeamJoinKeptSource) { source.fails = true }, invite, []string{testTeamNetworkId + " " + invite},
			SidecarTeamStepDone, "", SidecarTeamRoleAuditor, false, true,
		},
		"somebody who is in the Team": {
			func(source *testTeamJoinKeptSource) {
				source.joinErr, source.refuses = already, &sidecarTeamJoined{networkId: testTeamNetworkId, wasMember: true}
			}, link, []string{testTeamNetworkId + " " + invite + "#Abc-_9"}, SidecarTeamStepDone, "", "", true, false,
		},
		"on a device that is signed in to it": {
			func(source *testTeamJoinKeptSource) {
				source.joinErr, source.refuses, source.here = already, &sidecarTeamJoined{networkId: testTeamNetworkId, wasMember: true}, testTeamNetworkId
			}, link, nil, SidecarTeamStepFailed, SidecarTeamErrorInviteHere, "", false, false,
		},
		"a refusal that names no Team": {
			func(source *testTeamJoinKeptSource) { source.joinErr = already }, link, nil,
			SidecarTeamStepFailed, "invite_already_member", "", false, false,
		},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testTeamJoinKeptSource{testTeamJoinSource: newTestTeamJoinSource()}
			test.change(source)
			view := openTestTeamJoinKeptView(t, ownerCtx, source)
			defer view.Close()
			view.SetInvite(test.text)
			// the Team is on the page before anybody can join it
			sidecarViewSettle()
			view.Join(test.text)
			sidecarViewSettle()
			snapshot := view.GetSnapshot()
			if snapshot.StateId != test.state || snapshot.ErrorId != test.errorId || snapshot.RoleId != test.role || snapshot.WasMember != test.wasMember || snapshot.NotKept != test.notKept {
				t.Errorf("%s: %+v", name, snapshot)
			}
			connect.AssertEqual(t, source.kept, test.kept)
			// the server is given no more than the bearer
			connect.AssertEqual(t, source.joined, []string{invite})
		})
	}
}

// The store has the invitation for this person's own device in the Team, and for no
// other person's or Team's.
func TestSidecarTeamJoinKeptIsThePersonsOwn(t *testing.T) {
	_, api := newTestApi(t, newTeamTestServer())
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, ""))
	joins := newSidecarTeamJoins(newSidecarKeyStoreAdapter(newTestSidecarKeyStore()), defaultSidecarTeamJoinsSettings())
	source := &sidecarTeamJoinKeptSource{sidecarTeamJoinApiSource: sidecarTeamJoinApiSource{api: api}, joins: joins}
	link := testTeamInviteLink(t, teamTestSidecarId(t, teamTestInviteId))
	connect.AssertEqual(t, source.networkId(), credentialTestNetworkId)
	connect.AssertEqual(t, source.keep(context.Background(), credentialTestOtherNetworkId, link), true)
	connect.AssertEqual(t, source.keep(context.Background(), "no id", link), false)
	_, userId, _ := networkCredentialIdentity(source.api.GetByJwt())
	for _, test := range []struct{ networkId, userId, invite string }{
		{credentialTestOtherNetworkId, userId, link}, {credentialTestOtherNetworkId, "another person", ""}, {credentialTestNetworkId, userId, ""},
	} {
		networkId, err := connect.ParseId(test.networkId)
		connect.AssertEqual(t, err, nil)
		invite, err := joins.inviteOf(networkId, test.userId)
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, invite, test.invite)
	}
	source.joins = nil
	connect.AssertEqual(t, source.keep(context.Background(), credentialTestOtherNetworkId, link), false)
}
