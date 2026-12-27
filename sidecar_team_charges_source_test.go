//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_charges_source_test.go -- the two calls of the Team's charges at a
// server of the test's: what they send, whose sign-in they carry, and what each
// answer is to the screen.

import (
	"context"
	"net/http"
	"testing"
)

const testTeamChargesRoute = "/network/team-charges"

func newTestTeamChargesSource(t *testing.T) (*sidecarTeamCoreSource, *teamTestServer, string) {
	t.Helper()
	server := newTeamTestServer()
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	core := &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}
	team, api, _ := newTestTeamWithApi(t, server, core, networkJwt)
	return &sidecarTeamCoreSource{api: api, team: team, settings: &sidecarTeamSourceSettings{}}, server, networkJwt
}

func TestSidecarTeamChargesReadsWhatTheServerSays(t *testing.T) {
	source, server, networkJwt := newTestTeamChargesSource(t)
	for _, each := range []struct {
		status int
		body   string
		want   *sidecarTeamChargesNow
		code   string
	}{
		{200, `{"allowed":true,"can_change":true}`, &sidecarTeamChargesNow{allowed: true, canChange: true}, ""},
		{200, `{"allowed":false,"can_change":false}`, &sidecarTeamChargesNow{}, ""},
		// no value is not no
		{200, `{"can_change":true}`, nil, SidecarTeamErrorFailed},
		{404, "404 page not found", &sidecarTeamChargesNow{absent: true}, ""},
		{403, `{"error":"This network is no team.","code":"team_charges_no_team"}`, &sidecarTeamChargesNow{absent: true}, ""},
		{403, `{"error":"a client token"}`, nil, SidecarTeamErrorRole},
		{500, "failed", nil, SidecarTeamErrorFailed},
		{503, "later", nil, SidecarTeamErrorUnavailable},
	} {
		server.set("GET "+testTeamChargesRoute, each.status, each.body)
		server.take()
		now, err := source.charges(context.Background(), teamTestMemberId)
		if code := sidecarTeamErrorCodeOf(err); code != each.code || (now == nil) != (each.want == nil) || now != nil && *now != *each.want {
			t.Errorf("%d %s: %+v, %q", each.status, each.body, now, code)
		}
		sent := 1
		if each.status == http.StatusServiceUnavailable {
			// a read is asked again once
			sent = 2
		}
		if requests := server.take(); len(requests) != sent || requests[0].byJwt != networkJwt || requests[0].body != "" {
			t.Errorf("%d: it sent %+v", each.status, requests)
		}
	}
}

func TestSidecarTeamChargesSendsOneValue(t *testing.T) {
	source, server, networkJwt := newTestTeamChargesSource(t)
	for _, each := range []struct {
		status int
		body   string
		code   string
	}{
		{200, `{"allowed":false,"ended_charge_grant_count":3}`, ""},
		// done, and what came back says nothing
		{200, `{}`, SidecarTeamErrorUnknown},
		{500, "failed", SidecarTeamErrorUnknown},
		{403, `{"error":"Not this role.","code":"team_charges_role"}`, SidecarTeamErrorRole},
		{403, `{"error":"No team.","code":"team_charges_no_team"}`, SidecarTeamErrorChanged},
	} {
		server.set("POST "+testTeamChargesRoute, each.status, each.body)
		server.take()
		allowed, err := source.setCharges(context.Background(), teamTestMemberId, false)
		if code := sidecarTeamErrorCodeOf(err); code != each.code || allowed {
			t.Errorf("%d %s: %t, %q", each.status, each.body, allowed, code)
		}
		if requests := server.take(); len(requests) != 1 || requests[0].body != `{"allowed":false}` || requests[0].byJwt != networkJwt {
			t.Errorf("%d: it sent %+v", each.status, requests)
		}
	}
}

// Another person's sign-in, or another Api of the app's, sends nothing.
func TestSidecarTeamChargesAreTheMembersOwn(t *testing.T) {
	source, server, _ := newTestTeamChargesSource(t)
	server.set("POST "+testTeamChargesRoute, 200, `{"allowed":false,"ended_charge_grant_count":0}`)
	server.take()
	if _, err := source.setCharges(context.Background(), teamTestOtherMemberId, false); err == nil {
		t.Error("another member's change was sent")
	}
	_, other := newTestApi(t, server)
	source.team.SetApi(other)
	server.take()
	if _, err := source.setCharges(context.Background(), teamTestMemberId, false); sidecarTeamErrorCodeOf(err) != SidecarTeamErrorChanged {
		t.Errorf("another Api: %v", err)
	}
	for _, request := range server.take() {
		if request.path == testTeamChargesRoute {
			t.Errorf("it sent %+v", request)
		}
	}
}

func sidecarTeamErrorCodeOf(err error) string {
	if err == nil {
		return ""
	}
	return sidecarTeamErrorOf(err).code
}
