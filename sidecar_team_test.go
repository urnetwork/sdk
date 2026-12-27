//go:build !ios_extension && !js

package sdk

// The team view controller (sidecar_team.go, sidecar_team_actions.go, sidecar_team_core.go): its state read from each
// team route with the network credential and never the device's client token, a personal network's without the team's
// own routes, refused parts named, the person's role as the verified config signs it, the removals the config still
// owes; refusals before anything is sent (no credential, another network's, a pre-approved key, a malformed request);
// each action reaching its route with its body and answering what the route did, the credentials it answers kept out
// of the state; the invite's fragment never sent; a removal's denial before its MemberRevoke, a member denied already
// still signed and a failed signature owed; the listener told once a read moved; the daemon's member methods.

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const (
	teamTestMemberId      = "00000000-0000-0000-0000-0000000f0001"
	teamTestOtherMemberId = "00000000-0000-0000-0000-0000000f0002"
	teamTestOwedMemberId  = "00000000-0000-0000-0000-0000000f0003"
	teamTestOtherUserId   = "00000000-0000-0000-0000-00000000b002"
	teamTestAuthKeyId     = "00000000-0000-0000-0000-0000000a0001"
	teamTestOtherKeyId    = "00000000-0000-0000-0000-0000000a0002"
	teamTestOauthId       = "00000000-0000-0000-0000-0000000a0003"
	teamTestIdpId         = "00000000-0000-0000-0000-0000000a0004"
	teamTestWebhookId     = "00000000-0000-0000-0000-0000000a0005"
	teamTestChangeId      = "00000000-0000-0000-0000-0000000a0006"
	teamTestInviteId      = "00000000-0000-0000-0000-0000000a0007"
	teamTestTagId         = "0123456789abcdef0123456789abcdef"
	teamTestDomain        = "team-test.example"
	teamTestOtherDomain   = "pending-test.example"
)

var teamTestNow = time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)

// One request the team test server saw.
type teamSeenRequest struct {
	method   string
	path     string
	rawQuery string
	// the bearer, "" for none
	byJwt string
	body  string
}

// A route's answer: its status, 200 for zero, and its body.
type teamTestAnswer struct {
	status int
	body   string
}

// An api server answering each team route from answers, by "METHOD path?query" and else by "METHOD path", 404 for a
// route it holds no answer for, recording every request.
type teamTestServer struct {
	stateLock sync.Mutex
	requests  []teamSeenRequest
	answers   map[string]teamTestAnswer
}

func newTeamTestServer() *teamTestServer {
	return &teamTestServer{answers: map[string]teamTestAnswer{}}
}

func (self *teamTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	self.stateLock.Lock()
	self.requests = append(self.requests, teamSeenRequest{
		method:   r.Method,
		path:     r.URL.Path,
		rawQuery: r.URL.RawQuery,
		byJwt:    strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
		body:     string(body),
	})
	answer, ok := self.answers[r.Method+" "+r.URL.RequestURI()]
	if !ok {
		answer, ok = self.answers[r.Method+" "+r.URL.Path]
	}
	self.stateLock.Unlock()
	if !ok {
		http.Error(w, "no such route", http.StatusNotFound)
		return
	}
	status := answer.status
	if status == 0 {
		status = http.StatusOK
	}
	if status == http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	w.Write([]byte(answer.body))
}

// Sets route's answer.
func (self *teamTestServer) set(route string, status int, body string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers[route] = teamTestAnswer{status: status, body: body}
}

// The requests seen so far.
func (self *teamTestServer) seen() []teamSeenRequest {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.requests)
}

// The requests seen so far, forgotten.
func (self *teamTestServer) take() []teamSeenRequest {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	requests := self.requests
	self.requests = nil
	return requests
}

// The routes of requests, as "METHOD path".
func teamTestRoutes(requests []teamSeenRequest) []string {
	routes := []string{}
	for _, request := range requests {
		routes = append(routes, request.method+" "+request.path)
	}
	slices.Sort(routes)
	return routes
}

// A member device's side the test sets: its network, the roles a verified config signs, a plan, a signature, and
// every call it took.
type testTeamCore struct {
	stateLock    sync.Mutex
	network      connect.Id
	networkKnown bool
	roles        map[sidecar.Id]string
	signedKnown  bool
	plan         *sidecarTeamRevokePlan
	planErr      error
	revocation   *sidecarTeamRevocation
	signErr      error
	calls        []string
	// why this device invites nobody or keeps none; nil for one that does
	inviterErr error
	keepErr    error
	takeErr    error
	askErr     error
	refuseErr  error
	kept       []*testTeamKeptInvite
	forgotten  []sidecar.Id
	joinsTaken [][]*sidecar.SidecarMemberJoin
	joined     *sidecar.SidecarJoinState
	// the server whose requests a signature counts, so a test sees the denial came first
	server             *teamTestServer
	requestsBeforeSign int
}

func (self *testTeamCore) networkId() (connect.Id, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.network, self.networkKnown
}

func (self *testTeamCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.signedKnown {
		return nil, false
	}
	return &testTeamSignedMembers{roles: self.roles}, true
}

func (self *testTeamCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "plan "+memberId.String())
	return self.plan, self.planErr
}

func (self *testTeamCore) signMemberRevoke(ctx context.Context, memberId sidecar.Id, planId string) (*sidecarTeamRevocation, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, strings.TrimSpace("sign "+memberId.String()+" "+planId))
	if self.server != nil {
		self.requestsBeforeSign = len(self.server.seen())
	}
	if self.signErr != nil {
		return nil, self.signErr
	}
	return self.revocation, nil
}

// An invite a test's core kept.
type testTeamKeptInvite struct {
	link     string
	email    string
	role     string
	expireAt time.Time
}

// What a test's device says of itself in a link.
func teamTestInviter() *sidecar.SidecarInviter {
	hash := func(value byte) []byte { return bytes.Repeat([]byte{value}, 32) }
	return &sidecar.SidecarInviter{
		GenesisSha256: hash(0x41), Pin: &bridge.AuthPin{Version: 3, Chain: hash(0x42)}, SidecarId: sidecar.Id{0x43},
		IdentityPublicKey: bytes.Repeat([]byte{0x44}, bridge.SigningPublicKeySize),
	}
}

// An invite's bearer as the server answers one.
func teamTestInviteBearer(t *testing.T, inviteId string, label byte) string {
	t.Helper()
	encoding := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	return "ur-invite-" + encoding.EncodeToString(teamTestSidecarId(t, inviteId).Bytes()) + "-" + encoding.EncodeToString(bytes.Repeat([]byte{label}, 32))
}

func (self *testTeamCore) inviter(ctx context.Context) (*sidecar.SidecarInviter, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return teamTestInviter(), self.inviterErr
}

func (self *testTeamCore) forgetInvite(ctx context.Context, inviteId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.forgotten = append(self.forgotten, inviteId)
	return nil
}

func (self *testTeamCore) refuseWaiting(ctx context.Context, sidecarId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "refuse "+sidecarId.String())
	return self.refuseErr
}

func (self *testTeamCore) keepInvite(ctx context.Context, link string, email string, role string, expireAt time.Time) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.keepErr == nil {
		self.kept = append(self.kept, &testTeamKeptInvite{link: link, email: email, role: role, expireAt: expireAt})
	}
	return self.keepErr
}

func (self *testTeamCore) takeJoins(ctx context.Context, joins []*sidecar.SidecarMemberJoin) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.joinsTaken = append(self.joinsTaken, joins)
	return self.takeErr
}

func (self *testTeamCore) askToJoin(ctx context.Context, link string, memberId sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "ask "+memberId.String())
	return self.askErr
}

func (self *testTeamCore) joinState(ctx context.Context) (*sidecar.SidecarJoinState, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.joined == nil {
		return nil, sidecar.ErrSidecarNoIdentity
	}
	state := *self.joined
	return &state, nil
}

func (self *testTeamCore) taken() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.calls)
}

// The members of a test's verified config.
type testTeamSignedMembers struct {
	roles map[sidecar.Id]string
}

func (self *testTeamSignedMembers) role(memberId sidecar.Id) (string, bool) {
	role, ok := self.roles[memberId]
	return role, ok
}

func (self *testTeamSignedMembers) unsignedRemovals(serverMemberIds []sidecar.Id) []sidecar.Id {
	owed := []sidecar.Id{}
	for memberId := range self.roles {
		if !slices.Contains(serverMemberIds, memberId) {
			owed = append(owed, memberId)
		}
	}
	slices.SortFunc(owed, sidecar.Id.Cmp)
	return owed
}

