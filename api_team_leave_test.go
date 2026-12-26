//go:build !ios_extension && !sidecar_http && !sidecar_page

package sdk

// The answers to a leaving, as the screens tell them apart: what was refused
// before anything was done, and what nobody can say.

import (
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
