//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_open_invites_test.go -- the open invites' two routes over a server
// the test sets: every page, a page that goes round, and what a refusal is.

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func TestSidecarTeamReadsAndTakesBackOpenInvites(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "owner"}}
	team, api, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	source := &sidecarTeamCoreSource{owner: &Sidecar{}, api: api, team: team, settings: defaultSidecarTeamSourceSettings()}
	teamTestRead(t, team)
	server.take()

	first, second := "0190c2a4-0000-7000-8000-000000000001", "0190c2a4-0000-7000-8000-000000000002"
	invite := func(inviteId string, role string) string {
		return `{"invite_id":"` + inviteId + `","email":"kim@team.example","role":"` + role + `","inviter_member_id":"` + teamTestMemberId + `","expire_time":"2026-12-31T00:00:00Z"}`
	}
	server.set("GET /network/member-invites", 0, `{"invites":[`+invite(first, "member")+`,`+invite(second, "a-later-role")+`]}`)
	open, err := source.openInvites(context.Background())
	if err != nil || open.more || len(open.invites) != 2 || open.invites[0] != (sidecarTeamOpenInvite{inviteId: first, email: "kim@team.example", role: SidecarTeamRoleMember,
		inviterMemberId: teamTestMemberId, expireMillis: 1_798_675_200_000}) || open.invites[1].role != "" {
		t.Fatalf("the open invites: %+v, %v", open, err)
	}
	// a page that says there is more, and then the same again, is not a list
	server.set("GET /network/member-invites", 0, `{"invites":[`+invite(first, "member")+`],"more":true}`)
	server.take()
	if open, err := source.openInvites(context.Background()); err == nil {
		t.Fatalf("a page that goes round: %+v", open)
	}
	asked := server.take()
	if len(asked) != 2 || asked[0].rawQuery != "" || asked[1].rawQuery != "after="+first {
		t.Fatalf("asked %+v", asked)
	}
	server.set("GET /network/member-invites", http.StatusForbidden, `{"required":"invite_members"}`)
	if _, err := source.openInvites(context.Background()); err == nil {
		t.Error("a refusal is a list")
	}

	server.set("POST /network/member-invite-revoke", 0, `{}`)
	if err := source.takeInviteBack(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, core.forgotten, []sidecar.Id{teamTestSidecarId(t, first)})
	for _, code := range []string{SidecarTeamErrorInviteAccepted, SidecarTeamErrorInviteNotOpen} {
		server.set("POST /network/member-invite-revoke", 0, `{"error":{"code":"`+code+`","message":"no"}}`)
		var refusal *sidecarTeamError
		if err := source.takeInviteBack(context.Background(), second); !errors.As(err, &refusal) || refusal.code != code || refusal.message != "no" {
			t.Errorf("%s: %v", code, err)
		}
	}
	// nothing is known of an answer that was lost
	server.set("POST /network/member-invite-revoke", http.StatusBadGateway, "")
	var refusal *sidecarTeamError
	if err := source.takeInviteBack(context.Background(), second); !errors.As(err, &refusal) || refusal.code != SidecarTeamErrorUnknown {
		t.Errorf("a lost answer: %v", err)
	}
	connect.AssertEqual(t, len(core.forgotten), 1)
}
