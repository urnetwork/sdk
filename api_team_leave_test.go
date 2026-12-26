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
	target := sidecarTeamTarget{networkId: credentialTestNetworkId, networkName: "credential-test", memberId: teamTestMemberId}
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