func teamTestSidecarId(t *testing.T, text string) sidecar.Id {
	t.Helper()
	id, err := sidecar.ParseId(text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func teamTestConnectId(t *testing.T, text string) connect.Id {
	t.Helper()
	id, err := connect.ParseId(text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A person's sign-in token of networkId, a team member's when memberId is set.
func teamTestNetworkJwt(t *testing.T, networkId string, memberId string) string {
	claims := gojwt.MapClaims{
		"network_id":   networkId,
		"user_id":      credentialTestUserId,
		"network_name": "team-test",
	}
	if memberId != "" {
		claims["member_id"] = memberId
	}
	return credentialTestJwt(t, claims)
}

// The settings a test reads with: no interval and no pause between reads.
func teamTestSettings() *sidecarTeamSettings {
	settings := defaultSidecarTeamSettings()
	settings.RefreshInterval = 0
	settings.RefreshMinInterval = 0
	return settings
}

// A team over core with no reader running, closed at the test's end.
func newTestTeam(t *testing.T, core sidecarTeamCore) *SidecarTeam {
	t.Helper()
	team := newSidecarTeamWith(context.Background(), core, nil, teamTestSettings(), time.After, func() time.Time { return teamTestNow })
	t.Cleanup(team.close)
	return team
}

// An Api on server that holds the person's sign-in beside a device's client token, as the apps' does once their
// device starts, and a team over it with core; the sign-in token is answered.
func newTestTeamWithApi(t *testing.T, server *teamTestServer, core sidecarTeamCore, networkJwt string) (*SidecarTeam, *Api, string) {
	t.Helper()
	_, api := newTestApi(t, server)
	api.SetByJwt(networkJwt)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	installTestDeviceByJwt(t, api, nil, clientJwt, nil)
	team := newTestTeam(t, core)
	team.SetApi(api)
	return team, api, clientJwt
}

// The state, read once now and decoded.
func teamTestRead(t *testing.T, team *SidecarTeam) *sidecarTeamState {
	t.Helper()
	team.refresh()
	stateJson, err := team.State()
	if err != nil {
		t.Fatal(err)
	}
	state := &sidecarTeamState{}
	decoder := json.NewDecoder(strings.NewReader(stateJson))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(state); err != nil {
		t.Fatalf("the state does not decode: %v\n%s", err, stateJson)
	}
	return state
}

// What decodes an action's answer, loosely: teamTestAnswerOf(t)(team.Action(request)).
func teamTestAnswerOf(t *testing.T) func(answerJson string, err error) map[string]any {
	return func(answerJson string, err error) map[string]any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		answer := map[string]any{}
		if err := json.Unmarshal([]byte(answerJson), &answer); err != nil {
			t.Fatalf("the answer does not decode: %v\n%s", err, answerJson)
		}
		return answer
	}
}

// The unavailable entry of part, nil for none.
func teamTestUnavailable(state *sidecarTeamState, part string) *sidecarTeamUnavailable {
	for _, unavailable := range state.Unavailable {
		if unavailable.Part == part {
			return unavailable
		}
	}
	return nil
}

// A team network's routes, answered as a team whose person is an Admin.
func teamTestServeTeam(server *teamTestServer) {
	server.set("GET /network/usage", 0, `{"limits":{"tier":"team","limits":{},"enforced":false},"stored_byte_count":0,"storage_over":false,"spent":false,"days":[]}`)
	server.set("GET /network/members", 0, `{"members":[`+
		`{"member_id":"`+teamTestMemberId+`","user_id":"`+credentialTestUserId+`","email":"sam@team-test.example","role":"admin"},`+
		`{"member_id":"`+teamTestOtherMemberId+`","user_id":"`+teamTestOtherUserId+`","email":"priya@team-test.example","role":"member","pending":true,"reauth_deadline":"2026-12-07T12:00:00Z"}]}`)
	server.set("GET /network/clients", 0, `{"clients":[`+
		`{"client_id":"`+credentialTestClientId+`","device_id":"`+credentialTestDeviceId+`","description":"phone","device_name":"sam-phone","device_spec":"ios",`+
		`"create_time":"2026-11-01T00:00:00Z","auth_time":"2026-11-29T00:00:00Z","provide_mode":0,`+
		`"connections":[{"client_id":"`+credentialTestClientId+`","connection_id":"`+teamTestChangeId+`","connect_time":"2026-11-30T00:00:00Z","connection_host":"lb-test","connection_service":"connect","connection_block":"test"}]}]}`)
	server.set("GET /network/auth-keys", 0, `{"auth_keys":[`+
		`{"auth_key_id":"`+teamTestAuthKeyId+`","creator":"`+credentialTestUserId+`","tags":["`+teamTestTagId+`"],"create_time":"2026-11-29T00:00:00Z","expire_time":"2026-12-29T00:00:00Z","uses":1,"max_uses":10,"ephemeral":false,"pre_approved":false},`+
		`{"auth_key_id":"`+teamTestOtherKeyId+`","creator":"`+teamTestOtherUserId+`","tags":[],"create_time":"2026-11-29T00:00:00Z","expire_time":"2026-11-30T00:05:00Z","uses":0,"max_uses":1,"ephemeral":true,"pre_approved":false}]}`)
	server.set("GET /network/oauth-clients", 0, `{"oauth_clients":[{"oauth_client_id":"`+teamTestOauthId+`","client_id":"ur-oauth-test","scopes":["auth_keys"],"creator_member_id":"`+teamTestMemberId+`"}]}`)
	server.set("GET /network/member-invite-joins", 0, `{"unverified_joins":[]}`)
	server.set("GET /network/dns", 0, `{"network_id":"`+credentialTestNetworkId+`","root":"ur.example.","label":"team-test","version":3,`+
		`"record_sets":[],"entry_count":2,"entry_limit":100,`+
		`"custom_domains":[{"domain":"`+teamTestDomain+`","acme_challenge_target":"tokentest.acme.ur.example","dkim_cnames":[{"name":"sel._domainkey.`+teamTestDomain+`","target":"sel._domainkey.team-test.ur.example"}]}]}`)
}

// A team network's state: every part read with the person's sign-in and never the device's client token; the person's
// role and each member's as the verified config signs them, the server's mirror kept where it differs; the removals the
// config still owes; the devices without their connections' hosts; the keys and clients the person made marked.
func TestSidecarTeamStateReadsEachPartWithTheNetworkCredential(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamCore{
		network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true, signedKnown: true,
		roles: map[sidecar.Id]string{
			teamTestSidecarId(t, teamTestMemberId):      "admin",
			teamTestSidecarId(t, teamTestOtherMemberId): "auditor",
			teamTestSidecarId(t, teamTestOwedMemberId):  "member",
		},
	}
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	team, _, clientJwt := newTestTeamWithApi(t, server, core, networkJwt)

	state := teamTestRead(t, team)
	if len(state.Unavailable) != 0 {
		t.Fatalf("parts unavailable: %+v", state.Unavailable[0])
	}
	connect.AssertEqual(t, state.SignedIn, true)
	connect.AssertEqual(t, state.Team, true)
	connect.AssertEqual(t, state.NetworkId.String(), credentialTestNetworkId)
	connect.AssertEqual(t, state.NetworkName, "team-test")
	connect.AssertEqual(t, state.MemberId.String(), teamTestMemberId)
	connect.AssertEqual(t, state.Tier, "team")
	connect.AssertEqual(t, state.Role, "admin")
	connect.AssertEqual(t, state.RoleSigned, true)
	connect.AssertEqual(t, state.ReadMillis, teamTestNow.UnixMilli())

	connect.AssertEqual(t, len(state.Members), 2)
	me, other := state.Members[0], state.Members[1]
	connect.AssertEqual(t, me.Me, true)
	connect.AssertEqual(t, me.Email, "sam@team-test.example")
	connect.AssertEqual(t, me.ServerRole, "")
	connect.AssertEqual(t, other.Me, false)
	connect.AssertEqual(t, other.Role, "auditor")
	connect.AssertEqual(t, other.RoleSigned, true)
	connect.AssertEqual(t, other.ServerRole, "member")
	connect.AssertEqual(t, other.Pending, true)
	connect.AssertEqual(t, other.ReauthDeadlineMillis, time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC).UnixMilli())
	connect.AssertEqual(t, len(state.RemovalsOwed), 1)
	connect.AssertEqual(t, state.RemovalsOwed[0].String(), teamTestOwedMemberId)

	connect.AssertEqual(t, len(state.Devices), 1)
	connect.AssertEqual(t, state.Devices[0].Name, "sam-phone")
	connect.AssertEqual(t, state.Devices[0].Connected, true)
	connect.AssertEqual(t, len(state.AuthKeys), 2)
	connect.AssertEqual(t, state.AuthKeys[0].Mine, true)
	connect.AssertEqual(t, state.AuthKeys[0].Tags, []string{teamTestTagId})
	connect.AssertEqual(t, state.AuthKeys[1].Mine, false)
	connect.AssertEqual(t, state.AuthKeys[1].Ephemeral, true)
	connect.AssertEqual(t, len(state.OauthClients), 1)
	connect.AssertEqual(t, state.OauthClients[0].Mine, true)
	connect.AssertEqual(t, len(state.Domains), 1)
	connect.AssertEqual(t, state.Domains[0].Domain, teamTestDomain)
	connect.AssertEqual(t, state.Domains[0].Verified, true)
	connect.AssertEqual(t, state.Domains[0].AcmeChallengeTarget, "tokentest.acme.ur.example")
	connect.AssertEqual(t, len(state.Domains[0].DkimCnames), 1)
	connect.AssertEqual(t, state.Dns.Label, "team-test")
	connect.AssertEqual(t, state.Dns.EntryLimit, int64(100))

	stateJson, _ := team.State()
	if strings.Contains(stateJson, "lb-test") {
		t.Error("the state names a connection's host")
	}
	requests := server.seen()
	connect.AssertEqual(t, teamTestRoutes(requests), []string{
		"GET /network/auth-keys", "GET /network/clients", "GET /network/dns", "GET /network/member-invite-joins",
		"GET /network/members", "GET /network/oauth-clients", "GET /network/usage",
	})
	for _, request := range requests {
		if request.byJwt != networkJwt {
			t.Errorf("%s %s carried a credential other than the person's sign-in", request.method, request.path)
		}
		if request.byJwt == clientJwt {
			t.Errorf("%s %s carried the device's client token", request.method, request.path)
		}
	}
	for _, request := range requests {
		if request.path == "/network/usage" && request.rawQuery != "count=1" {
			t.Errorf("the usage read asked %q", request.rawQuery)
		}
	}
}

// A personal network: its credential names no membership and its tier is not team, so the team's own routes are not
// asked, and the person has no team role.
func TestSidecarTeamStateOfAPersonalNetworkReadsNoTeamParts(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("GET /network/usage", 0, `{"limits":{"tier":"pro","limits":{},"enforced":false}}`)
	server.set("GET /network/domains", http.StatusNotFound, "Not found.")
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, ""))

	state := teamTestRead(t, team)
	connect.AssertEqual(t, state.Team, false)
	connect.AssertEqual(t, state.MemberId == nil, true)
	connect.AssertEqual(t, state.Tier, "pro")
	connect.AssertEqual(t, state.Role, "")
	connect.AssertEqual(t, len(state.Members), 0)
	connect.AssertEqual(t, len(state.Devices), 1)
	connect.AssertEqual(t, teamTestRoutes(server.seen()), []string{
		"GET /network/auth-keys", "GET /network/clients", "GET /network/dns", "GET /network/domains", "GET /network/usage",
	})
	if len(state.Unavailable) != 0 {
		t.Errorf("a server without the route left %+v unread", state.Unavailable[0])
	}

	// the one thing of a team's page that is the person's: the network's own domains, those the zone names here
	facts := sidecarTeamFactsOf(state)
	if facts.standing.not(sidecarTeamActManageDomains) != "" || facts.standing.not(sidecarTeamActInvite) != SidecarTeamNotTeam {
		t.Errorf("the person of a personal network stands as %+v", facts.standing)
	}
	if domains := facts.domainFacts; !domains.known || domains.whole || len(domains.domains) == 0 {
		t.Errorf("the network's domains are %+v", domains)
	}
	// a passing failure of the plan's read takes the domains from nobody, and a team's sign-in without a membership
	// is no personal network's
	server.set("GET /network/usage", http.StatusServiceUnavailable, "Not now.")
	unread := sidecarTeamFactsOf(teamTestRead(t, team))
	if not := unread.standing.not(sidecarTeamActManageDomains); not != SidecarTeamNotUnread {
		t.Errorf("before the plan is read the domains are %q", not)
	}
	if kept := unread.keeping(facts); kept.standing.not(sidecarTeamActManageDomains) != "" {
		t.Errorf("a failed read left %+v", kept.standing)
	}
	server.set("GET /network/usage", 0, `{"limits":{"tier":"team","limits":{},"enforced":false}}`)
	if not := sidecarTeamFactsOf(teamTestRead(t, team)).standing.not(sidecarTeamActManageDomains); not != SidecarTeamNotTeam {
		t.Errorf("a team's sign-in without a membership: %q", not)
	}
}

