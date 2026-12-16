//go:build !ios_extension && !js

package sdk

// Member-bound Team calls use their captured sign-in and native request
// bindings even if the configured API switches sessions during the call.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

const teamMemberTestApiUrl = "https://team-test.example"

// A deterministic boundary between capturing the configuration and sending.
type teamMemberTestCore struct {
	testTeamCore
	onNetworkId func()
}

func (self *teamMemberTestCore) networkId() (connect.Id, bool) {
	if self.onNetworkId != nil {
		self.onNetworkId()
	}
	return self.testTeamCore.networkId()
}

// The two public calls with the same identity contract.
type teamMemberTestAction struct {
	method   string
	path     string
	response string
	run      func(team *SidecarTeam, expectedMemberId string) (string, error)
}

// Both member-bound receipts carry the same refusal fields.
type teamMemberTestReceipt struct {
	sidecarTeamRefusal
	Members  []*sidecarTeamMember `json:"members,omitempty"`
	More     bool                 `json:"more,omitempty"`
	InviteId *Id                  `json:"invite_id,omitempty"`
	Invite   string               `json:"invite,omitempty"`
}

// Defines both route calls used throughout the identity tests.
func teamMemberTestActions() []teamMemberTestAction {
	return []teamMemberTestAction{
		{
			method:   http.MethodGet,
			path:     "/network/members?after=" + teamTestOwedMemberId,
			response: `{"members":[{"member_id":"` + teamTestMemberId + `","role":"admin"},{"member_id":"` + teamTestOtherMemberId + `","role":"member"}],"more":true}`,
			run: func(team *SidecarTeam, expectedMemberId string) (string, error) {
				return team.MembersForMember(expectedMemberId, `{"after":"`+teamTestOwedMemberId+`"}`)
			},
		},
		{
			method:   http.MethodPost,
			path:     "/network/member-invite",
			response: `{"invite_id":"` + teamTestInviteId + `","invite_bearer":"ur-invite-testbearer"}`,
			run: func(team *SidecarTeam, expectedMemberId string) (string, error) {
				return team.InviteForMember(expectedMemberId, `{"email":"new@team-test.example"}`)
			},
		},
	}
}

// Decodes the receipt without putting a bearer in failure output.
func (self teamMemberTestAction) call(t *testing.T, team *SidecarTeam, expectedMemberId string) teamMemberTestReceipt {
	t.Helper()
	var result teamMemberTestReceipt
	response, err := self.run(team, expectedMemberId)
	if err != nil || json.Unmarshal([]byte(response), &result) != nil {
		t.Fatalf("%s %s did not return a valid receipt", self.method, self.path)
	}
	return result
}

// Adapts an installed native transport to record both request methods.
func setTeamMemberTestTransport(api *Api, send func(method, requestUrl string, body []byte, byJwt string) ([]byte, error)) {
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, byJwt string) ([]byte, error) {
		return send(http.MethodGet, requestUrl, nil, byJwt)
	})
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		return send(http.MethodPost, requestUrl, body, byJwt)
	})
}

// A member-bound call needs both a known network and the current membership.
func TestSidecarTeamMemberBoundRefusesMismatchedIdentity(t *testing.T) {
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	core := &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}
	team := newTestTeam(t, core)
	team.SetApi(api)
	requestCount := 0
	setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
		requestCount++
		return []byte("{}"), nil
	})

	memberJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	for _, test := range []struct {
		name           string
		byJwt          string
		expectedMember string
		networkKnown   bool
		code           string
	}{
		{name: "other member", byJwt: memberJwt, expectedMember: teamTestOtherMemberId, networkKnown: true, code: sidecarTeamCodeWrongMember},
		{name: "no member", byJwt: teamTestNetworkJwt(t, credentialTestNetworkId, ""), expectedMember: teamTestMemberId, networkKnown: true, code: sidecarTeamCodeWrongMember},
		{name: "other network", byJwt: teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestMemberId), expectedMember: teamTestMemberId, networkKnown: true, code: sidecarTeamCodeWrongNetwork},
		{name: "no network claim", byJwt: teamTestNetworkJwt(t, "", teamTestMemberId), expectedMember: teamTestMemberId, networkKnown: true, code: sidecarTeamCodeWrongNetwork},
		{name: "unknown sidecar network", byJwt: memberJwt, expectedMember: teamTestMemberId, code: sidecarTeamCodeWrongNetwork},
		{name: "client credential only", byJwt: credentialTestClientJwt(t, credentialTestNetworkId, "team-member-test"), expectedMember: teamTestMemberId, networkKnown: true, code: sidecarTeamCodeCredential},
		{name: "missing expected member", byJwt: memberJwt, networkKnown: true, code: sidecarTeamCodeRequest},
	} {
		api.SetByJwt(test.byJwt)
		core.networkKnown = test.networkKnown
		for _, action := range teamMemberTestActions() {
			answer := action.call(t, team, test.expectedMember)
			if answer.Ok || answer.Code != test.code {
				t.Errorf("%s %s: unexpected result for %s", action.method, action.path, test.name)
			}
		}
	}
	if requestCount != 0 {
		t.Fatal("identity mismatch reached a transport")
	}
}

