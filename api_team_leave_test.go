//go:build !ios_extension && !sidecar_http && !js

package sdk

// The answers to a leaving, as the screens tell them apart: what was refused
// before anything was done, and what nobody can say. And what tells afterwards
// whether the person is still in the Team.

import (
	"context"
	"errors"
	"net/http"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

func TestTeamLeaveAnswers(t *testing.T) {
	status := func(code int, body string) error {
		return &connect.HttpStatusError{StatusCode: code, Status: http.StatusText(code), Body: []byte(body)}
	}
	refused := func(code string) *apiTeamLeaveResult {
		return &apiTeamLeaveResult{Error: &sidecarTeamRouteError{Code: code, Message: "synthetic"}}
	}
	for _, test := range []struct {
		name   string
		result *apiTeamLeaveResult
		err    error
		code   string
	}{
		{"left", &apiTeamLeaveResult{Left: true, SignatureOwed: true}, nil, ""},
		{"the last Owner", refused("last_owner"), nil, SidecarTeamErrorLastOwner},
		{"an earlier end to sign", refused("admins_unsigned"), nil, SidecarTeamErrorAdminsUnsigned},
		{"too few admins", refused("too_few_admins"), nil, SidecarTeamErrorTooFewAdmins},
		{"a refusal with no code", refused(""), nil, sidecarTeamCodeRefused},
		{"an old sign-in", nil, status(http.StatusForbidden, `{"code":"sign_in_again"}`), SidecarTeamErrorSignInAgain},
		{"a sign-in that ended", nil, status(http.StatusUnauthorized, ""), SidecarTeamErrorSignedOut},
		{"no Teams there", nil, status(http.StatusServiceUnavailable, ""), SidecarTeamErrorUnavailable},
		{"another sign-in", nil, &connect.RequestNotSentError{Err: errors.New("synthetic")}, SidecarTeamErrorChanged},
		{"a server that failed", nil, status(http.StatusInternalServerError, ""), SidecarTeamErrorUnknown},
		{"a gateway that failed", nil, status(http.StatusBadGateway, ""), SidecarTeamErrorUnknown},
		{"a connection that broke", nil, errors.New("synthetic"), SidecarTeamErrorUnknown},
		{"no answer", nil, nil, SidecarTeamErrorUnknown},
		{"an answer that says nothing", &apiTeamLeaveResult{}, nil, SidecarTeamErrorUnknown},
	} {
		code := ""
		if refusal := sidecarTeamErrorOf(sidecarTeamLeaveError(test.result, test.err)); refusal != nil {
			code = refusal.code
		}
		if code != test.code {
			t.Errorf("%s: %q, want %q", test.name, code, test.code)
		}
	}
}

// Only the sign-in that left can say that its person is not in the Team any
// more. After a sign-out, or with another sign-in, nobody can.
func TestTeamLeaveIsLookedUpByItsOwnSignIn(t *testing.T) {
	target := sidecarTeamTarget{networkId: credentialTestNetworkId, networkName: "team-test", memberId: teamTestMemberId}
	for _, test := range []struct {
		name  string
		byJwt string
	}{
		{"signed out", ""},
		{"another network", teamTestNetworkJwt(t, NewId().IdStr, teamTestMemberId)},
		{"another member", teamTestNetworkJwt(t, credentialTestNetworkId, teamTestOtherMemberId)},
	} {
		source, server, _ := newTestTeamChargesSource(t)
		server.set("GET /account/networks", http.StatusOK, `{"networks":[]}`)
		source.api.SetByJwt(test.byJwt)
		in, err := source.stillIn(context.Background(), target)
		if code := sidecarTeamErrorCodeOf(err); in || code != SidecarTeamErrorUnknown {
			t.Errorf("%s: %t, %q", test.name, in, code)
		}
		if requests := server.take(); len(requests) != 0 {
			t.Errorf("%s: it asked %+v", test.name, requests)
		}
	}
}

// The app asks other things while its person leaves, which the server refuses as soon as they left. The app hears that
// they left first and of the sign-out after it, once, whichever credential was refused, and while a look finds out what
// became of a lost answer. A person's own sign-out waits for nothing, and somebody else's sign-in stays.
func TestTeamLeaveIsToldBeforeTheSignInEnds(t *testing.T) {
	refused := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "Unauthorized"}
	open := func(t *testing.T) (*sidecarTeamCoreSource, *teamTestServer, sidecarTeamTarget, *[]string) {
		// both of the app's credentials are of one sign-in, as the server gives them: the end of one is the other's
		claims := func(of string) gojwt.MapClaims {
			return gojwt.MapClaims{"network_id": credentialTestNetworkId, "network_name": "team-test", "user_id": credentialTestUserId,
				"member_id": teamTestMemberId, "session_id": "leaving", "marker": of}
		}
		client := claims("client")
		client["client_id"], client["device_id"] = credentialTestClientId, credentialTestDeviceId
		server := newTeamTestServer()
		_, api := newTestApi(t, server)
		api.SetByJwt(credentialTestJwt(t, claims("network")))
		installTestDeviceByJwt(t, api, nil, credentialTestJwt(t, client), nil)
		team := newTestTeam(t, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true})
		team.SetApi(api)
		source := &sidecarTeamCoreSource{api: api, team: team, settings: &sidecarTeamSourceSettings{}}
		heard := &[]string{}
		t.Cleanup(source.api.AddAuthLogoutListener(testTeamLeaveLogout(func() { *heard = append(*heard, "signed out") })).Close)
		return source, server, sidecarTeamTarget{networkId: credentialTestNetworkId, networkName: "team-test", memberId: teamTestMemberId}, heard
	}

	t.Run("the credential that left", func(t *testing.T) {
		source, _, _, heard := open(t)
		target := source.api.captureNetworkTarget()
		release := source.holdSignIn()
		for range 2 {
			if !source.api.rejectNetworkCredential(target, "") {
				t.Fatal("a rejection held back reads as another sign-in's")
			}
		}
		if byJwt := source.api.GetByJwt(); len(*heard) != 0 || !source.api.networkTargetCurrent(target) {
			t.Fatalf("before the person was told: %v, %t", *heard, byJwt == "")
		}
		*heard = append(*heard, "left")
		release()
		release()
		connect.AssertEqual(t, *heard, []string{"left", "signed out"})
		connect.AssertEqual(t, source.api.HasNetworkCredential(), false)
		// and from then on at once
		source.api.SetByJwt(target.byJwt)
		source.api.rejectNetworkCredential(source.api.captureNetworkTarget(), "")
		connect.AssertEqual(t, len(*heard), 3)
	})

	t.Run("the look after a lost answer", func(t *testing.T) {
		source, server, target, heard := open(t)
		server.set("GET /account/networks", http.StatusUnauthorized, "")
		release := source.holdSignIn()
		in, err := source.stillIn(context.Background(), target)
		if in || err != nil || len(*heard) != 0 {
			t.Fatalf("still in = %t, %v, heard %v", in, err, *heard)
		}
		release()
		connect.AssertEqual(t, *heard, []string{"signed out"})
	})

	t.Run("a look that says they are still in, or nothing", func(t *testing.T) {
		source, server, target, heard := open(t)
		release := source.holdSignIn()
		defer release()
		network := `{"network_id":"` + credentialTestNetworkId + `","network_name":"team-test","role":"member","tier":"team"}`
		for _, test := range []struct {
			status int
			body   string
			in     bool
			code   string
		}{
			{http.StatusOK, `{"networks":[` + network + `]}`, true, ""},
			{http.StatusOK, `{"networks":[]}`, false, ""},
			{http.StatusOK, `{"networks":[],"more":true}`, false, SidecarTeamErrorUnknown},
			{http.StatusOK, `{}`, false, SidecarTeamErrorUnknown},
			{http.StatusForbidden, "", false, SidecarTeamErrorUnknown},
			{http.StatusInternalServerError, "", false, SidecarTeamErrorUnknown},
		} {
			server.set("GET /account/networks", test.status, test.body)
			in, err := source.stillIn(context.Background(), target)
			if code := sidecarTeamErrorCodeOf(err); in != test.in || code != test.code {
				t.Errorf("%d %s: %t, %q", test.status, test.body, in, code)
			}
		}
		connect.AssertEqual(t, len(*heard), 0)
	})

	t.Run("somebody else's sign-in", func(t *testing.T) {
		source, _, _, heard := open(t)
		release := source.holdSignIn()
		source.api.rejectNetworkCredential(source.api.captureNetworkTarget(), confirmedRejectionCause(refused))
		other := teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestOtherMemberId)
		source.api.SetByJwt(other)
		release()
		if len(*heard) != 0 || source.api.captureNetworkTarget().byJwt != other {
			t.Fatalf("heard %v", *heard)
		}
	})

	t.Run("their own sign-out", func(t *testing.T) {
		source, _, _, heard := open(t)
		release := source.holdSignIn()
		defer release()
		source.api.signOutNetworkCredential(source.api.captureNetworkTarget())
		connect.AssertEqual(t, *heard, []string{"signed out"})
	})
}

type testTeamLeaveLogout func()

func (self testTeamLeaveLogout) AuthLogout() {
	self()
}