// A personal network's domains are every one the server names, those that wait to be proved with their record among
// them, and no word that only the proved ones are shown. A read that fails for a moment keeps them and says so, and one
// that is refused leaves those of the zone.
func TestSidecarTeamReadsEveryDomainOfAPersonalNetwork(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("GET /network/usage", 0, `{"limits":{"tier":"free","limits":{},"enforced":false}}`)
	server.set("GET /network/domains", 0, `{"domains":[`+
		`{"domain":"`+teamTestDomain+`","verified":true,"txt_name":"_urnetwork-challenge.`+teamTestDomain+`","txt_value":"dns-proof-1","verify_time":"2026-11-30T12:00:00Z"},`+
		`{"domain":"waiting.example","verified":false,"txt_name":"_urnetwork-challenge.waiting.example","txt_value":"dns-proof-2"}]}`)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, ""))

	state := teamTestRead(t, team)
	facts := sidecarTeamFactsOf(state)
	domains := facts.domainFacts
	if !domains.known || !domains.whole || domains.more || len(domains.domains) != 2 {
		t.Fatalf("the domains are %+v, with %+v unread", domains, state.Unavailable)
	}
	for _, domain := range domains.domains {
		uses := []string{}
		for _, record := range domain.records {
			uses = append(uses, record.UseId)
		}
		if domain.verified != (domain.domain == teamTestDomain) || !slices.Contains(uses, SidecarTeamRecordOwnership) ||
			slices.Contains(uses, SidecarTeamRecordCertificate) != domain.verified {
			t.Errorf("%s: verified %t, with the records %v", domain.domain, domain.verified, uses)
		}
	}

	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests, 0} {
		// 0: an answer that names no domains
		server.set("GET /network/domains", status, `{}`)
		unread := sidecarTeamFactsOf(teamTestRead(t, team))
		if unread.unread[sidecarTeamViewDomains] == nil || unread.domainFacts.whole {
			t.Errorf("after %d: %+v, unread %+v", status, unread.domainFacts, unread.unread)
		}
		if kept := unread.keeping(facts).domainFacts; !kept.whole || len(kept.domains) != 2 {
			t.Errorf("after %d the page keeps %+v", status, kept)
		}
	}
	server.set("GET /network/domains", http.StatusForbidden, "Only network owners may read this list of their domains.")
	refused := sidecarTeamFactsOf(teamTestRead(t, team))
	kept := refused.keeping(facts).domainFacts
	if refused.unread[sidecarTeamViewDomains] != nil || kept.whole || len(kept.domains) != 1 || kept.domains[0].domain != teamTestDomain {
		t.Errorf("refused: %+v, unread %+v", kept, refused.unread)
	}
}

// A part the server refuses is named with its code, and the rest stand: the role gate's 403, the team tier's 402 with
// its limit key, a 503 and a 401; the person's role still comes from the verified config where the members are
// refused.
func TestSidecarTeamStateNamesRefusedParts(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("GET /network/members", http.StatusForbidden, RolePermissionRefusedMessage)
	server.set("GET /network/oauth-clients", http.StatusPaymentRequired, `{"limit_key":"team","limit":0,"used":0,"retry_after_ms":0,"upgrade":true}`)
	server.set("GET /network/dns", http.StatusServiceUnavailable, "Teams are not available.")
	server.set("GET /network/auth-keys", http.StatusTooManyRequests, `{"limit_key":"api","limit":1,"used":1,"retry_after_ms":2500,"upgrade":false}`)
	core := &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "member"}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	state := teamTestRead(t, team)
	members := teamTestUnavailable(state, sidecarTeamPartMembers)
	if members == nil || members.Code != sidecarTeamCodeRole || members.Message != RolePermissionRefusedMessage {
		t.Errorf("members: %+v", members)
	}
	oauth := teamTestUnavailable(state, sidecarTeamPartOauthClients)
	if oauth == nil || oauth.Code != sidecarTeamCodeUpgrade || oauth.LimitKey != "team" {
		t.Errorf("oauth clients: %+v", oauth)
	}
	if dns := teamTestUnavailable(state, sidecarTeamPartDns); dns == nil || dns.Code != sidecarTeamCodeUnavailable {
		t.Errorf("dns: %+v", dns)
	}
	if keys := teamTestUnavailable(state, sidecarTeamPartAuthKeys); keys == nil || keys.Code != sidecarTeamCodeRateLimited {
		t.Errorf("auth keys: %+v", keys)
	}
	connect.AssertEqual(t, len(state.Devices), 1)
	connect.AssertEqual(t, state.Role, "member")
	connect.AssertEqual(t, state.RoleSigned, true)
	// no zone read: no owed removals are read from a list that was refused, and no domain is claimed verified
	connect.AssertEqual(t, len(state.RemovalsOwed), 0)
	connect.AssertEqual(t, len(state.Domains), 0)

	// a 401 rejects the sign-in, so the read asks nothing more; the next read has no credential to send
	server.set("GET /network/usage", http.StatusUnauthorized, "Unauthorized.")
	server.take()
	state = teamTestRead(t, team)
	if usage := teamTestUnavailable(state, sidecarTeamPartUsage); usage == nil || usage.Code != sidecarTeamCodeSignedOut {
		t.Errorf("usage: %+v", usage)
	}
	connect.AssertEqual(t, teamTestRoutes(server.take()), []string{"GET /network/usage"})
	state = teamTestRead(t, team)
	if network := teamTestUnavailable(state, sidecarTeamPartNetwork); network == nil || network.Code != sidecarTeamCodeCredential {
		t.Errorf("after the rejection: %+v", network)
	}
	connect.AssertEqual(t, len(server.take()), 0)
}

// Without an Api, or with an Api that holds only a device's client token, as an embed backend's device does, the
// state names the credential and nothing is sent; an action answers credential.
func TestSidecarTeamRefusesWithoutANetworkCredential(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	team := newTestTeam(t, &testTeamCore{})
	state := teamTestRead(t, team)
	if network := teamTestUnavailable(state, sidecarTeamPartNetwork); network == nil || network.Code != sidecarTeamCodeCredential {
		t.Errorf("with no api: %+v", network)
	}
	connect.AssertEqual(t, state.SignedIn, false)
	answer := teamTestAnswerOf(t)(team.Invite(`{"email":"priya@team-test.example"}`))
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeCredential)

	_, api := newTestApi(t, server)
	installTestDeviceByJwt(t, api, nil, credentialTestClientJwt(t, credentialTestNetworkId, "embed"), nil)
	team.SetApi(api)
	state = teamTestRead(t, team)
	if network := teamTestUnavailable(state, sidecarTeamPartNetwork); network == nil || network.Code != sidecarTeamCodeCredential {
		t.Errorf("with a client token alone: %+v", network)
	}
	answer = teamTestAnswerOf(t)(team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeCredential)
	if requests := server.seen(); len(requests) != 0 {
		t.Fatalf("sent without the network credential: %+v", requests)
	}
}

// The repair of a Team's sign-in is asked for with the person's own sign-in, and its word stays in the Api: neither the
// answer nor a refusal has it. An answer without one, or of another network, gives none, and it ends with the sign-in.
func TestSidecarTeamKeepsARepairInTheApi(t *testing.T) {
	const word = "synthetic-repair-word"
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}
	_, api := newTestApi(t, server)
	signIn := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	somebodyElse := credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": teamTestOtherMemberId, "network_name": "team-test"})
	api.SetByJwt(signIn)
	team := newTestTeam(t, core)
	team.SetApi(api)
	own, other := credentialTestNetworkId, credentialTestOtherNetworkId
	request := `{"network_id":"` + other + `"}`
	repairOf := func(networkId string, repairs string, word string) string {
		return `{"network_id":"` + networkId + `","network_name":"acme","repair":{"token":"` + word + `","network_id":"` + repairs +
			`","network_name":"acme","expire_time":"2026-12-07T12:00:00Z"}}`
	}

	server.set("POST /auth/network-switch", 0, `{"error":{"code":"team_sso_required","message":"This team signs in only through its IdP.","can_repair":true}}`)
	answer := teamTestAnswerOf(t)(team.SwitchNetwork(request))
	connect.AssertEqual(t, answer["code"], SidecarTeamErrorOwnProvider)
	connect.AssertEqual(t, answer["can_repair"], true)
	for _, body := range []string{
		`{"error":{"message":"Only an Owner whom the team's IdP keeps out can repair it this way."}}`,
		repairOf(own, own, word), repairOf(own, other, word), repairOf(other, own, word), repairOf(other, other, ""), `{"network_id":"` + other + `"}`,
	} {
		server.set("POST /auth/network-switch", 0, body)
		answer = teamTestAnswerOf(t)(team.RepairSignIn(request))
		if answer["ok"] == true || api.GetTeamRepair() != nil {
			t.Fatalf("%s gave %v", body, answer)
		}
	}
	server.set("POST /auth/network-switch", 0, repairOf(other, other, word))
	ask := func() {
		t.Helper()
		answerJson, err := team.RepairSignIn(request)
		if err != nil || strings.Contains(answerJson, word) {
			t.Fatalf("the answer is %s, %v", answerJson, err)
		}
		if repair := api.GetTeamRepair(); repair == nil || repair.NetworkName != "acme" || repair.token != word {
			t.Fatalf("the Api has %v", repair)
		}
	}
	ask()
	requests := server.seen()
	if last := requests[len(requests)-1]; !strings.Contains(last.body, `"repair":true`) || last.byJwt != signIn {
		t.Errorf("asked with %s", last.body)
	}

	// it ends with the sign-in, and comes back with none
	for _, next := range []string{"", somebodyElse} {
		api.SetByJwt(next)
		if api.GetTeamRepair() != nil || api.OpenTeamRepairViewController() != nil {
			t.Fatalf("the repair outlived the sign-in it was asked with")
		}
		api.SetByJwt(signIn)
		if api.GetTeamRepair() != nil {
			t.Fatal("the repair came back")
		}
		ask()
	}
	if api.takeTeamRepair() == nil || api.GetTeamRepair() != nil {
		t.Fatal("the repair is given once")
	}
	if api.setAskedTeamRepair(&TeamRepair{token: word}, somebodyElse) || api.GetTeamRepair() != nil {
		t.Fatal("somebody else's repair was kept")
	}
}