// Replacement in the network identity check cannot change the credential,
// transport, or which member is marked as the caller in a successful page.
func TestSidecarTeamMemberBoundKeepsSessionThroughDispatch(t *testing.T) {
	memberJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	replacementJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestOtherMemberId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "team-member-test")
	for _, action := range teamMemberTestActions() {
		api := newApi(t.Context(), nil, teamMemberTestApiUrl)
		t.Cleanup(api.Close)
		api.SetByJwt(memberJwt)
		installTestDeviceByJwt(t, api, nil, clientJwt, nil)
		requestCount := 0
		setTeamMemberTestTransport(api, func(method, requestUrl string, body []byte, byJwt string) ([]byte, error) {
			requestCount++
			if method != action.method || requestUrl != teamMemberTestApiUrl+action.path || byJwt != memberJwt {
				t.Errorf("%s %s did not use the captured route and member", action.method, action.path)
			}
			if method == http.MethodPost && string(body) != `{"email":"new@team-test.example","role":"member","expire_days":7}` {
				t.Error("the invitation did not send the requested values and defaults")
			}
			return []byte(action.response), nil
		})
		core := &teamMemberTestCore{
			testTeamCore: testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true},
			onNetworkId: func() {
				api.SetByJwt(replacementJwt)
				setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
					t.Error("the bound call used the replacement session's transport")
					return []byte("{}"), nil
				})
			},
		}
		team := newTestTeam(t, core)
		team.SetApi(api)
		answer := action.call(t, team, teamTestMemberId)
		if !answer.Ok || requestCount != 1 {
			t.Fatalf("%s %s did not finish on the captured transport", action.method, action.path)
		}
		if action.method == http.MethodGet {
			if !answer.More || len(answer.Members) != 2 || !answer.Members[0].Me || answer.Members[1].Me {
				t.Fatal("the returned page used the replacement identity")
			}
		} else if answer.InviteId == nil || answer.InviteId.String() != teamTestInviteId || answer.Invite != "ur-invite-testbearer" {
			t.Fatal("the invitation did not return the route's receipt")
		}
	}
}

// A re-login with the same bytes during a request supersedes its rejection.
// A still-current rejection ends the captured credential for either route.
func TestSidecarTeamMemberBoundRejectsOnlyTheCapturedSignIn(t *testing.T) {
	memberJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	for _, action := range teamMemberTestActions() {
		for _, replacement := range []string{"none", "at identity check", "at transport"} {
			api := newApi(t.Context(), nil, teamMemberTestApiUrl)
			t.Cleanup(api.Close)
			api.SetByJwt(memberJwt)
			logoutCount := 0
			api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logoutCount++ }))
			setTeamMemberTestTransport(api, func(_ string, _ string, _ []byte, byJwt string) ([]byte, error) {
				if byJwt != memberJwt {
					t.Error("the request did not carry the captured member's credential")
				}
				if replacement == "at transport" {
					api.SetByJwt(memberJwt)
				}
				return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Body: []byte(memberJwt)}
			})
			core := &teamMemberTestCore{
				testTeamCore: testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true},
			}
			if replacement == "at identity check" {
				core.onNetworkId = func() { api.SetByJwt(memberJwt) }
			}
			team := newTestTeam(t, core)
			team.SetApi(api)
			answer := action.call(t, team, teamTestMemberId)
			wantCode, wantLogoutCount := sidecarTeamCodeSignedOut, 1
			replaced := replacement != "none"
			if replaced {
				wantCode, wantLogoutCount = sidecarTeamCodeSessionChanged, 0
			}
			if answer.Ok || answer.Code != wantCode || api.HasNetworkCredential() != replaced || logoutCount != wantLogoutCount {
				t.Errorf("%s %s: wrong rejection attribution with replacement %s", action.method, action.path, replacement)
			}
		}
	}
}

