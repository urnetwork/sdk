//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_mail_switch_test.go -- mail off for the whole network and on again (owner decisions 1166 and 1257): whose
// sign-in asks for it, what an answer that isn't the route's counts for, and what the core and the daemon say of it.

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Each way asks its route with the person's own sign-in, a Team's or a personal network's, and never with a device's
// token or for another network.
func TestNetworkMailSwitchIsAPersonsOwnSignIn(t *testing.T) {
	network := credentialTestNetworkId
	for _, trial := range []struct {
		name      string
		networkId string
		member    string
		// the Sidecar's own network
		ownId string
		code  string
	}{
		{"team", network, teamTestMemberId, network, ""},
		{"personal", network, "", network, ""},
		{"wrong network", network, teamTestMemberId, NewId().String(), sidecarTeamCodeWrongNetwork},
		{"a device's token", "", "", network, sidecarTeamCodeCredential},
	} {
		t.Run(trial.name, func(t *testing.T) {
			server := newTeamTestServer()
			jwt := ""
			if trial.networkId != "" {
				jwt = teamTestNetworkJwt(t, trial.networkId, trial.member)
			}
			team, api, _ := newTestTeamWithApi(t, server, &testTeamCore{network: teamTestConnectId(t, trial.ownId), networkKnown: true}, jwt)
			server.set("POST /mail/disable", 200, `{"disabled":true}`)
			server.set("POST /mail/enable-again", 200, `{"enabled_time":1710000000000}`)
			for _, on := range []bool{false, true} {
				server.take()
				refusal := team.switchNetworkMail(t.Context(), sidecarTeamCredentialOf(api.networkCredential()), on)
				seen := server.take()
				if trial.code != "" {
					if refusal == nil || refusal.Code != trial.code || len(seen) != 0 {
						t.Errorf("on %t: %+v, asked %d times", on, refusal, len(seen))
					}
					continue
				}
				want := "/mail/disable"
				if on {
					want = "/mail/enable-again"
				}
				if refusal != nil || len(seen) != 1 || seen[0].method != "POST" || seen[0].path != want || seen[0].byJwt != jwt || seen[0].rawQuery != "" {
					t.Errorf("on %t: %+v, asked %+v", on, refusal, seen)
				}
			}
		})
	}
}

// A refusal has the Team's own code, and an answer that isn't the route's turned nothing on or off that is known.
func TestNetworkMailSwitchTakesTheRoutesOwnAnswerAlone(t *testing.T) {
	server := newTeamTestServer()
	jwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	team, api, _ := newTestTeamWithApi(t, server, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}, jwt)
	for _, trial := range []struct {
		on     bool
		status int
		body   string
		code   string
	}{
		{false, 200, `{"disabled":false}`, ""},
		{false, 200, `{}`, sidecarTeamCodeError},
		{false, 200, `{"enabled_time":1710000000000}`, sidecarTeamCodeError},
		{true, 200, `{"enabled_time":0}`, sidecarTeamCodeError},
		{true, 200, `{"disabled":true}`, sidecarTeamCodeError},
		{true, 403, `{}`, sidecarTeamCodeRole},
		{true, 403, `{"error":"Sign in again to do this.","code":"sign_in_again"}`, sidecarTeamCodeSignInAgain},
		{false, 403, `{"error":"Sign in again to do this.","code":"sign_in_again"}`, sidecarTeamCodeSignInAgain},
		{false, 403, `{}`, sidecarTeamCodeRole},
		{false, 503, `{}`, sidecarTeamCodeUnavailable},
	} {
		route := "POST /mail/disable"
		if trial.on {
			route = "POST /mail/enable-again"
		}
		server.set(route, trial.status, trial.body)
		refusal := team.switchNetworkMail(t.Context(), sidecarTeamCredentialOf(api.networkCredential()), trial.on)
		if code := func() string {
			if refusal == nil {
				return ""
			}
			return refusal.Code
		}(); code != trial.code {
			t.Errorf("%s answered %d %s: %q, not %q", route, trial.status, trial.body, code, trial.code)
		}
	}
	// what has no answer may have been done; what was refused was not
	for code, unknown := range map[string]bool{sidecarTeamCodeError: true, sidecarTeamCodeUnavailable: true, sidecarTeamCodeRole: false} {
		if refusal := sidecarMailRefusalOfTeam(code); refusal.unknown != unknown || refusal.code != code {
			t.Errorf("%s: %+v", code, refusal)
		}
	}
}

// Over ur daemon the status says that an Owner or Admin turned mail off, and when mail comes in on a device that was
// just allowed to receive. A daemon that says neither has neither.
func TestNetworkMailTurnedOffOverTheDaemon(t *testing.T) {
	status := ""
	backend := &sidecarMailRemoteBackend{remote: &testMailDraftDaemon{answer: func(method string, params any, reply any) error {
		return json.Unmarshal([]byte(status), reply)
	}}}
	for _, trial := range []struct {
		status    string
		state     string
		turnedOff bool
		serve     int64
	}{
		{status: `{"enabled":false,"network_known":true}`, state: SidecarNetworkMailOff},
		{status: `{"enabled":false,"network_known":true,"turned_off_time_ms":5}`, state: SidecarNetworkMailOff, turnedOff: true},
		{status: `{"enabled":true,"network_known":true,"receiving":true,"serve_time_ms":7000}`, state: SidecarNetworkMailOn, serve: 7000},
		{status: `{"enabled":true,"network_known":true,"turned_off_time_ms":5}`, state: SidecarNetworkMailOn},
	} {
		status = trial.status
		mail, err := backend.networkMail(t.Context())
		if err != nil || mail.state != trial.state || mail.turnedOff != trial.turnedOff {
			t.Errorf("%s: the network's mail %+v, %v", trial.status, mail, err)
		}
		whole, err := backend.status(t.Context())
		if err != nil || whole.TurnedOff != trial.turnedOff || whole.ServeTimeMillis != trial.serve {
			t.Errorf("%s: %+v, %v", trial.status, whole, err)
		}
	}
}

// A device's own enable under that off is refused with a code of its own, by the core and over the daemon.
func TestNetworkMailTurnedOffHasItsOwnCode(t *testing.T) {
	for name, err := range map[string]error{
		"the core":   fmt.Errorf("%w: %w", sidecar.ErrMailTurnedOff, &sidecar.SidecarApiError{Code: "mail_turned_off"}),
		"the daemon": &sidecarControlError{Code: -32000, Message: "mail.enable: " + sidecar.ErrMailTurnedOff.Error()},
	} {
		if refusal := sidecarMailRefusalOf(err).(*sidecarMailRefusal); refusal.code != sidecarMailCodeTurnedOff || refusal.unknown {
			t.Errorf("%s: %+v", name, refusal)
		}
	}
	// the apps read this value
	if sidecarMailCodeTurnedOff != "MAIL_TURNED_OFF" {
		t.Errorf("the code is %s", sidecarMailCodeTurnedOff)
	}
}