// A sign-in of another network than this Sidecar's is refused before anything is sent, for the state and every action.
func TestSidecarTeamRefusesAnotherNetworksCredential(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}
	_, api := newTestApi(t, server)
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestMemberId))
	team := newTestTeam(t, core)
	team.SetApi(api)

	state := teamTestRead(t, team)
	if network := teamTestUnavailable(state, sidecarTeamPartNetwork); network == nil || network.Code != sidecarTeamCodeWrongNetwork {
		t.Errorf("state: %+v", network)
	}
	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeWrongNetwork)
	answer = teamTestAnswerOf(t)(team.SwitchNetwork(`{"network_id":"` + credentialTestNetworkId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeWrongNetwork)
	if requests := server.seen(); len(requests) != 0 {
		t.Fatalf("sent with another network's credential: %+v", requests)
	}
	connect.AssertEqual(t, len(core.taken()), 0)
}

// Each action reaches its route with its body and the person's sign-in, and answers what the route did.
func TestSidecarTeamActionsReachTheirRoutes(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	switchedJwt := teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestMemberId)
	bearer := teamTestInviteBearer(t, teamTestInviteId, 0x51)
	server.set("POST /network/team-create", 0, `{"network_id":"`+credentialTestNetworkId+`","network_name":"team-test","member_id":"`+credentialTestUserId+`","role":"owner"}`)
	server.set("POST /network/team-checkout", 0, `{"ui_mode":"hosted","checkout_url":"https://checkout.example/session"}`)
	server.set("POST /auth/network-switch", 0, `{"by_jwt":"`+switchedJwt+`","network_id":"`+credentialTestOtherNetworkId+`","network_name":"acme-test","member_id":"`+teamTestMemberId+`","role":"owner"}`)
	server.set("POST /network/member-invite", 0, `{"invite_id":"`+teamTestInviteId+`","invite_bearer":"`+bearer+`","expire_time":"2026-12-07T12:00:00Z"}`)
	server.set("POST /network/auth-keys", 0, `{"auth_key_id":"`+teamTestAuthKeyId+`","auth_key":"ur-authkey-testbearer","expire_time":"2026-12-30T12:00:00Z"}`)
	server.set("POST /network/auth-key-revoke", 0, `{"bundle_still_admits":false}`)
	server.set("POST /network/oauth-clients", 0, `{"oauth_client_id":"`+teamTestOauthId+`","client_id":"ur-oauth-test","client_secret":"ur_sk_testsecret","scopes":["auth_keys"]}`)
	server.set("POST /network/oauth-client-revoke", 0, `{"oauth_client_id":"`+teamTestOauthId+`"}`)
	server.set("POST /network/scim-token", 0, `{"scim_bearer":"ur-scim-testbearer","scim_url":"https://api.example/scim/v2/test/","scim_on":true}`)
	server.set("POST /network/idp-secret", 0, `{"idp":{"connected":true}}`)
	server.set("POST /network/idp-key", 0, `{"idp":{"connected":true}}`)
	server.set("POST /network/idp-key-use", 0, `{"idp":{"connected":true}}`)
	server.set("POST /network/idp-remove", 0, `{"idp":{"connected":false},"late_members":[{"member_id":"`+teamTestOtherMemberId+`"}]}`)
	server.set("POST /network/sso-required", 0, `{"error":{"code":"own_sign_in_first","message":"Sign in through your team's IdP yourself first."}}`)
	server.set("POST /network/member-readmit", 0, `{"member_ids":["`+teamTestOtherMemberId+`"]}`)
	server.set("GET /network/scim-changes", 0, `{"changes":[{"change_id":"`+teamTestChangeId+`","network_id":"`+credentialTestNetworkId+`","member_id":"`+teamTestOtherMemberId+`","kind":"member_revoke","detail":{"email":"priya@team-test.example","role":"member"},"create_time":"2026-11-30T11:00:00Z"}],"more":true}`)
	server.set("GET /network/admin-events", 0, `{"events":[{"seq":7,"event_time":"2026-11-30T11:30:00Z","actor_kind":"user","actor_id":"`+credentialTestUserId+`","action":"member.invite_create","target_kind":"member_invite","target_id":"`+teamTestInviteId+`","result":"ok","prev_sha256":"`+strings.Repeat("0", 64)+`","chain_sha256":"`+strings.Repeat("1", 64)+`"}],"more":false}`)
	server.set("POST /network/audit-webhook", 0, `{"webhook_id":"`+teamTestWebhookId+`","signing_key":"test-signing-key","webhooks":[{"webhook_id":"`+teamTestWebhookId+`","url":"https://siem.example/hook","delivered_seq":7}]}`)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, networkJwt)

	type action struct {
		route string
		// the request's query, or its body
		rawQuery string
		body     string
		run      func() (string, error)
		check    func(answer map[string]any)
	}
	actions := []action{
		{route: "POST /network/team-create", body: `{}`,
			run: func() (string, error) { return team.CreateTeam(`{}`) },
			check: func(answer map[string]any) {
				// this Sidecar's own network, converted, the person its first Owner by its own user id
				connect.AssertEqual(t, answer["network_id"], credentialTestNetworkId)
				connect.AssertEqual(t, answer["member_id"], credentialTestUserId)
				connect.AssertEqual(t, answer["role"], "owner")
				// the route answered no sign-in to keep
				connect.AssertEqual(t, answer["credential_renewed"], false)
			}},
		{route: "POST /network/team-checkout", body: `{"ui_mode":"hosted"}`,
			run: func() (string, error) { return team.Checkout(`{"ui_mode":"hosted"}`) },
			check: func(answer map[string]any) {
				connect.AssertEqual(t, answer["checkout_url"], "https://checkout.example/session")
			}},
		{route: "POST /auth/network-switch", body: `{"network_id":"` + credentialTestOtherNetworkId + `"}`,
			run: func() (string, error) {
				return team.SwitchNetwork(`{"network_id":"` + credentialTestOtherNetworkId + `"}`)
			},
			check: func(answer map[string]any) {
				connect.AssertEqual(t, answer["by_jwt"], switchedJwt)
				connect.AssertEqual(t, answer["network_name"], "acme-test")
			}},
		{route: "GET /network/members", rawQuery: "after=" + teamTestMemberId,
			run: func() (string, error) { return team.Members(`{"after":"` + teamTestMemberId + `"}`) },
			check: func(answer map[string]any) {
				members, _ := answer["members"].([]any)
				connect.AssertEqual(t, len(members), 2)
			}},
		{route: "POST /network/member-invite", body: `{"email":"priya@team-test.example","role":"member","expire_days":7}`,
			run: func() (string, error) { return team.Invite(`{"email":"priya@team-test.example"}`) },
			check: func(answer map[string]any) {
				link, _ := answer["invite"].(string)
				connect.AssertEqual(t, strings.HasPrefix(link, bearer+"#"), true)
				connect.AssertEqual(t, answer["fragment"], true)
				connect.AssertEqual(t, answer["expire_millis"], float64(time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC).UnixMilli()))
			}},
		{route: "POST /network/member-invite", body: `{"email":"lena@team-test.example","role":"it_admin","expire_days":30}`,
			run: func() (string, error) {
				return team.Invite(`{"email":"lena@team-test.example","role":"it_admin","expire_days":30}`)
			},
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["ok"], true) }},
		{route: "POST /network/auth-keys", body: `{"duration_seconds":3600,"max_uses":5,"tags":["` + teamTestTagId + `"],"ephemeral":true}`,
			run: func() (string, error) {
				return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":5,"tags":["` + teamTestTagId + `"],"ephemeral":true}`)
			},
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["auth_key"], "ur-authkey-testbearer") }},
		{route: "POST /network/auth-key-revoke", body: `{"auth_key_id":"` + teamTestAuthKeyId + `"}`,
			run:   func() (string, error) { return team.RevokeAuthKey(`{"auth_key_id":"` + teamTestAuthKeyId + `"}`) },
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["ok"], true) }},
		{route: "POST /network/oauth-clients", body: `{"scopes":["auth_keys"]}`,
			run:   func() (string, error) { return team.CreateOauthClient(`{"scopes":["auth_keys"]}`) },
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["client_secret"], "ur_sk_testsecret") }},
		{route: "POST /network/oauth-client-revoke", body: `{"oauth_client_id":"` + teamTestOauthId + `"}`,
			run: func() (string, error) {
				return team.RevokeOauthClient(`{"oauth_client_id":"` + teamTestOauthId + `"}`)
			},
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["oauth_client_id"], teamTestOauthId) }},
		{route: "POST /network/scim-token", body: `{}`,
			run: func() (string, error) { return team.SetScimToken(`{}`) },
			check: func(answer map[string]any) {
				connect.AssertEqual(t, answer["scim_bearer"], "ur-scim-testbearer")
				connect.AssertEqual(t, answer["scim_on"], true)
			}},
		{route: "POST /network/idp-secret", body: `{"idp_id":"` + teamTestIdpId + `","client_secret":"idp-new-secret"}`,
			run: func() (string, error) {
				return team.SetIdpSecret(`{"idp_id":"` + teamTestIdpId + `","client_secret":"idp-new-secret"}`)
			},
			check: func(answer map[string]any) { connect.AssertEqual(t, len(answer), 1) }},
		{route: "POST /network/idp-key", body: `{"next":true}`,
			run:   func() (string, error) { return team.MakeIdpKey(`{"next":true}`) },
			check: func(answer map[string]any) { connect.AssertEqual(t, len(answer), 1) }},
		{route: "POST /network/idp-key-use", body: `{"key_id":"` + teamTestIdpId + `"}`,
			run:   func() (string, error) { return team.UseIdpKey(`{"key_id":"` + teamTestIdpId + `"}`) },
			check: func(answer map[string]any) { connect.AssertEqual(t, len(answer), 1) }},
		{route: "POST /network/idp-remove", body: `{"idp_id":"` + teamTestIdpId + `"}`,
			run:   func() (string, error) { return team.RemoveIdp(`{"idp_id":"` + teamTestIdpId + `"}`) },
			check: func(answer map[string]any) { connect.AssertEqual(t, len(answer), 1) }},
		{route: "POST /network/member-readmit", body: `{"member_ids":["` + teamTestOtherMemberId + `"]}`,
			run: func() (string, error) {
				return team.ReadmitMembers(`{"member_ids":["` + teamTestOtherMemberId + `"]}`)
			},
			check: func(answer map[string]any) {
				memberIds, _ := answer["member_ids"].([]any)
				connect.AssertEqual(t, len(memberIds), 1)
			}},
		{route: "GET /network/scim-changes", rawQuery: "after=" + teamTestChangeId,
			run: func() (string, error) { return team.ScimChanges(`{"after":"` + teamTestChangeId + `"}`) },
			check: func(answer map[string]any) {
				changes, _ := answer["changes"].([]any)
				connect.AssertEqual(t, len(changes), 1)
				connect.AssertEqual(t, answer["more"], true)
			}},
		{route: "GET /network/admin-events", rawQuery: "after=6&limit=100",
			run: func() (string, error) { return team.AdminEvents(`{"after":6}`) },
			check: func(answer map[string]any) {
				events, _ := answer["events"].([]any)
				connect.AssertEqual(t, len(events), 1)
			}},
		{route: "POST /network/audit-webhook", body: `{}`,
			run: func() (string, error) { return team.AuditWebhooks() },
			check: func(answer map[string]any) {
				webhooks, _ := answer["webhooks"].([]any)
				connect.AssertEqual(t, len(webhooks), 1)
			}},
		{route: "POST /network/audit-webhook", body: `{"url":"https://siem.example/hook"}`,
			run:   func() (string, error) { return team.AddAuditWebhook(`{"url":"https://siem.example/hook"}`) },
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["signing_key"], "test-signing-key") }},
		{route: "POST /network/audit-webhook", body: `{"remove_webhook_id":"` + teamTestWebhookId + `"}`,
			run: func() (string, error) {
				return team.RemoveAuditWebhook(`{"webhook_id":"` + teamTestWebhookId + `"}`)
			},
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["ok"], true) }},
	}
	for _, a := range actions {
		server.take()
		answer := teamTestAnswerOf(t)(a.run())
		if answer["ok"] != true {
			t.Errorf("%s: %+v", a.route, answer)
			continue
		}
		a.check(answer)
		requests := server.take()
		if len(requests) != 1 {
			t.Errorf("%s sent %d requests", a.route, len(requests))
			continue
		}
		request := requests[0]
		connect.AssertEqual(t, request.method+" "+request.path, a.route)
		connect.AssertEqual(t, request.rawQuery, a.rawQuery)
		if strings.HasPrefix(a.route, "POST ") {
			connect.AssertEqual(t, request.body, a.body)
		}
		if request.byJwt != networkJwt {
			t.Errorf("%s did not carry the person's sign-in", a.route)
		}
	}

	// a refusal keeps the code that an app words
	answer := teamTestAnswerOf(t)(team.SetSsoRequired(`{"required":true}`))
	if answer["ok"] == true || answer["code"] != SidecarTeamErrorOwnSignInFirst || server.take()[0].body != `{"required":true}` {
		t.Errorf("a refused requirement answered %+v", answer)
	}
	// and nothing is sent that names nothing
	for _, run := range []func() (string, error){
		func() (string, error) { return team.SetIdpSecret(`{"idp_id":"` + teamTestIdpId + `"}`) },
		func() (string, error) { return team.RemoveIdp(`{}`) },
		func() (string, error) { return team.SetSsoRequired(`{}`) },
		func() (string, error) { return team.ReadmitMembers(`{"member_ids":[]}`) },
	} {
		if answer := teamTestAnswerOf(t)(run()); answer["code"] != sidecarTeamCodeRequest || len(server.take()) != 0 {
			t.Errorf("an empty request answered %+v", answer)
		}
	}
}

