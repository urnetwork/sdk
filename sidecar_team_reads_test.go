//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

// AN-12 uses a real synthetic enrollment and signed config over both SDK backends.
// The two API GETs use in-memory transports only. No request carries a real credential.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const teamTestSettingsBody = `{
	"idp":{"connected":true,"sso_required":true,"more":true,"providers":[
		{"idp_id":"` + teamTestIdpId + `","issuer":"https://idp.example","client_id":"test-app","client_auth":"client_secret","client_secret":"secret-canary"},
		{"idp_id":"` + teamTestOtherKeyId + `","issuer":"https://other.example","client_id":"other-app","client_auth":"private_key_jwt"}]},
	"scim":{"enabled":true,"scim_bearer":"secret-canary","token_sha256":"secret-canary"},
	"domains":[{"domain":"pending.example","verified":false,"txt_name":"challenge.pending.example","txt_value":"dns-proof"},
		{"domain":"verified.example","verified":true,"txt_name":"","txt_value":"","verify_time":"2026-11-30T12:00:00Z"}],
	"more_domains":true,"seats":{"paid":0,"used":7}}`

const teamTestMemberships = `{"networks":[
	{"network_id":"` + credentialTestNetworkId + `","network_name":"Personal","role":"owner","tier":"pro","email":"secret-canary"},
	{"network_id":"` + credentialTestOtherNetworkId + `","network_name":"Work","role":"auditor","tier":"team","member_id":"secret-canary"}],"more":true}`

// Install a deterministic Team reader on the actual SDK owner. Its state reads
// run when the test asks, never concurrently with replacement of the fixture.
func newTeamReadFixture(t *testing.T, owner *Sidecar, api *Api) *SidecarTeam {
	t.Helper()
	owner.stateLock.Lock()
	defer owner.stateLock.Unlock()
	if owner.team != nil {
		t.Fatal("fixture already has a Team")
	}
	team := newTestTeam(t, sidecarTeamCoreOfWithLock(owner))
	team.owner, owner.team = owner, team
	team.SetApi(api)
	return team
}

// Register the production Team method unchanged on a private Unix daemon.
// Its status fixture reports the actual hosted enrollment and generation.
func newTeamReadDaemon(t *testing.T, local *Sidecar) *Sidecar {
	t.Helper()
	method := sidecar.DaemonTeamReadScopeMethod()
	if method.Confirm || !method.Network || method.Name != "team.read.scope" {
		t.Fatal("incorrect read gate")
	}
	return newTestEnrolledDaemon(t, local, method)
}

// An app over a daemon that has local's core and these methods beside its status.
func newTestEnrolledDaemon(t *testing.T, local *Sidecar, methods ...*sidecar.DaemonMethod) *Sidecar {
	t.Helper()
	core := local.Core()
	identity := core.Identity()
	socket := testRemoteSocketPath(t)
	daemon, err := sidecar.NewDaemon(t.Context(), &sidecar.DaemonSettings{
		Instance: "default", StateDirectory: filepath.Join(t.TempDir(), "state"), SocketPath: socket,
		Local: sidecar.DefaultSidecarSettings().LocalSettings, Version: testRemoteDaemonVersion, Log: sidecar.NewNoopLogger(),
		Processes: testSidecarProcesses,
		// a handler that keeps its params fails in every test here
		EndedParamsFill: 0xff,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(daemon.Close)
	if err := daemon.AddSidecar(identity.NetworkId, core); err != nil {
		t.Fatal(err)
	}
	if err := daemon.RegisterMethod(&sidecar.DaemonMethod{Name: sidecarControlMethodStatus,
		Handler: func(context.Context, *sidecar.DaemonCall) (any, error) {
			status := core.Status()
			return map[string]any{"state": status.State, "generation": identity.Generation, "networks": []map[string]any{{
				"network_id": identity.NetworkId, "sidecar_id": identity.SidecarId, "generation": identity.Generation, "state": status.State,
			}}}, nil
		}}); err != nil {
		t.Fatal(err)
	}
	for _, method := range methods {
		if err := daemon.RegisterMethod(method); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = daemon.Run() }()
	t.Cleanup(func() { daemon.Close(); <-done })
	remote, backend, _ := openTestRemoteSidecar(t, socket)
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return remote
}

// Exercise the internal one-request path independently of the public cache.
// A remote owner can attest its head for this request only.
func testTeamReadOnce(t *testing.T, team *SidecarTeam, state *sidecarTeamState) *sidecarTeamRefusal {
	t.Helper()
	read, refusal := team.openTeamRead(team.currentApi(), "")
	if refusal != nil {
		return refusal
	}
	var result teamReadSettings
	if refusal := read.get(t.Context(), true, &result); refusal != nil {
		return refusal
	}
	if !result.project(state) {
		t.Fatal("missing or invalid settings projection")
	}
	return nil
}

// Busy native capture fails closed. Retry only that outcome, as in the existing member reader fixtures.
func testTeamReadResult(t *testing.T, team *SidecarTeam, remote bool) (string, *sidecarTeamState) {
	t.Helper()
	for attempt := range testTeamEnrolledReadAttempts {
		memberships, err := team.Networks()
		var answer sidecarTeamNetworksAnswer
		if err != nil || json.Unmarshal([]byte(memberships), &answer) != nil {
			t.Fatal("invalid networks response")
		}
		team.refresh()
		encoded, err := team.State()
		var state sidecarTeamState
		if err != nil || json.Unmarshal([]byte(encoded), &state) != nil ||
			strings.Contains(encoded+memberships, "secret-canary") || strings.Contains(encoded+memberships, team.currentApi().networkCredential()) {
			t.Fatal("invalid or unsafe Team response")
		}
		var oneReadRefusal *sidecarTeamRefusal
		if remote {
			unavailable := teamTestUnavailable(&state, sidecarTeamPartSettings)
			if state.Seats != nil || state.Scim != nil || state.Idp != nil || strings.Contains(encoded, "dns-proof") ||
				len(state.Unavailable) != 1 || unavailable == nil || unavailable.Code != sidecarTeamCodeUnavailable {
				t.Fatal("the public daemon cache did not refuse unobservable settings")
			}
			oneReadRefusal = testTeamReadOnce(t, team, &state)
			if oneReadRefusal == nil {
				projected, _ := sidecarTeamStateJson(&state)
				if strings.Contains(projected, "secret-canary") || strings.Contains(projected, team.currentApi().networkCredential()) {
					t.Fatal("unsafe one-request projection")
				}
			}
		}
		if answer.Ok && state.Seats != nil {
			if answer.Version != 1 || !answer.More || answer.Networks == nil || len(*answer.Networks) != 2 ||
				(*answer.Networks)[0].Tier != "pro" || (*answer.Networks)[1].Role != "auditor" || !remote && len(state.Unavailable) != 0 {
				t.Fatal("incomplete membership or settings projection")
			}
			return memberships, &state
		}
		reason := answer.Code
		if item := teamTestUnavailable(&state, sidecarTeamPartSettings); answer.Ok && item != nil {
			reason = item.Code
		}
		if answer.Ok && oneReadRefusal != nil {
			reason = oneReadRefusal.Code
		}
		if reason != sidecarTeamCodeSessionChanged && reason != sidecarTeamCodeUnavailable || attempt+1 == testTeamEnrolledReadAttempts {
			t.Fatalf("Team read failed with code %q", reason)
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
	t.Fatal("no verified Team read")
	return "", nil
}

// Successful reads bind the API network token and share the same verified enrollment.
func TestSidecarTeamReadsThroughRegisteredDaemon(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, _ := owner.api(t, ctx, nil)
	api.networkRenewer = nil
	installTestDeviceByJwt(t, api, nil, credentialTestClientJwt(t, owner.wire.networkId.String(), "team-reads"), nil)
	var memberships, settings atomic.Int32
	api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
		if token != jwt {
			t.Error("GET carried a different credential")
			return nil, errors.New("wrong credential")
		}
		switch strings.TrimPrefix(url, teamMemberTestApiUrl) {
		case "/account/networks":
			memberships.Add(1)
			return []byte(teamTestMemberships), nil
		case "/network/team-settings":
			settings.Add(1)
			return []byte(teamTestSettingsBody), nil
		case "/network/usage?count=1":
			return []byte(`{"limits":{"tier":"team"}}`), nil
		case "/network/dns":
			return []byte(`{"custom_domains":[{"domain":"verified.example","acme_challenge_target":"target.example"}]}`), nil
		case "/network/members", "/network/clients", "/network/auth-keys", "/network/oauth-clients", "/network/member-invite-joins":
			return []byte("{}"), nil
		default:
			t.Error("unexpected Team GET")
			return nil, errors.New("unexpected request")
		}
	})
	local := newTeamReadFixture(t, owner.local, api)
	remote := newTeamReadFixture(t, newTeamReadDaemon(t, owner.local), api)
	first, state := testTeamReadResult(t, local, false)
	second, peer := testTeamReadResult(t, remote, true)
	if first != second || settings.Load() < 2 || memberships.Load() < 2 {
		t.Fatal("backends did not issue both reads")
	}
	for _, view := range []*sidecarTeamState{state, peer} {
		if view.Seats.Paid != 0 || view.Seats.Used != 7 || view.Idp == nil || view.Idp.Providers == nil || len(*view.Idp.Providers) != 2 ||
			view.Idp.IdpId == nil || view.Idp.IdpId.String() != teamTestIdpId || !*view.Idp.Connected || !*view.Idp.SsoRequired || !view.Idp.More ||
			view.Scim == nil || !view.Scim.On || !*view.Scim.Enabled || !view.MoreDomains || len(view.Domains) != 2 ||
			view.Domains[0].Verified || view.Domains[0].TxtValue != "dns-proof" || !view.Domains[1].Verified ||
			view.Domains[1].VerifyMillis != teamTestNow.UnixMilli() || view.Domains[1].AcmeChallengeTarget != "target.example" {
			t.Fatal("missing settings or domain evidence")
		}
	}
	api.SetByJwt(jwt)
	for _, team := range []*SidecarTeam{local, remote} {
		if stale, _ := team.State(); strings.Contains(stale, "dns-proof") || strings.Contains(stale, "seats") {
			t.Fatal("a later sign-in recovered privileged settings")
		}
	}
}

// A prior API's action hint stays a legacy hint. It cannot supply the SCIM
// URL in a settings read from the enrolled network's current API.
func TestSidecarTeamReadsDoNotInheritScimUrl(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, _ := owner.api(t, ctx, nil)
	api.networkRenewer = nil
	previous := newApi(ctx, nil, teamMemberTestApiUrl)
	t.Cleanup(previous.Close)
	previous.SetByJwt(teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestOtherMemberId))
	team := newTeamReadFixture(t, owner.local, previous)
	team.learn(func(session *sidecarTeamSession) {
		session.scim = &sidecarTeamScim{On: true, Url: "https://previous.example/scim/v2/" + credentialTestOtherNetworkId}
	})
	team.SetApi(api)
	api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
		if token != jwt {
			t.Error("unexpected previous credential")
		}
		switch strings.TrimPrefix(url, teamMemberTestApiUrl) {
		case "/network/team-settings":
			return []byte(teamTestSettingsBody), nil
		case "/network/usage?count=1":
			return []byte(`{"limits":{"tier":"team"}}`), nil
		default:
			return []byte("{}"), nil
		}
	})
	for attempt := range testTeamEnrolledReadAttempts {
		state := teamTestRead(t, team)
		if state.Seats != nil {
			if state.Scim == nil || !state.Scim.On || state.Scim.Enabled == nil || !*state.Scim.Enabled || state.Scim.Url != "" ||
				state.NetworkId == nil || state.NetworkId.String() != owner.wire.networkId.String() {
				t.Fatal("the selected settings retained an unscoped URL or lost enabled status")
			}
			return
		}
		if attempt+1 == testTeamEnrolledReadAttempts {
			t.Fatal("no current settings after the API switch")
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
}

// A wrong network, missing sign-in, client, API key, guest or invalid member claim must never send.
func TestSidecarTeamReadsRefuseInvalidScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, _, gets := owner.api(t, ctx, nil)
	team := newTeamReadFixture(t, owner.local, api)
	for _, value := range []string{"", "urn_test", credentialTestClientJwt(t, owner.wire.networkId.String(), "client"),
		owner.sign(gojwt.MapClaims{"api_key_id": credentialTestUserId}), owner.sign(gojwt.MapClaims{"guest_mode": true}),
		owner.sign(gojwt.MapClaims{"lag_guest": true}), owner.sign(gojwt.MapClaims{"strict_exp": true}),
		teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId),
		teamTestNetworkJwt(t, owner.wire.networkId.String(), teamTestOtherMemberId)} {
		api.SetByJwt(value)
		answer := teamTestAnswerOf(t)(team.Networks())
		if answer["ok"] != false || answer["networks"] != nil || gets.Load() != 0 {
			t.Fatal("a rejected read sent or returned memberships")
		}
	}
}

// A disabled provider and zero seats are answers. Missing or contradictory fields are not.
func TestSidecarTeamReadsValidateSettings(t *testing.T) {
	body := `{"idp":{"connected":false,"sso_required":false,"providers":[]},"scim":{"enabled":false},"domains":[],"seats":{"paid":0,"used":0}}`
	for _, test := range []struct {
		input string
		valid bool
	}{
		{body, true}, {strings.Replace(body, `"used":0`, `"used":-1`, 1), false},
		{strings.Replace(body, `"paid":0,`, "", 1), false}, {strings.Replace(body, "false", "true", 1), false},
		{strings.Replace(body, `"domains":[]`, `"domains":null`, 1), false},
		{strings.Replace(body, `"enabled":false`, `"enabled":null`, 1), false},
		{teamTestSettingsBody, true},
		{strings.Replace(teamTestSettingsBody, `"verified":false,`, "", 1), false},
		{strings.Replace(teamTestSettingsBody, `"txt_name":"",`, "", 1), false},
		{strings.Replace(teamTestSettingsBody, `"txt_value":"",`, "", 1), false},
		{strings.Replace(teamTestSettingsBody, `"txt_name":""`, `"txt_name":null`, 1), false},
		{strings.Replace(teamTestSettingsBody, `"txt_value":""`, `"txt_value":null`, 1), false},
	} {
		var result teamReadSettings
		state := &sidecarTeamState{}
		if json.Unmarshal([]byte(test.input), &result) != nil || result.project(state) != test.valid || (state.Seats != nil) != test.valid {
			t.Fatal("malformed settings became facts or disabled settings were lost")
		}
	}
}

// The settings say which provider is used, for how many days its sign-ins last,
// and whom a removed one left outside.
func TestSidecarTeamReadsSignInSettings(t *testing.T) {
	body := `{"idp":{"connected":true,"sso_required":true,"access_days":7,"providers":[{"idp_id":"` + teamTestIdpId + `","issuer":"https://idp.example","client_id":"a","client_auth":"client_secret","used":true}]},
		"late_members":[{"member_id":"` + teamTestOtherMemberId + `","email":"kim@team-test.example","role":"member","reauth_deadline":"2026-12-01T10:00:00Z"}],"more_late_members":true,
		"scim":{"enabled":false},"domains":[],"seats":{"paid":0,"used":0}}`
	result, state := teamReadSettings{}, &sidecarTeamState{}
	if err := json.Unmarshal([]byte(body), &result); err != nil || !result.project(state) {
		t.Fatalf("the settings were not read: %v", err)
	}
	facts := sidecarTeamSignInFactsOf(state)
	want := []SidecarTeamLatePerson{{MemberId: teamTestOtherMemberId, Email: "kim@team-test.example", RoleId: SidecarTeamRoleMember, EndMillis: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).UnixMilli()}}
	if facts.accessDays != 7 || !facts.moreLate || !reflect.DeepEqual(facts.late, want) || len(facts.providers) != 1 || !facts.providers[0].Used || !facts.providers[0].CanRenew {
		t.Fatalf("the facts are %+v", facts)
	}
	malformed := teamReadSettings{}
	if json.Unmarshal([]byte(strings.Replace(body, `"reauth_deadline":"2026-12-01T10:00:00Z"`, `"reauth_deadline":null`, 1)), &malformed) != nil || malformed.project(&sidecarTeamState{}) {
		t.Fatal("somebody outside with no date was read")
	}
}

// Test the SDK member and selection checks independently of server responses.
// This daemon fixture controls a signed role change between the two checks.
func TestSidecarTeamReadsGateRolesAndStaleAnswers(t *testing.T) {
	socket := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socket)
	daemon.state, daemon.generation = "online", 1
	var role atomic.Int32
	var moved atomic.Bool
	role.Store(int32(bridge.MemberRole_MEMBER_ROLE_MEMBER))
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	jwt := teamTestNetworkJwt(t, daemon.networkId.String(), teamTestMemberId)
	api.SetByJwt(jwt)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != "team.read.scope" {
			return nil, nil, false
		}
		if request.UrConfirmed || strings.Contains(string(request.line), jwt) {
			t.Error("the scope call acted or carried a credential")
		}
		var params struct {
			Network    string     `json:"network"`
			SidecarId  sidecar.Id `json:"sidecar_id"`
			Generation int64      `json:"generation"`
			MemberId   sidecar.Id `json:"member_id"`
		}
		if json.Unmarshal(request.Params, &params) != nil || params.Network != daemon.networkId.String() ||
			params.SidecarId != daemon.sidecarId || params.Generation != 1 || params.MemberId.String() != teamTestMemberId {
			t.Error("the scope call did not select the enrolled identity")
		}
		letter := "a"
		if moved.Load() {
			letter = "b"
		}
		return teamDaemonReadPin{Role: bridge.MemberRole(role.Load()), Chain: strings.Repeat(letter, 64)}, nil, true
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socket)
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	team := newTeamReadFixture(t, remote, api)
	var settings atomic.Int32
	var refusal atomic.Int32
	// Required names distinguish the empty string from absence or null.
	for _, control := range []struct {
		field string
		ok    bool
	}{
		{"", false}, {`"network_name":null,`, false}, {`"network_name":"",`, true},
	} {
		api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
			if token != jwt || url != teamMemberTestApiUrl+"/account/networks" {
				t.Error("malformed response fixture reached the wrong route")
			}
			return []byte(strings.Replace(teamTestMemberships, `"network_name":"Personal",`, control.field, 1)), nil
		})
		encoded, err := team.Networks()
		var response sidecarTeamNetworksAnswer
		if err != nil || json.Unmarshal([]byte(encoded), &response) != nil || response.Ok != control.ok ||
			!control.ok && (response.Code != sidecarTeamCodeError || response.Networks != nil) ||
			control.ok && !strings.Contains(encoded, `"network_name":""`) {
			t.Fatal("required network name presence was not preserved")
		}
	}
	api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
		if token != jwt {
			t.Error("an unexpected token reached the transport")
		}
		switch strings.TrimPrefix(url, teamMemberTestApiUrl) {
		case "/account/networks":
			return []byte(`{"networks":[]}`), nil
		case "/network/team-settings":
			settings.Add(1)
			if status := refusal.Load(); status != 0 {
				return nil, &connect.HttpStatusError{StatusCode: int(status), Body: []byte(jwt)}
			}
			return []byte(teamTestSettingsBody), nil
		case "/network/usage?count=1":
			return []byte(`{"limits":{"tier":"team"}}`), nil
		default:
			return []byte("{}"), nil
		}
	})
	for _, denied := range []bridge.MemberRole{bridge.MemberRole_MEMBER_ROLE_MEMBER, bridge.MemberRole_MEMBER_ROLE_AUDITOR,
		bridge.MemberRole_MEMBER_ROLE_NETWORK_ADMIN, bridge.MemberRole_MEMBER_ROLE_IT_ADMIN, bridge.MemberRole_MEMBER_ROLE_BILLING_ADMIN} {
		role.Store(int32(denied))
		answer := teamTestAnswerOf(t)(team.Networks())
		if answer["ok"] != true || answer["networks"] == nil {
			t.Fatal("an ordinary member could not read the account list")
		}
		state := teamTestRead(t, team)
		blocked := teamTestUnavailable(state, sidecarTeamPartSettings)
		if blocked == nil || blocked.Code != sidecarTeamCodeRole || state.Seats != nil || settings.Load() != 0 {
			t.Fatal("a nonadmin reached Team settings")
		}
	}
	role.Store(int32(bridge.MemberRole_MEMBER_ROLE_ADMIN))
	if blocked := teamTestUnavailable(teamTestRead(t, team), sidecarTeamPartSettings); blocked == nil ||
		blocked.Code != sidecarTeamCodeUnavailable || settings.Load() != 0 {
		t.Fatal("remote cache fetched settings with no current signed-head check")
	}
	state := team.emptyState()
	if testTeamReadOnce(t, team, state) != nil || state.Seats == nil || settings.Load() != 1 {
		t.Fatal("admin could not read settings for a single request")
	}
	refusal.Store(http.StatusForbidden)
	state = team.emptyState()
	if blocked := testTeamReadOnce(t, team, state); blocked == nil || blocked.Code != sidecarTeamCodeRole ||
		state.Seats != nil || state.Idp != nil || state.Scim != nil || strings.Contains(blocked.Message, jwt) || api.networkCredential() != jwt {
		t.Fatal("the server role refusal leaked settings or ended the sign-in")
	}
	for _, replace := range []func(){
		func() { moved.Store(true) },
		func() { api.SetByJwt(jwt) },
		func() { team.SetApi(nil); team.SetApi(api) },
		func() { api.setHttpGetRaw(nil) },
	} {
		api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			replace()
			return []byte(teamTestMemberships), nil
		})
		answer := teamTestAnswerOf(t)(team.Networks())
		if answer["ok"] != false || answer["code"] != sidecarTeamCodeSessionChanged || answer["networks"] != nil {
			t.Fatal("a stale account response escaped its scope")
		}
	}
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		api.SetByJwt(jwt)
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	if answer := teamTestAnswerOf(t)(team.Networks()); answer["code"] != sidecarTeamCodeSessionChanged || api.networkCredential() != jwt {
		t.Fatal("a superseded rejection ended the new sign-in")
	}
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	if answer := teamTestAnswerOf(t)(team.Networks()); answer["code"] != sidecarTeamCodeSignedOut || api.networkCredential() != "" {
		t.Fatal("a current confirmed rejection did not end its own sign-in")
	}
}

// A listener may call State after the role or signed head has moved, before
// another refresh or lifecycle event. State never makes an HTTP or daemon call.
func TestSidecarTeamReadsRemoteCacheAfterHeadChange(t *testing.T) {
	socket := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socket)
	daemon.state, daemon.generation = "online", 1
	var moved, downgraded atomic.Bool
	var probes, gets, settings atomic.Int32
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != "team.read.scope" {
			return nil, nil, false
		}
		probes.Add(1)
		pin := teamDaemonReadPin{Role: bridge.MemberRole_MEMBER_ROLE_ADMIN, Chain: strings.Repeat("a", 64)}
		if moved.Load() {
			pin.Chain = strings.Repeat("b", 64)
		}
		if downgraded.Load() {
			pin.Role = bridge.MemberRole_MEMBER_ROLE_MEMBER
			pin.Chain = strings.Repeat("c", 64)
		}
		return pin, nil, true
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socket)
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	jwt := teamTestNetworkJwt(t, daemon.networkId.String(), teamTestMemberId)
	api.SetByJwt(jwt)
	api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
		gets.Add(1)
		if token != jwt {
			t.Error("settings used the wrong account")
		}
		switch strings.TrimPrefix(url, teamMemberTestApiUrl) {
		case "/network/team-settings":
			settings.Add(1)
			return []byte(teamTestSettingsBody), nil
		case "/network/usage?count=1":
			return []byte(`{"limits":{"tier":"team"}}`), nil
		default:
			return []byte("{}"), nil
		}
	})
	team := newTeamReadFixture(t, remote, api)
	once := team.emptyState()
	if testTeamReadOnce(t, team, once) != nil || once.Seats == nil || once.Seats.Used != 7 || settings.Load() != 1 {
		t.Fatal("opening scoped request did not succeed")
	}
	listener := &testTeamListener{changed: make(chan struct{}, 1)}
	sub := team.AddListener(listener)
	defer sub.Close()
	team.refresh()
	select {
	case <-listener.changed:
	default:
		t.Fatal("listener did not receive the state change")
	}
	beforeProbes, beforeGets := probes.Load(), gets.Load()
	for _, advance := range []func(){func() { moved.Store(true) }, func() { downgraded.Store(true) }} {
		advance()
		encoded, err := team.State()
		var state sidecarTeamState
		if err != nil || json.Unmarshal([]byte(encoded), &state) != nil || !state.SignedIn || !state.Team ||
			state.Seats != nil || state.Idp != nil || state.Scim != nil || strings.Contains(encoded, "dns-proof") ||
			teamTestUnavailable(&state, sidecarTeamPartSettings) == nil {
			t.Fatal("a remote cached setting survived a signed-head change")
		}
		if probes.Load() != beforeProbes || gets.Load() != beforeGets || settings.Load() != 1 {
			t.Fatal("refresh fetched unpublishable settings or State waited on a route")
		}
	}
	if blocked := teamTestUnavailable(teamTestRead(t, team), sidecarTeamPartSettings); blocked == nil ||
		blocked.Code != sidecarTeamCodeRole || settings.Load() != 1 {
		t.Fatal("next refresh did not enforce the changed role")
	}
}

// The authenticated daemon requires explicit selection and a real, non-agent control call.
func TestSidecarTeamReadDaemonRefusesOtherScopes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	core := owner.local.Core()
	identity := core.Identity()
	method := sidecar.DaemonTeamReadScopeMethod()
	call := func(member, device sidecar.Id, generation int64) *sidecar.DaemonCall {
		params, err := json.Marshal(map[string]any{"network": identity.NetworkId.String(), "sidecar_id": device, "generation": generation, "member_id": member})
		if err != nil {
			t.Fatal(err)
		}
		return &sidecar.DaemonCall{Hello: &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl}, Network: identity.NetworkId.String(), NetworkId: identity.NetworkId, Sidecar: core, Params: params}
	}
	normal := func() *sidecar.DaemonCall { return call(owner.memberId, identity.SidecarId, identity.Generation) }
	hook, agent, implicit, wrong := normal(), normal(), normal(), normal()
	hook.Hello.Mode = sidecar.DaemonModeHook
	agent.Hello.Agent = "synthetic"
	implicit.Network = ""
	wrong.NetworkId = sidecar.NewId()
	for _, invalid := range []*sidecar.DaemonCall{nil, hook, agent, implicit, wrong,
		call(sidecar.NewId(), identity.SidecarId, identity.Generation), call(owner.memberId, sidecar.NewId(), identity.Generation),
		call(owner.memberId, identity.SidecarId, identity.Generation+1)} {
		if value, err := method.Handler(ctx, invalid); value != nil || !errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
			t.Fatal("daemon accepted a different enrollment or control scope")
		}
	}
	owner.local.instance.Lock()
	if value, err := method.Handler(ctx, normal()); value != nil || !errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		t.Fatal("daemon exposed the enrolled member after locking")
	}
}

// A local settings view whose read no longer stands answers the ordinary parts without the settings, and a new Api
// drops the settings at once, before any read: neither falls back to the session's IdP, SCIM or domains, since the
// person may no longer be an Owner or Admin.
func TestSidecarTeamReadsLocalStaleStateKeepsOrdinaryParts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, _ := owner.api(t, ctx, nil)
	api.networkRenewer = nil
	api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
		if token != jwt {
			t.Error("a Team GET carried a different credential")
		}
		switch strings.TrimPrefix(url, teamMemberTestApiUrl) {
		case "/network/team-settings":
			return []byte(teamTestSettingsBody), nil
		case "/network/usage?count=1":
			return []byte(`{"limits":{"tier":"team"}}`), nil
		case "/network/dns":
			return []byte(`{"custom_domains":[{"domain":"verified.example","acme_challenge_target":"target.example"}]}`), nil
		default:
			return []byte("{}"), nil
		}
	})
	team := newTeamReadFixture(t, owner.local, api)
	team.learn(func(session *sidecarTeamSession) {
		session.scim = &sidecarTeamScim{On: true, Url: "https://session.example/scim/v2"}
		session.domains["session.example"] = &sidecarTeamDomain{Domain: "session.example", TxtValue: "session-proof"}
	})
	for attempt := range testTeamEnrolledReadAttempts {
		if state := teamTestRead(t, team); state.Seats != nil {
			if teamTestUnavailable(state, sidecarTeamPartSettings) != nil || state.Scim == nil || state.Scim.Url != "" {
				t.Fatal("a standing settings read was not the state")
			}
			break
		}
		if attempt+1 == testTeamEnrolledReadAttempts {
			t.Fatal("no verified settings read")
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
	stale := func(why string) {
		t.Helper()
		encoded, err := team.State()
		if err != nil {
			t.Fatal(err)
		}
		state := &sidecarTeamState{}
		if err := json.Unmarshal([]byte(encoded), state); err != nil {
			t.Fatal(err)
		}
		unavailable := teamTestUnavailable(state, sidecarTeamPartSettings)
		if !state.SignedIn || !state.Team || state.Tier != "team" || state.NetworkId == nil ||
			state.Seats != nil || state.Idp != nil || state.Scim != nil || state.MoreDomains ||
			unavailable == nil || unavailable.Code != sidecarTeamCodeSessionChanged || len(state.Domains) != 1 ||
			state.Domains[0].Domain != "verified.example" || !state.Domains[0].Verified ||
			state.Domains[0].AcmeChallengeTarget != "target.example" ||
			strings.Contains(encoded, "dns-proof") || strings.Contains(encoded, "session-proof") || strings.Contains(encoded, jwt) {
			t.Fatalf("%s: the state kept settings or lost its ordinary parts: %s", why, encoded)
		}
	}
	// the same bytes signed in again are a new sign-in
	api.SetByJwt(jwt)
	stale("a new sign-in")
	// with no reader running, nothing reads again: a new Api drops the settings by itself
	other := newApi(ctx, nil, teamMemberTestApiUrl)
	t.Cleanup(other.Close)
	team.SetApi(other)
	stale("a new Api")
}

// The daemon methods the sdk calls are the ones sidecar names and ur daemon registers.
func TestSidecarTeamReadMethodsMatchUr(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "sidecar", "cli", "cmd_team_read.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []struct {
		called, named string
		method        *sidecar.DaemonMethod
		constructor   string
	}{
		{sidecarControlMethodTeamReadScope, sidecar.DaemonMethodTeamReadScope, sidecar.DaemonTeamReadScopeMethod(), "sidecar.DaemonTeamReadScopeMethod()"},
		{sidecarControlMethodTeamReadRoles, sidecar.DaemonMethodTeamReadRoles, sidecar.DaemonTeamReadRolesMethod(), "sidecar.DaemonTeamReadRolesMethod()"},
		{sidecarControlMethodTeamReadWait, sidecar.DaemonMethodTeamReadWait, sidecar.DaemonTeamReadWaitMethod(), "sidecar.DaemonTeamReadWaitMethod()"},
	} {
		if method.called != method.named || method.method.Name != method.named {
			t.Fatalf("the sdk calls %q, sidecar names %q and serves %q", method.called, method.named, method.method.Name)
		}
		if !strings.Contains(string(source), "urDaemonMethodExtensions = append(urDaemonMethodExtensions") ||
			!strings.Contains(string(source), method.constructor) {
			t.Fatalf("ur daemon does not register %s", method.named)
		}
	}
	if sidecarTeamReadRoleCount != sidecar.DaemonTeamReadRoleCount {
		t.Fatalf("the sdk asks for %d roles in one call, the daemon answers %d", sidecarTeamReadRoleCount, sidecar.DaemonTeamReadRoleCount)
	}
}
