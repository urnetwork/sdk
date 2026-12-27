//go:build !ios_extension && !js

package sdk

// sidecar_team_join_view_source_test.go -- the calls of joining a Team as the
// server sees them, and the invitation's form as the sidecar core has it.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The sdk's own reading of an invitation, for builds with no core, is the core's.
func TestSidecarTeamInviteIsTheCoresOwn(t *testing.T) {
	invite := testTeamInvite(9)
	for _, text := range []string{invite, invite[:len(invite)-1], invite + "a", strings.ToUpper(invite), "ur-invite-", strings.Replace(invite, "-", "_", 1)} {
		want := ""
		if parsed, err := sidecar.ParseMemberInvite(text, nil); err == nil {
			want = parsed.Bearer()
			parsed.Erase()
		}
		if bearer := sidecarTeamInviteOf(text); bearer != want {
			t.Fatalf("%q is %q, and the core has %q", text, bearer, want)
		}
	}
}

func TestSidecarTeamJoinReachesItsRoutes(t *testing.T) {
	server := newTeamTestServer()
	ctx, api := newTestApi(t, server)
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, "")
	api.SetByJwt(networkJwt)
	source := &sidecarTeamJoinApiSource{api: api}
	switchedJwt := teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestMemberId)
	invite := testTeamInvite(9)

	server.set("GET /network/user", 0, `{"network_user":{"user_id":"`+credentialTestUserId+`","user_auth":"me@team-test.example","network_name":"mine","user_auths":[{"user_auth":"+15550100","auth_type":"phone"},{"user_auth":"me@team-test.example","auth_type":"email"},{"user_auth":"work@team-test.example","auth_type":"email"}]}}`)
	signIn, err := source.signIn(ctx)
	if err != nil || !slices.Equal(signIn.addresses, []string{"me@team-test.example", "work@team-test.example"}) || signIn.networkName != "mine" {
		t.Fatalf("signs in as %+v, %v", signIn, err)
	}

	// a name with a line break stays one line
	if signIn := sidecarTeamJoinSignInOf(&NetworkUser{UserAuth: "me@team-test.example\n", NetworkName: "ac\nme"}); signIn.networkName != "ac me" || !slices.Equal(signIn.addresses, []string{"me@team-test.example"}) {
		t.Fatalf("signs in as %+v", signIn)
	}

	server.set("POST /network/member-invite-accept", 0, `{"network_id":"`+credentialTestOtherNetworkId+`","member_id":"`+teamTestMemberId+`","invited_role":"admin"}`)
	joined, err := source.join(ctx, invite)
	if err != nil || joined.networkId != credentialTestOtherNetworkId || joined.role != SidecarTeamRoleAdmin || joined.waitingForSeat || joined.networkId == source.networkId() {
		t.Fatalf("joined %+v, %v", joined, err)
	}
	server.set("POST /auth/network-switch", 0, `{"by_jwt":"`+switchedJwt+`","network_id":"`+credentialTestOtherNetworkId+`"}`)
	secret, err := source.open(ctx, joined.networkId)
	if err != nil || secret.text() != switchedJwt {
		t.Fatalf("opened %v", err)
	}
	requests := server.seen()
	connect.AssertEqual(t, len(requests), 3)
	connect.AssertEqual(t, requests[1].body, `{"invite_bearer":"`+invite+`"}`)
	connect.AssertEqual(t, requests[2].body, `{"network_id":"`+credentialTestOtherNetworkId+`"}`)
	for _, request := range requests {
		connect.AssertEqual(t, request.byJwt, networkJwt)
	}

	// a sign-in of another network than the one joined is not taken
	server.set("POST /auth/network-switch", 0, `{"by_jwt":"`+networkJwt+`","network_id":"`+credentialTestOtherNetworkId+`"}`)
	if secret, err := source.open(ctx, joined.networkId); err == nil || secret != nil {
		t.Fatal("took another network's sign-in")
	}

	// every seat of the Team is taken
	server.set("POST /network/member-invite-accept", 0, `{"network_id":"`+credentialTestOtherNetworkId+`","member_id":"`+teamTestMemberId+`","waiting_for_seat":true}`)
	if joined, err := source.join(ctx, invite); err != nil || !joined.waitingForSeat || joined.role != SidecarTeamRoleMember {
		t.Fatalf("waits as %+v, %v", joined, err)
	}

	// the Team that this sign-in is in already
	server.set("POST /network/member-invite-accept", 0, `{"network_id":"`+credentialTestNetworkId+`","member_id":"`+teamTestMemberId+`"}`)
	if joined, err := source.join(ctx, invite); err != nil || joined.networkId != source.networkId() {
		t.Fatalf("this Team is %+v, %v", joined, err)
	}
}