// The credentials an action answers once never enter the state.
func TestSidecarTeamStateHoldsNoCredentialAnActionAnswered(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	inviteBearer := teamTestInviteBearer(t, teamTestInviteId, 0x52)
	server.set("POST /network/member-invite", 0, `{"invite_id":"`+teamTestInviteId+`","invite_bearer":"`+inviteBearer+`"}`)
	server.set("POST /network/auth-keys", 0, `{"auth_key_id":"`+teamTestAuthKeyId+`","auth_key":"ur-authkey-statebearer"}`)
	server.set("POST /network/oauth-clients", 0, `{"oauth_client_id":"`+teamTestOauthId+`","client_id":"ur-oauth-state","client_secret":"ur_sk_statesecret"}`)
	server.set("POST /network/scim-token", 0, `{"scim_bearer":"ur-scim-statebearer","scim_url":"https://api.example/scim/v2/state/","scim_on":true}`)
	server.set("POST /network/audit-webhook", 0, `{"webhook_id":"`+teamTestWebhookId+`","signing_key":"state-signing-key","webhooks":[]}`)
	server.set("POST /network/idp", 0, `{"idp_id":"`+teamTestIdpId+`"}`)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	for _, run := range []func() (string, error){
		func() (string, error) { return team.Invite(`{"email":"priya@team-test.example"}`) },
		func() (string, error) { return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1}`) },
		func() (string, error) { return team.CreateOauthClient(`{"scopes":["auth_keys"]}`) },
		func() (string, error) { return team.SetScimToken(`{}`) },
		func() (string, error) { return team.AddAuditWebhook(`{"url":"https://siem.example/hook"}`) },
		func() (string, error) {
			return team.AddIdp(`{"issuer":"https://idp.example","client_id":"team-test","client_auth":"client_secret","client_secret":"idp-state-secret"}`)
		},
	} {
		answer := teamTestAnswerOf(t)(run())
		connect.AssertEqual(t, answer["ok"], true)
	}
	teamTestRead(t, team)
	stateJson, _ := team.State()
	for _, credential := range []string{inviteBearer, "ur-invite-", "statebearer", "statesecret", "state-signing-key", "idp-state-secret"} {
		if strings.Contains(stateJson, credential) {
			t.Errorf("the state holds %s", credential)
		}
	}
	state := teamTestRead(t, team)
	if state.Idp == nil || state.Idp.IdpId.String() != teamTestIdpId || state.Idp.ClientAuth != "client_secret" {
		t.Errorf("the IdP added: %+v", state.Idp)
	}
	if state.Scim == nil || !state.Scim.On || state.Scim.Url != "https://api.example/scim/v2/state/" {
		t.Errorf("SCIM: %+v", state.Scim)
	}
}

// CreateTeam upgrades this Sidecar's own network into a team in place (owner decision 854): the Api keeps the sign-in
// the server re-minted as the Owner's membership in place of the one the call carried, in its LocalState too, so the
// state reads the team at once with no switch, and the answer never carries the token; a re-minted token naming
// another network or user is dropped, and the sign-in stays as it was.
func TestSidecarTeamCreateKeepsTheOwnersSignIn(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, "")
	ownerJwt := teamTestNetworkJwt(t, credentialTestNetworkId, credentialTestUserId)
	clientJwt := credentialTestClientJwt(t, credentialTestNetworkId, "device")
	localState := newRenewalTestLocalState(t, t.TempDir(), networkJwt, clientJwt)
	_, api := newTestApi(t, server)
	installTestDeviceByJwt(t, api, localState, clientJwt, localState.GetInstanceId())
	team := newTestTeam(t, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true})
	team.SetApi(api)
	if state := teamTestRead(t, team); state.MemberId != nil {
		t.Fatalf("a personal network's sign-in reads a member: %+v", state)
	}
	server.set("POST /network/team-create", 0, `{"network_id":"`+credentialTestNetworkId+`","network_name":"team-test","member_id":"`+credentialTestUserId+`","role":"owner","by_jwt":"`+ownerJwt+`"}`)
	server.take()

	answer := teamTestAnswerOf(t)(team.CreateTeam(`{}`))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["credential_renewed"], true)
	connect.AssertEqual(t, answer["network_id"], credentialTestNetworkId)
	connect.AssertEqual(t, answer["member_id"], credentialTestUserId)
	if _, found := answer["by_jwt"]; found {
		t.Fatal("the answer carries the sign-in")
	}
	created := 0
	for _, request := range server.take() {
		if request.method+" "+request.path == "POST /network/team-create" {
			created += 1
			connect.AssertEqual(t, request.byJwt, networkJwt)
			connect.AssertEqual(t, request.body, `{}`)
		}
	}
	connect.AssertEqual(t, created, 1)
	connect.AssertEqual(t, api.networkCredential(), ownerJwt)
	connect.AssertEqual(t, localState.GetByJwt(), ownerJwt)
	connect.AssertEqual(t, localState.GetByClientJwt(), clientJwt)
	connect.AssertEqual(t, api.GetByJwt(), clientJwt)
	state := teamTestRead(t, team)
	if !state.Team || state.MemberId == nil || state.MemberId.String() != credentialTestUserId {
		t.Fatalf("the state after the upgrade: %+v", state)
	}

	// a token of another network, or of another user, is no renewal of this sign-in
	for _, other := range []string{
		teamTestNetworkJwt(t, credentialTestOtherNetworkId, credentialTestUserId),
		credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": teamTestOtherUserId, "member_id": teamTestOtherUserId}),
	} {
		server.set("POST /network/team-create", 0, `{"network_id":"`+credentialTestNetworkId+`","member_id":"`+credentialTestUserId+`","role":"owner","by_jwt":"`+other+`"}`)
		answer = teamTestAnswerOf(t)(team.CreateTeam(`{}`))
		connect.AssertEqual(t, answer["ok"], true)
		connect.AssertEqual(t, answer["credential_renewed"], false)
		connect.AssertEqual(t, api.networkCredential(), ownerJwt)
		connect.AssertEqual(t, localState.GetByJwt(), ownerJwt)
	}
}

// Refusals: a route's own code and message, the role gate's 403, a 401, a malformed request (an error, nothing sent),
// a request missing a field (request, nothing sent), a pre-approved key and a key's malformed tag (nothing sent).
func TestSidecarTeamActionRefusals(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("POST /network/team-create", 0, `{"error":{"code":"not_available","message":"That name is taken."}}`)
	server.set("POST /network/member-invite", 0, `{"error":{"message":"An invite lives 1 to 30 days."}}`)
	server.set("POST /network/oauth-clients", http.StatusForbidden, RolePermissionRefusedMessage)
	server.set("POST /network/scim-token", http.StatusUnauthorized, "Unauthorized.")
	server.set("POST /network/domain-add", http.StatusBadRequest, strings.Repeat("x", 2000))
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()

	answer := teamTestAnswerOf(t)(team.CreateTeam(`{"network_name":"taken-test"}`))
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, answer["code"], "not_available")
	connect.AssertEqual(t, answer["message"], "That name is taken.")
	answer = teamTestAnswerOf(t)(team.Invite(`{"email":"priya@team-test.example","expire_days":90}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRefused)
	connect.AssertEqual(t, answer["message"], "An invite lives 1 to 30 days.")
	answer = teamTestAnswerOf(t)(team.CreateOauthClient(`{"scopes":["all"]}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRole)
	answer = teamTestAnswerOf(t)(team.AddDomain(`{"domain":"` + teamTestDomain + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRequest)
	if message, _ := answer["message"].(string); len(message) != team.settings.MessageMaxByteCount {
		t.Errorf("a long message is %d bytes", len(message))
	}
	// a confirmed 401 rejects the sign-in, as any admin call's does: the next call has no network credential to send
	answer = teamTestAnswerOf(t)(team.SetScimToken(`{"remove":true}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeSignedOut)
	connect.AssertEqual(t, len(server.take()), 5)
	answer = teamTestAnswerOf(t)(team.CreateTeam(`{"network_name":"after-test"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeCredential)
	connect.AssertEqual(t, len(server.take()), 0)

	// nothing is sent for these
	if _, err := team.CreateTeam(`{"network_name":`); err == nil {
		t.Error("a request that does not parse answered")
	}
	if _, err := team.Invite(`{"email":"priya@team-test.example","admin":true}`); err == nil {
		t.Error("a request naming an unknown field answered")
	}
	for _, refused := range []struct {
		code string
		run  func() (string, error)
	}{
		{sidecarTeamCodeRequest, func() (string, error) { return team.Invite(`{"email":"no-at-sign"}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.Invite(`{"email":"priya@team-test.example","role":"superuser"}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.SwitchNetwork(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.RemoveMember(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.PlanRemoveMember(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.RevokeAuthKey(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.CreateOauthClient(`{"scopes":[]}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.RevokeOauthClient(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.AddIdp(`{"issuer":"https://idp.example"}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.AddDomain(`{"domain":" "}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.AddAuditWebhook(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.RemoveAuditWebhook(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.AcceptInvite(`{"invite":"not-an-invite"}`) }},
		{sidecarTeamCodeRequest, func() (string, error) {
			return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1,"tags":["tag:servers"]}`)
		}},
		{sidecarTeamCodeRequest, func() (string, error) {
			return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1,"tags":["0123456789ABCDEF0123456789ABCDEF"]}`)
		}},
		{sidecarTeamCodeNotBuilt, func() (string, error) {
			return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1,"pre_approved":true}`)
		}},
	} {
		answer := teamTestAnswerOf(t)(refused.run())
		if answer["ok"] != false || answer["code"] != refused.code {
			t.Errorf("answered %+v, want code %s", answer, refused.code)
		}
	}
	if requests := server.take(); len(requests) != 0 {
		t.Fatalf("refused requests were sent: %v", teamTestRoutes(requests))
	}
}

// An invite with its link's client-only fragment: only the bearer is sent, and nothing of the fragment, whose join
// secret is erased with it.
func TestSidecarTeamAcceptInviteSendsTheBearerAlone(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-invite-accept", 0, `{"network_id":"`+credentialTestOtherNetworkId+`","member_id":"`+teamTestOtherMemberId+`","invited_role":"admin","waiting_for_seat":true}`)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, ""))

	encoding := base32.StdEncoding.WithPadding(base32.NoPadding)
	inviteId := teamTestSidecarId(t, teamTestInviteId)
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	bearer := "ur-invite-" + strings.ToLower(encoding.EncodeToString(inviteId[:])) + "-" + strings.ToLower(encoding.EncodeToString(secret))
	genesis := make([]byte, 32)
	chain := make([]byte, 32)
	for i := range genesis {
		genesis[i], chain[i] = byte(0x40+i), byte(0xc0+i)
	}
	// the inviter's identity key, a double key's 1,984 bytes, which the fragment names by its hash
	identityKey := make([]byte, bridge.SigningPublicKeySize)
	for i := range identityKey {
		identityKey[i] = byte(0x80 + i)
	}
	fragment, err := sidecar.NewMemberInviteFragment(genesis, &bridge.AuthPin{Version: 3, Chain: chain}, teamTestSidecarId(t, teamTestOtherMemberId), identityKey)
	if err != nil {
		t.Fatal(err)
	}
	invite, err := sidecar.FormatMemberInvite(bearer, fragment)
	if err != nil {
		t.Fatal(err)
	}
	fragmentText := invite[strings.Index(invite, "#")+1:]
	requestJson, err := json.Marshal(map[string]string{"invite": invite})
	if err != nil {
		t.Fatal(err)
	}
	server.take()

	answer := teamTestAnswerOf(t)(team.AcceptInvite(string(requestJson)))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["network_id"], credentialTestOtherNetworkId)
	connect.AssertEqual(t, answer["invited_role"], "admin")
	connect.AssertEqual(t, answer["waiting_for_seat"], true)
	requests := server.take()
	connect.AssertEqual(t, len(requests), 1)
	connect.AssertEqual(t, requests[0].body, `{"invite_bearer":"`+bearer+`"}`)
	if strings.Contains(requests[0].body, "#") || strings.Contains(requests[0].body, fragmentText) {
		t.Error("the fragment rode in the request")
	}
}

// A removal: the server's denial first, then the MemberRevoke on the member device, with what each did.
func TestSidecarTeamRemoveMemberDeniesThenSignsTheMemberRevoke(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"member_id":"`+teamTestOtherMemberId+`","deactivated_client_count":2,"revoked_auth_key_count":1,"deleted_api_key_count":1,"bundle_still_admits":true,"note":"a bundle still admits","signature_owed":true}`)
	core := &testTeamCore{server: server, revocation: &sidecarTeamRevocation{EntryVersion: 42}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `","plan_id":"shown"}`))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["denied"], true)
	connect.AssertEqual(t, answer["deactivated_client_count"], float64(2))
	connect.AssertEqual(t, answer["bundle_still_admits"], true)
	revocation, _ := answer["revocation"].(map[string]any)
	connect.AssertEqual(t, revocation["entry_version"], float64(42))
	connect.AssertEqual(t, core.taken(), []string{"sign " + teamTestOtherMemberId + " shown"})
	connect.AssertEqual(t, core.requestsBeforeSign, 1)
	requests := server.take()
	connect.AssertEqual(t, teamTestRoutes(requests), []string{"POST /network/member-remove"})
	connect.AssertEqual(t, requests[0].body, `{"member_id":"`+teamTestOtherMemberId+`"}`)
}

// A member the server denied already, by an earlier removal or SCIM, still gets its MemberRevoke.
func TestSidecarTeamRemoveMemberDeniedAlreadyStillSigns(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"error":{"message":"`+sidecarTeamNoSuchMemberMessage+`"}}`)
	core := &testTeamCore{revocation: &sidecarTeamRevocation{ProposalId: "ab12"}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOwedMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["denied_already"], true)
	connect.AssertEqual(t, answer["denied"], nil)
	revocation, _ := answer["revocation"].(map[string]any)
	connect.AssertEqual(t, revocation["proposal_id"], "ab12")
	connect.AssertEqual(t, core.taken(), []string{"sign " + teamTestOwedMemberId})
}

// A signature that fails leaves the server's denial standing and the removal owed.
func TestSidecarTeamRemoveMemberOwesTheSignatureWhenSigningFails(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"member_id":"`+teamTestOtherMemberId+`","signature_owed":true}`)
	core := &testTeamCore{signErr: sidecar.ErrSidecarActPresence}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeSignatureOwed)
	connect.AssertEqual(t, answer["message"], sidecar.ErrSidecarActPresence.Error())
	connect.AssertEqual(t, answer["denied"], true)
	connect.AssertEqual(t, answer["revocation"], nil)
}

// A removal the server refuses signs nothing: its own refusal, and the role gate's.
func TestSidecarTeamRemoveMemberRefusedSignsNothing(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"error":{"message":"Only the team's Owners may remove a member of the admin set."}}`)
	core := &testTeamCore{revocation: &sidecarTeamRevocation{EntryVersion: 1}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRefused)
	server.set("POST /network/member-remove", http.StatusForbidden, RolePermissionRefusedMessage)
	answer = teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRole)
	connect.AssertEqual(t, len(core.taken()), 0)
}

// A removal that waits says so with the way to end the access at once, and signs nothing; that end and its return are
// one request each, and need no core.
func TestSidecarTeamRemovalThatWaitsOffersTheEndOfTheAccess(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"error":{"code":"admins_unsigned","message":"sign first","can_suspend":true,"unsigned_member_ids":["`+teamTestOwedMemberId+`"]}}`)
	server.set("POST /network/member-suspend", 0, `{"member_id":"`+teamTestOtherMemberId+`","suspended":true}`)
	server.set("POST /network/member-restore", 0, `{"suspended":false,"error":{"message":"Only the team's Owners."}}`)
	core := &testTeamCore{revocation: &sidecarTeamRevocation{EntryVersion: 1}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, answer["code"], SidecarTeamErrorAdminsUnsigned)
	connect.AssertEqual(t, answer["can_suspend"], true)
	connect.AssertEqual(t, answer["unsigned_member_ids"], []any{teamTestOwedMemberId})
	connect.AssertEqual(t, answer["denied"], nil)

	answer = teamTestAnswerOf(t)(team.SuspendMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["suspended"], true)
	answer = teamTestAnswerOf(t)(team.RestoreMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRefused)
	requests := server.take()
	connect.AssertEqual(t, len(requests), 3)
	for i, path := range []string{"/network/member-remove", "/network/member-suspend", "/network/member-restore"} {
		connect.AssertEqual(t, requests[i].method+" "+requests[i].path, "POST "+path)
	}
	connect.AssertEqual(t, len(core.taken()), 0)
	answer = teamTestAnswerOf(t)(team.SuspendMember(`{}`))
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, len(server.take()), 0)
}

// A suspended person is not one who waits for an admin, and the first page's standing is the state's.
func TestSidecarTeamStateTellsASuspendedMember(t *testing.T) {
	member := &sidecarTeamServerMember{}
	if err := json.Unmarshal([]byte(`{"member_id":"`+teamTestOtherMemberId+`","email":"a@example.invalid","role":"admin","pending":true,"suspended":true,"removal_waits":true}`), member); err != nil {
		t.Fatal(err)
	}
	row := sidecarTeamMemberOf(member, nil, func(sidecar.Id) (string, bool) { return "", false })
	if row == nil || row.Pending || !row.Suspended || !row.RemovalWaits {
		t.Fatalf("the row: %+v", row)
	}
}

// A member that the config holds is removed only by a plan that the person was shown: without one the server isn't
// asked to deny them.
func TestSidecarTeamRemoveMemberNamesThePlanThatWasShown(t *testing.T) {
	server := newTeamTestServer()
	core := &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestOtherMemberId): "member"}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()
	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRequest)
	connect.AssertEqual(t, len(server.take()), 0)
	connect.AssertEqual(t, len(core.taken()), 0)
}