// Transport error text and server-controlled quota fields stay native. A
// mixed rejection is an error without a logout, even if it contains a 401.
func TestSidecarTeamMemberBoundKeepsCredentialOutOfRefusals(t *testing.T) {
	memberJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	team := newTestTeam(t, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true})
	team.settings.MessageMaxByteCount = 16
	team.SetApi(api)
	logoutCount := 0
	api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logoutCount++ }))
	unavailable := errors.New(memberJwt)
	unauthorized := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Body: []byte(memberJwt)}
	for _, test := range []struct {
		name         string
		err          error
		panics       bool
		code         string
		limitKey     string
		retryAfterMs int64
	}{
		{name: "transport error", err: unavailable, code: sidecarTeamCodeError},
		{name: "transport panic", panics: true, code: sidecarTeamCodeError},
		{name: "mixed 401 and transport error", err: errors.Join(unauthorized, unavailable), code: sidecarTeamCodeError},
		{name: "role refusal", err: &connect.HttpStatusError{StatusCode: http.StatusForbidden, Body: []byte(memberJwt)}, code: sidecarTeamCodeRole},
		{
			name:         "untrusted quota key",
			err:          &connect.HttpStatusError{StatusCode: http.StatusTooManyRequests, Body: []byte(`{"limit_key":"` + memberJwt + `","retry_after_ms":42}`)},
			code:         sidecarTeamCodeRateLimited,
			retryAfterMs: 42,
		},
		{
			name:     "known team quota key",
			err:      &connect.HttpStatusError{StatusCode: http.StatusPaymentRequired, Body: []byte(`{"limit_key":"team","upgrade":true}`)},
			code:     sidecarTeamCodeUpgrade,
			limitKey: "team",
		},
	} {
		for _, action := range teamMemberTestActions() {
			api.SetByJwt(memberJwt)
			setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
				if test.panics {
					panic(memberJwt)
				}
				return nil, test.err
			})
			answerJson, err := action.run(team, teamTestMemberId)
			var answer teamMemberTestReceipt
			if err != nil || strings.Contains(answerJson, memberJwt[:12]) || json.Unmarshal([]byte(answerJson), &answer) != nil {
				t.Errorf("%s %s returned an unsafe refusal for %s", action.method, action.path, test.name)
				continue
			}
			if answer.Ok || answer.Code != test.code || answer.LimitKey != test.limitKey || answer.RetryAfterMs != test.retryAfterMs ||
				api.GetByJwt() != memberJwt || logoutCount != 0 {
				t.Errorf("%s %s returned an incorrect refusal for %s", action.method, action.path, test.name)
			}
		}
	}
}

// Checks decoded JSON so an escaped credential cannot become a public
// member field, invitation bearer, or in-band error.
func TestSidecarTeamMemberBoundKeepsCredentialOutOfRouteReplies(t *testing.T) {
	memberJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	escapedJwt := fmt.Sprintf("\\u%04x%s", memberJwt[0], memberJwt[1:])
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	api.SetByJwt(memberJwt)
	team := newTestTeam(t, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true})
	team.SetApi(api)
	for _, test := range []struct {
		action string
		reply  string
		code   string
	}{
		{
			action: http.MethodGet,
			reply:  `{"members":[{"member_id":"` + teamTestMemberId + `","email":"` + escapedJwt + `","role":"admin"}]}`,
			code:   sidecarTeamCodeError,
		},
		{action: http.MethodPost, reply: `{"invite_bearer":"` + escapedJwt + `"}`, code: sidecarTeamCodeError},
		{action: http.MethodPost, reply: `{"error":{"code":"` + escapedJwt + `","message":"` + escapedJwt + `"}}`, code: sidecarTeamCodeError},
		{action: http.MethodPost, reply: `{"error":{"code":"server_text","message":"untrusted refusal text"}}`, code: sidecarTeamCodeRefused},
	} {
		setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
			return []byte(test.reply), nil
		})
		for _, action := range teamMemberTestActions() {
			if action.method != test.action {
				continue
			}
			answerJson, err := action.run(team, teamTestMemberId)
			var answer teamMemberTestReceipt
			if err != nil || strings.Contains(answerJson, memberJwt[:12]) || json.Unmarshal([]byte(answerJson), &answer) != nil {
				t.Errorf("%s %s returned an unsafe route receipt", action.method, action.path)
				continue
			}
			if answer.Ok || answer.Code != test.code || answer.Invite != "" || len(answer.Members) != 0 || strings.Contains(answer.Message, "untrusted refusal text") {
				t.Errorf("%s %s accepted an unsafe route receipt", action.method, action.path)
			}
		}
	}
}

// Reopening the SDK handle of an enrolled daemon learns its network from
// status. Its explicit pairing field stays empty.
func TestSidecarTeamMemberBoundFollowsReopenedDaemonNetwork(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.networkId = teamTestSidecarId(t, credentialTestNetworkId)
	daemon.set("online", "", 1)
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	core := func() sidecarTeamCore {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return sidecarTeamCoreOfWithLock(remote)
	}()
	team := newTestTeam(t, core)
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	team.SetApi(api)
	requestCount := 0
	actions := teamMemberTestActions()
	setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
		t.Error("the reopened team reached transport before learning its network")
		return []byte("{}"), nil
	})
	for _, action := range actions {
		if answer := action.call(t, team, teamTestMemberId); answer.Ok || answer.Code != sidecarTeamCodeWrongNetwork {
			t.Fatal("the reopened team used an unknown network")
		}
	}
	if err := backend.refresh(t.Context()); err != nil || backend.network() != "" {
		t.Fatal("reopening did not learn the network independently of pairing")
	}
	for _, action := range actions {
		setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
			requestCount++
			return []byte(action.response), nil
		})
		if answer := action.call(t, team, teamTestMemberId); !answer.Ok {
			t.Errorf("%s %s refused the network the reopened daemon follows", action.method, action.path)
		}
	}
	if requestCount != len(actions) {
		t.Fatal("the reopened team did not send both routes")
	}
}