func TestSidecarTeamJoinSaysWhyItWasRefused(t *testing.T) {
	server := newTeamTestServer()
	ctx, api := newTestApi(t, server)
	source := &sidecarTeamJoinApiSource{api: api}
	invite := testTeamInvite(9)
	refused := func(ctx context.Context) *sidecarTeamError {
		t.Helper()
		joined, err := source.join(ctx, invite)
		if err == nil || joined != nil {
			t.Fatalf("joined %+v", joined)
		}
		return sidecarTeamErrorOf(err)
	}
	connect.AssertEqual(t, refused(ctx).code, SidecarTeamErrorSignedOut)
	connect.AssertEqual(t, len(server.seen()), 0)

	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, ""))
	for _, each := range []struct {
		status  int
		body    string
		code    string
		message string
	}{
		{0, `{"error":{"message":"The invite is for another email address."}}`, "refused", "The invite is for another email address."},
		{0, `{"error":{"code":"expired","message":"The invite expired."}}`, "expired", "The invite expired."},
		{0, `{"error":{"code":"expired","message":"The invite expired.\nJoin again."}}`, "expired", "The invite expired. Join again."},
		{0, `{}`, SidecarTeamErrorUnknown, ""},
		{0, `not json`, SidecarTeamErrorUnknown, ""},
		{http.StatusForbidden, "An invite is accepted with a person's own sign-in.", SidecarTeamErrorRole, "An invite is accepted with a person's own sign-in."},
		{http.StatusPaymentRequired, `{"limit_key":"seats"}`, SidecarTeamErrorUpgrade, ""},
		{http.StatusTooManyRequests, `{"retry_after_ms":1500}`, SidecarTeamErrorLimited, ""},
		{http.StatusServiceUnavailable, "", SidecarTeamErrorUnavailable, ""},
	} {
		server.set("POST /network/member-invite-accept", each.status, each.body)
		if refusal := refused(ctx); refusal.code != each.code || refusal.message != each.message {
			t.Fatalf("%d %s is %+v", each.status, each.body, refusal)
		}
	}
	// a call that nobody answered may have joined
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	connect.AssertEqual(t, refused(cancelCtx).code, SidecarTeamErrorUnknown)
}

// What the app gives a person to send is the link, and its invitation is behind
// the "#".
func TestSidecarTeamInviteLink(t *testing.T) {
	api := newApi(t.Context(), connect.NewClientStrategy(t.Context(), connect.DefaultClientStrategySettings()), "https://api.example")
	defer api.Close()
	invite := testTeamInvite(9)
	connect.AssertEqual(t, api.teamInviteLink(invite), invite)
	api.linkHostName = connectLinkHostName(NewNetworkSpaceKey("space.example", "main"), &NetworkSpaceValues{LinkHostName: "link.example"})
	connect.AssertEqual(t, api.teamInviteLink(invite), "https://link.example/c#"+invite)
	connect.AssertEqual(t, api.teamInviteLink(""), "")
	connect.AssertEqual(t, sidecarTeamInviteOf(api.teamInviteLink(invite)), invite)
	// a part for the invited device stays one with the link in every app that finds links in text
	link := api.teamInviteLink(invite + "#" + testTeamInviteFragment)
	connect.AssertEqual(t, link, "https://link.example/c#"+invite+"%23"+testTeamInviteFragment)
	connect.AssertEqual(t, sidecarTeamInviteOf(link), invite)
	connect.AssertEqual(t, sidecarTeamWholeInviteOf(link), invite+"#"+testTeamInviteFragment)
}

// The page's own read of an invitation carries the invitation alone, and no sign-in.
func TestSidecarTeamInvitationIsReadWithNoSignIn(t *testing.T) {
	_, api := newTestApi(t, newTeamTestServer())
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, ""))
	answer := `{"network_name":"acme","invited_role":"admin","inviter_email":"ada@example.com","expire_time":"2026-12-30T00:00:00Z","accepted":true,"name_changed_ms":7000}`
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, requestBody []byte, byJwt string) ([]byte, error) {
		if requestUrl != api.apiUrl+"/network/member-invite-read" || byJwt != "" || string(requestBody) != `{"invite_bearer":"`+testTeamInvite(7)+`"}` {
			t.Errorf("sent %s, with a sign-in: %v", requestUrl, byJwt != "")
		}
		return []byte(answer), nil
	})
	source := &sidecarTeamJoinApiSource{api: api}
	invitation, err := source.invitation(t.Context(), testTeamInvite(7))
	if err != nil || invitation.stateId != SidecarTeamInvitationReady || invitation.teamName != "acme" || invitation.role != SidecarTeamRoleAdmin ||
		invitation.inviterEmail != "ada@example.com" || invitation.expiresMillis != time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC).UnixMilli() || !invitation.accepted ||
		invitation.snapshot().NameChangedMillis != 7000 {
		t.Fatalf("%+v: %v", invitation, err)
	}
	answer = `{"error":{"message":"The invite is not valid.","code":"invite_invalid"}}`
	if _, err := source.invitation(t.Context(), testTeamInvite(7)); sidecarTeamErrorOf(err).code != SidecarTeamErrorInviteInvalid {
		t.Fatalf("refused: %v", err)
	}
	answer = `{}`
	if _, err := source.invitation(t.Context(), testTeamInvite(7)); sidecarTeamErrorOf(err).code != SidecarTeamErrorFailed {
		t.Fatalf("nothing in the answer: %v", err)
	}
}