// The plan comes from the member device alone, and nothing is sent.
func TestSidecarTeamPlanRemoveMemberReadsTheVerifiedLog(t *testing.T) {
	server := newTeamTestServer()
	plan := &sidecarTeamRevokePlan{
		MemberId: newId([16]byte(teamTestSidecarId(t, teamTestOtherMemberId))), Role: "admin", AdminSet: true, Signatures: 2,
		DeviceIds: []*Id{}, AgentIds: []*Id{}, ReposRotating: []*Id{},
	}
	core := &testTeamCore{plan: plan}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()

	answer := teamTestAnswerOf(t)(team.PlanRemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], true)
	planned, _ := answer["plan"].(map[string]any)
	connect.AssertEqual(t, planned["role"], "admin")
	connect.AssertEqual(t, planned["admin_set"], true)
	connect.AssertEqual(t, planned["signatures"], float64(2))
	connect.AssertEqual(t, core.taken(), []string{"plan " + teamTestOtherMemberId})
	connect.AssertEqual(t, len(server.take()), 0)

	core.planErr = sidecar.ErrMemberPlanNoState
	answer = teamTestAnswerOf(t)(team.PlanRemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeError)
}

// A switch hands on only a sign-in token of the network asked for.
func TestSidecarTeamSwitchNetworkRefusesAnotherCredential(t *testing.T) {
	server := newTeamTestServer()
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, ""))
	request := `{"network_id":"` + credentialTestOtherNetworkId + `"}`
	for _, byJwt := range []string{
		credentialTestClientJwt(t, credentialTestOtherNetworkId, "switch"),
		teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId),
		"",
	} {
		server.set("POST /auth/network-switch", 0, `{"by_jwt":"`+byJwt+`","network_id":"`+credentialTestOtherNetworkId+`"}`)
		answer := teamTestAnswerOf(t)(team.SwitchNetwork(request))
		connect.AssertEqual(t, answer["ok"], false)
		connect.AssertEqual(t, answer["code"], sidecarTeamCodeError)
		connect.AssertEqual(t, answer["by_jwt"], nil)
	}
	server.set("POST /auth/network-switch", 0, `{"error":{"message":"This team signs in only through its identity provider."}}`)
	answer := teamTestAnswerOf(t)(team.SwitchNetwork(request))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRefused)
}

// The domains: one this session added shows with its TXT record until the zone lists it verified, and a removal takes
// it out.
func TestSidecarTeamDomainsJoinTheSessionAndTheZone(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("POST /network/domain-add", 0, `{"domain":{"domain":"`+teamTestOtherDomain+`","txt_name":"_urnetwork-challenge.`+teamTestOtherDomain+`","txt_value":"ur-verify-test","verified":false}}`)
	server.set("POST /network/domain-verify", 0, `{"domain":{"domain":"`+teamTestOtherDomain+`","txt_name":"_urnetwork-challenge.`+teamTestOtherDomain+`","txt_value":"ur-verify-test","verified":true,"verify_time":"2026-11-30T12:00:00Z"}}`)
	server.set("POST /network/domain-remove", 0, `{"removed":true}`)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.AddDomain(`{"domain":" Pending-Test.Example. "}`))
	connect.AssertEqual(t, answer["ok"], true)
	state := teamTestRead(t, team)
	connect.AssertEqual(t, len(state.Domains), 2)
	pending := state.Domains[0]
	connect.AssertEqual(t, pending.Domain, teamTestOtherDomain)
	connect.AssertEqual(t, pending.Verified, false)
	connect.AssertEqual(t, pending.TxtValue, "ur-verify-test")
	connect.AssertEqual(t, state.Domains[1].Verified, true)

	// verified at the server, but the zone does not list it yet: the zone's word stands
	teamTestAnswerOf(t)(team.VerifyDomain(`{"domain":"` + teamTestOtherDomain + `"}`))
	state = teamTestRead(t, team)
	connect.AssertEqual(t, state.Domains[0].Verified, false)
	connect.AssertEqual(t, state.Domains[0].VerifyMillis, teamTestNow.UnixMilli())
	server.set("GET /network/dns", 0, `{"network_id":"`+credentialTestNetworkId+`","root":"ur.example.","label":"team-test","version":4,"record_sets":[],"entry_count":0,"entry_limit":100,`+
		`"custom_domains":[{"domain":"`+teamTestOtherDomain+`","acme_challenge_target":"othertoken.acme.ur.example"}]}`)
	state = teamTestRead(t, team)
	connect.AssertEqual(t, len(state.Domains), 1)
	connect.AssertEqual(t, state.Domains[0].Verified, true)
	connect.AssertEqual(t, state.Domains[0].TxtName, "_urnetwork-challenge."+teamTestOtherDomain)
	connect.AssertEqual(t, state.Domains[0].AcmeChallengeTarget, "othertoken.acme.ur.example")

	server.set("GET /network/dns", 0, `{"network_id":"`+credentialTestNetworkId+`","root":"ur.example.","label":"team-test","version":5,"record_sets":[],"entry_count":0,"entry_limit":100}`)
	teamTestAnswerOf(t)(team.RemoveDomain(`{"domain":"` + teamTestOtherDomain + `"}`))
	state = teamTestRead(t, team)
	connect.AssertEqual(t, len(state.Domains), 0)
}

// A listener hears a read that moved, once, and not one that read the same team again; the reader reads at each wake
// and at the interval while a listener is held, and stops at close.
func TestSidecarTeamListenerHearsOnlyAChange(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	_, api := newTestApi(t, server)
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	settings := teamTestSettings()
	settings.RefreshInterval = time.Minute
	intervals := make(chan chan time.Time, 8)
	after := func(d time.Duration) <-chan time.Time {
		fire := make(chan time.Time, 1)
		if d == settings.RefreshInterval {
			intervals <- fire
		}
		return fire
	}
	clock := teamTestNow
	var clockLock sync.Mutex
	now := func() time.Time {
		clockLock.Lock()
		defer clockLock.Unlock()
		clock = clock.Add(time.Second)
		return clock
	}
	team := newSidecarTeamWith(context.Background(), &testTeamCore{}, nil, settings, after, now)
	t.Cleanup(team.close)
	team.api = api
	changed := make(chan struct{}, 8)
	sub := team.AddListener(&testTeamListener{changed: changed})
	// the read the listener asked for waits for the interval here, so each interval below is the one the reader holds
	<-team.wake
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		team.run()
	}()

	// the first read: the team, which differs from the empty state
	fire := <-intervals
	fire <- teamTestNow
	<-changed
	// the next read finds the same team and tells nobody
	fire = <-intervals
	server.take()
	fire <- teamTestNow
	fire = <-intervals
	if len(server.take()) == 0 {
		t.Fatal("the interval read nothing")
	}
	select {
	case <-changed:
		t.Fatal("a read of the same team was told")
	default:
	}
	// a change another admin made: the next interval's read tells it
	server.set("GET /network/oauth-clients", 0, `{"oauth_clients":[]}`)
	fire <- teamTestNow
	<-changed
	<-intervals
	// a wake reads at once
	server.take()
	team.Refresh()
	<-intervals
	if len(server.take()) == 0 {
		t.Fatal("a wake read nothing")
	}
	sub.Close()
	team.close()
	<-ran
	select {
	case <-changed:
		t.Fatal("told after close")
	default:
	}
}

// A listener that counts.
type testTeamListener struct {
	changed chan struct{}
}

func (self *testTeamListener) OnTeamChanged() {
	self.changed <- struct{}{}
}

// The Sidecar's team events wake the reader; other events do not.
func TestSidecarTeamEventsWakeTheReader(t *testing.T) {
	team := newTestTeam(t, &testTeamCore{})
	wake := &sidecarTeamEventWake{team: team}
	for _, kind := range []sidecar.SidecarEventKind{sidecar.SidecarEventState, sidecar.SidecarEventKeyChanged, sidecar.SidecarEventMailSend} {
		wake.SidecarEventReceived(&SidecarEvent{Kind: string(kind)})
	}
	wake.SidecarEventReceived(nil)
	select {
	case <-team.wake:
		t.Fatal("an event that is no team's woke the reader")
	default:
	}
	for _, kind := range []sidecar.SidecarEventKind{sidecar.SidecarEventMemberAdded, sidecar.SidecarEventMemberRemoved, sidecar.SidecarEventApprovalPending} {
		wake.SidecarEventReceived(&SidecarEvent{Kind: string(kind)})
		select {
		case <-team.wake:
		default:
			t.Errorf("%s did not wake the reader", kind)
		}
	}
}

// A closed team holds no Api, answers closed, keeps its last state and tells no listener.
func TestSidecarTeamAnswersClosedOnceClosed(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	team, api, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	teamTestRead(t, team)
	before, _ := team.State()
	team.close()
	team.SetApi(api)
	connect.AssertEqual(t, team.currentApi() == nil, true)
	server.take()
	answer := teamTestAnswerOf(t)(team.CreateTeam(`{"network_name":"closed-test"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeClosed)
	answer = teamTestAnswerOf(t)(team.PlanRemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], true)
	team.refresh()
	after, _ := team.State()
	connect.AssertEqual(t, after, before)
	connect.AssertEqual(t, len(server.take()), 0)
	sub := team.AddListener(&testTeamListener{changed: make(chan struct{})})
	sub.Close()
}

// A core over a daemon: it has no signed members, and says whose removal nobody signed.
type testTeamOwedCore struct {
	*testTeamCore
	owed  []sidecar.Id
	err   error
	asked [][]sidecar.Id
}

func (self *testTeamOwedCore) removalsOwed(ctx context.Context, serverMemberIds []sidecar.Id) ([]sidecar.Id, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asked = append(self.asked, serverMemberIds)
	return self.owed, self.err
}

// An app over a daemon says whose removal waits for a signature too, by the server's whole list, and reads the rest of the Team
// where the daemon can't say it.
func TestSidecarTeamAsksTheDaemonForTheRemovalsOwed(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamOwedCore{
		testTeamCore: &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true},
		owed:         []sidecar.Id{teamTestSidecarId(t, teamTestOwedMemberId)},
	}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	state := teamTestRead(t, team)
	connect.AssertEqual(t, len(state.RemovalsOwed), 1)
	connect.AssertEqual(t, state.RemovalsOwed[0].String(), teamTestOwedMemberId)
	listed := []sidecar.Id{teamTestSidecarId(t, teamTestMemberId), teamTestSidecarId(t, teamTestOtherMemberId)}
	func() {
		core.stateLock.Lock()
		defer core.stateLock.Unlock()
		if len(core.asked) == 0 || !slices.Equal(core.asked[0], listed) {
			t.Errorf("the daemon was asked with %v", core.asked)
		}
		core.owed, core.err = nil, errSidecarRemoteNoMethod
	}()
	state = teamTestRead(t, team)
	connect.AssertEqual(t, len(state.RemovalsOwed), 0)
	connect.AssertEqual(t, len(state.Members), 2)
}

// On the remote backend the plan is the daemon's admin.members.plan, unconfirmed, and the MemberRevoke its Confirm
// method admin.members.act, sent confirmed, each naming the member alone.
func TestSidecarTeamRemoteCoreCallsTheDaemonsMemberMethods(t *testing.T) {
	memberId := teamTestSidecarId(t, teamTestOtherMemberId)
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminMemberPlan: map[string]any{
			"member_id": teamTestOtherMemberId, "plan_id": "shown", "role": "member", "signatures": 1,
			"device_ids": []string{credentialTestClientId}, "agent_ids": []string{}, "repos_rotating": []string{credentialTestNetworkId},
		},
		sidecarControlMethodAdminMemberAct: map[string]any{"entry_version": 9},
	}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	if _, ok := core.networkId(); ok {
		t.Error("a paired network that is no id read as one")
	}
	if _, ok := core.signedMembers(); ok {
		t.Error("the remote backend read a verified config")
	}
	plan, err := core.planMemberRevoke(context.Background(), memberId)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, plan.Role, "member")
	connect.AssertEqual(t, len(plan.DeviceIds), 1)
	connect.AssertEqual(t, len(plan.ReposRotating), 1)
	connect.AssertEqual(t, len(plan.AgentIds), 0)
	revocation, err := core.signMemberRevoke(context.Background(), memberId, plan.PlanId)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, revocation.EntryVersion, uint64(9))
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 2)
	connect.AssertEqual(t, calls[0].method, sidecarControlMethodAdminMemberPlan)
	connect.AssertEqual(t, calls[0].confirmed, false)
	connect.AssertEqual(t, calls[1].method, sidecarControlMethodAdminMemberAct)
	connect.AssertEqual(t, calls[1].confirmed, true)
	connect.AssertEqual(t, string(calls[0].params), `{"member_id":"`+teamTestOtherMemberId+`"}`)
	connect.AssertEqual(t, string(calls[1].params), `{"member_id":"`+teamTestOtherMemberId+`","plan_id":"shown"}`)

	// whom the server lists is no removal, whatever the daemon says
	daemon.replies[sidecarControlMethodAdminMemberOwed] = map[string]any{"member_ids": []string{teamTestOwedMemberId, teamTestOtherMemberId}}
	owed, err := core.removalsOwed(context.Background(), []sidecar.Id{memberId})
	if err != nil || !slices.Equal(owed, []sidecar.Id{teamTestSidecarId(t, teamTestOwedMemberId)}) {
		t.Errorf("owed: %v, %v", owed, err)
	}
	calls = daemon.taken()
	connect.AssertEqual(t, len(calls), 1)
	connect.AssertEqual(t, calls[0].confirmed, false)
	connect.AssertEqual(t, string(calls[0].params), `{"member_ids":["`+teamTestOtherMemberId+`"]}`)

	daemon.refusal = &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: "the presence check failed"}
	if _, err := core.signMemberRevoke(context.Background(), memberId, plan.PlanId); err == nil {
		t.Error("a refusal signed")
	}
	if _, err := (&sidecarTeamNoCore{}).signMemberRevoke(context.Background(), memberId, ""); !errors.Is(err, errSidecarTeamNoCore) {
		t.Errorf("a closed Sidecar's core: %v", err)
	}
}

// The daemon's member methods and their params and replies are ur admin members remove's.
func TestSidecarTeamRemoteMemberMethodsMatchUr(t *testing.T) {
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_admin.go"))
	for own, name := range map[string]string{
		sidecarControlMethodAdminMemberPlan: "urMethodAdminMemberPlan",
		sidecarControlMethodAdminMemberAct:  "urMethodAdminMemberAct",
		sidecarControlMethodAdminMemberOwed: "urMethodAdminMemberOwed",
	} {
		if !strings.Contains(cli[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, cli[name])
		}
	}
	for declaration, fields := range map[string][]string{
		"urMemberRevokeParams":    {`json:"member_id"`, `json:"plan_id,omitempty"`},
		"urMemberRevokePlanReply": {`json:"member_id"`, `json:"plan_id"`, `json:"role"`, `json:"admin_set,omitempty"`, `json:"signatures"`, `json:"device_ids"`, `json:"agent_ids"`, `json:"repos_rotating"`},
		"urMemberRemovalsOwed":    {`json:"member_ids"`},
		"urMemberRevokeActReply":  {`json:"entry_version,omitempty"`, `json:"proposal_id,omitempty"`, `json:"pending,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(cli[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
	if !strings.Contains(cli["urAdminNoSuchMember"], strconv.Quote(sidecarTeamNoSuchMemberMessage)) {
		t.Errorf("ur's no-such-member text is not the team's: %s", cli["urAdminNoSuchMember"])
	}
}

// Every exported signature the team adds is one gomobile binds.
func TestSidecarTeamSignaturesAreGomobileSafe(t *testing.T) {
	findings := testComputeSignatureFindings(t, []string{"sidecar_team.go", "sidecar_team_actions.go", "sidecar_team_reads.go"}, map[string]string{
		"Sidecar": "struct", "Sub": "interface", "Api": "struct",
	})
	for _, finding := range findings {
		t.Error(finding)
	}
}

// The account's ByJwt names a team membership and an IdP sign-in where the credential carries them, nothing in a
// personal network's, and refuses a member_id of the wrong type.
func TestByJwtCarriesTheTeamMembership(t *testing.T) {
	team, err := parseLocalByJwt(credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "network_name": "team-test",
		"member_id": teamTestMemberId, "team_sso": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, team.MemberId.String(), teamTestMemberId)
	connect.AssertEqual(t, team.TeamSso, true)
	connect.AssertEqual(t, team.NetworkName, "team-test")

	personal, err := parseLocalByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, ""))
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, personal.MemberId == nil, true)
	connect.AssertEqual(t, personal.TeamSso, false)

	nulled, err := parseLocalByJwt(credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "member_id": nil}))
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, nulled.MemberId == nil, true)
	if _, err := parseLocalByJwt(credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "member_id": 7})); err == nil {
		t.Error("a member_id that is no string parsed")
	}
	if _, err := parseLocalByJwt(credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "team_sso": "yes"})); err == nil {
		t.Error("a team_sso that is no bool parsed")
	}
}

// The settings' defaults are set in one place and each bound is positive.
func TestSidecarTeamSettingsDefaults(t *testing.T) {
	settings := defaultSidecarTeamSettings()
	for name, positive := range map[string]bool{
		"CallTimeout": 0 < settings.CallTimeout, "ReadTimeout": 0 < settings.ReadTimeout,
		"RefreshInterval": 0 < settings.RefreshInterval, "RefreshMinInterval": 0 < settings.RefreshMinInterval,
		"InviteDefaultExpireDays": 0 < settings.InviteDefaultExpireDays, "MessageMaxByteCount": 0 < settings.MessageMaxByteCount,
		"UsageDayCount": 0 < settings.UsageDayCount, "AdminEventPageCount": 0 < settings.AdminEventPageCount,
	} {
		if !positive {
			t.Errorf("%s is not positive", name)
		}
	}
	if defaultSidecarTeamSettings() == settings {
		t.Error("the defaults are one shared value")
	}
}
