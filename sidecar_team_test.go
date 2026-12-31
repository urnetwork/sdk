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
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// An api server answering each team route from answers, by "METHOD path?query" for one query's own answer, else by
// "METHOD path", 404 for a route it holds no answer for, recording every request.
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
	overdueMs    int64
	plan         *sidecarTeamRevokePlan
	planErr      error
	revocation   *sidecarTeamRevocation
	holdErr      error
	fileErr      error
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
	// the config's auth key names, nil for a core that files none, and what filing one answers
	keyNames       map[sidecar.Id]string
	keyNameErr     error
	keyDelegations map[sidecar.Id][]byte
	// why no key can be pre-approved, the bundle's text a pre-approval joins, and its failure
	preApprovalErr error
	bundle         string
	preApproveErr  error
	preApproved    []*sidecar.PreApprovalArgs
	// the Delegations that still admit, the ones ended, and what ending one answers
	delegations []*sidecar.DelegationState
	// where the device stands with the log, nil for a core that answers an error
	admission     *sidecarTeamOwnAdmission
	ended         []string
	endPending    bool
	endApprovalOf error
	// the server whose requests a signature counts, so a test sees the denial came first
	server             *teamTestServer
	requestsBeforeHold int
	requestsBeforeFile int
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

func (self *testTeamCore) socketKeyOverdueSinceMs(ctx context.Context) int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.overdueMs
}

func (self *testTeamCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "plan "+memberId.String())
	return self.plan, self.planErr
}

func (self *testTeamCore) holdMemberRemoval(ctx context.Context, memberId sidecar.Id, planId string, loseInboxes bool) (*sidecarTeamHeldRemoval, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	hold := "hold "
	if loseInboxes {
		hold = "hold losing inboxes "
	}
	self.calls = append(self.calls, strings.TrimSpace(hold+memberId.String()+" "+planId))
	if self.server != nil {
		self.requestsBeforeHold = len(self.server.seen())
	}
	if self.holdErr != nil {
		return nil, self.holdErr
	}
	held := &sidecarTeamHeldRemoval{statement: []byte("remove " + memberId.String())}
	if errors.Is(self.planErr, sidecar.ErrMemberPlanNoMember) {
		return held, nil
	}
	held.file = func(ctx context.Context) (*sidecarTeamRevocation, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, "file "+memberId.String())
		if self.server != nil {
			self.requestsBeforeFile = len(self.server.seen())
		}
		if self.fileErr != nil {
			return nil, self.fileErr
		}
		return self.revocation, nil
	}
	return held, nil
}

func (self *testTeamCore) signMemberAct(ctx context.Context, act string, memberId sidecar.Id, clientIds []sidecar.Id) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	about := memberId.String()
	if len(clientIds) != 0 {
		about = clientIds[0].String()
	}
	self.calls = append(self.calls, act+" "+about)
	if self.holdErr != nil {
		return nil, self.holdErr
	}
	return []byte(act + " " + about), nil
}

// The body of a route that takes a statement of testTeamCore's.
func teamTestSignedBody(act string, memberId string) string {
	return `{"member_id":"` + memberId + `","statement":"` + base64.StdEncoding.EncodeToString([]byte(act+" "+memberId)) + `"}`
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

func (self *testTeamCore) deviceAdmission(ctx context.Context) (*sidecarTeamOwnAdmission, error) {
	if self.admission == nil {
		return nil, errSidecarTeamNoCore
	}
	return self.admission, nil
}

// The policy document is read and saved over the daemon in sidecar_team_policy_test.go, never on this core.
func (self *testTeamCore) policyDocument(ctx context.Context) (*sidecar.AclPolicyDocument, error) {
	return nil, errSidecarTeamNoCore
}

func (self *testTeamCore) planPolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicyPlanAnswer, error) {
	return nil, errSidecarTeamNoCore
}

func (self *testTeamCore) savePolicy(ctx context.Context, request *sidecar.AclPolicyRequest) (*sidecar.AclPolicySaveAnswer, error) {
	return nil, errSidecarTeamNoCore
}

func (self *testTeamCore) authKeyNames(ctx context.Context) map[sidecar.Id]sidecarTeamKeyNamed {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	named := map[sidecar.Id]sidecarTeamKeyNamed{}
	for authKeyId, name := range self.keyNames {
		named[authKeyId] = sidecarTeamKeyNamed{name: name, delegationId: self.keyDelegations[authKeyId]}
	}
	return named
}

func (self *testTeamCore) authKeyNameRefusal(ctx context.Context) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.keyNames == nil {
		return errSidecarTeamAuthKeyNames
	}
	return nil
}

func (self *testTeamCore) nameAuthKey(ctx context.Context, authKeyId sidecar.Id, delegationId []byte, name string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "name "+authKeyId.String()+" "+name)
	if self.keyNameErr != nil {
		return self.keyNameErr
	}
	if self.keyNames[authKeyId] = name; name == "" {
		delete(self.keyNames, authKeyId)
	}
	if len(delegationId) != 0 {
		self.keyDelegations = map[sidecar.Id][]byte{authKeyId: delegationId}
	}
	return nil
}

func (self *testTeamCore) preApprovalRefusal(ctx context.Context, tagIds []sidecar.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.preApprovalErr
}

func (self *testTeamCore) preApproveAuthKey(ctx context.Context, args *sidecar.PreApprovalArgs) (string, []byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.preApproved = append(self.preApproved, args)
	if self.preApproveErr != nil {
		return "", nil, self.preApproveErr
	}
	return args.AuthKey + "#" + self.bundle, teamTestDelegationId(1), nil
}

func (self *testTeamCore) preApprovals(ctx context.Context) []*sidecar.DelegationState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.delegations)
}

func (self *testTeamCore) endPreApproval(ctx context.Context, delegationId []byte) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.endApprovalOf != nil {
		return false, self.endApprovalOf
	}
	self.ended = append(self.ended, hex.EncodeToString(delegationId))
	return self.endPending, nil
}

// A Delegation's 32-byte id of one byte.
func teamTestDelegationId(value byte) []byte {
	return bytes.Repeat([]byte{value}, 32)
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
	connect.AssertEqual(t, state.InviteNotice, "Create a team to add people")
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
	if oauth == nil || oauth.Code != sidecarTeamCodeUpgrade || oauth.LimitKey != "team" || oauth.Message != "This needs the Team plan." {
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

// INST-9: an Owner's or Admin's device answers an invitation with the whole link it made of the bearer, and keeps what
// proves it at the role and the end api gave the invite.
func TestSidecarTeamInviteAnswersThisDevicesLink(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	bearer := teamTestInviteBearer(t, teamTestInviteId, 0x51)
	server.set("POST /network/member-invite", 0, `{"invite_id":"`+teamTestInviteId+`","invite_bearer":"`+bearer+`","expire_time":"2026-12-07T12:00:00Z"}`)
	core := &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.Invite(`{"email":"priya@team-test.example","role":"auditor"}`))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["fragment"], true)
	link, _ := answer["invite"].(string)
	if fragment, whole := strings.CutPrefix(link, bearer+"#"); !whole || fragment == "" {
		t.Error("the invite is not the whole link")
	}
	if len(core.kept) != 1 || core.kept[0].link != link || core.kept[0].role != "auditor" || core.kept[0].email != "priya@team-test.example" ||
		!core.kept[0].expireAt.Equal(time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("the device kept %d invites, or another than it answered", len(core.kept))
	}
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
	server.set("POST /network/member-invite", 0, `{"invite_id":"`+teamTestInviteId+`","invite_bearer":"`+bearer+`","expire_time":"2026-12-07T12:00:00Z","seats_full":true,"approver_roles":["owner","billing_admin"]}`)
	server.set("POST /network/auth-keys", 0, `{"auth_key_id":"`+teamTestAuthKeyId+`","auth_key":"ur-authkey-testbearer","expire_time":"2026-12-30T12:00:00Z"}`)
	server.set("POST /network/auth-key-revoke", 0, `{"bundle_still_admits":false}`)
	server.set("POST /network/oauth-clients", 0, `{"oauth_client_id":"`+teamTestOauthId+`","client_id":"ur-oauth-test","client_secret":"ur_sk_testsecret","scopes":["auth_keys"]}`)
	server.set("POST /network/oauth-client-revoke", 0, `{"oauth_client_id":"`+teamTestOauthId+`"}`)
	server.set("POST /network/scim-token", 0, `{"scim_bearer":"ur-scim-testbearer","scim_url":"https://api.example/scim/v2/test/","scim_on":true}`)
	server.set("POST /network/idp-secret", 0, `{"idp":{"connected":true}}`)
	server.set("POST /network/idp-key", 0, `{"idp":{"connected":true}}`)
	server.set("POST /network/idp-key-use", 0, `{"idp":{"connected":true}}`)
	server.set("POST /network/idp-remove", 0, `{"idp":{"connected":false,"providers":[]},"late_members":[{"member_id":"`+teamTestOtherMemberId+`"}]}`)
	server.set("POST /network/sso-required", 0, `{"idp":{"connected":true,"sso_required":true}}`)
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
				// the team's seats are taken: the person will wait, and who adds one is said
				connect.AssertEqual(t, answer["seats_full"], true)
				connect.AssertEqual(t, answer["approver_roles"], []any{"owner", "billing_admin"})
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
		// a tag with dashes is sent as the same 32 digits
		{route: "POST /network/auth-keys", body: `{"duration_seconds":3600,"max_uses":5,"tags":["` + teamTestTagId + `"],"ephemeral":true}`,
			run: func() (string, error) {
				return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":5,"tags":["` + idTextOf(teamTestTagId) + `"],"ephemeral":true}`)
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
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["removed"], true) }},
		{route: "POST /network/member-readmit", body: `{"member_ids":["` + teamTestOtherMemberId + `"]}`,
			run: func() (string, error) {
				return team.ReadmitMembers(`{"member_ids":["` + teamTestOtherMemberId + `"]}`)
			},
			check: func(answer map[string]any) {
				memberIds, _ := answer["member_ids"].([]any)
				connect.AssertEqual(t, len(memberIds), 1)
			}},
		{route: "POST /network/sso-required", body: `{"required":true}`,
			run:   func() (string, error) { return team.SetSsoRequired(`{"required":true}`) },
			check: func(answer map[string]any) { connect.AssertEqual(t, answer["sso_required"], true) }},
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
	server.set("POST /network/sso-required", 0, `{"error":{"code":"own_sign_in_first","message":"Sign in through your team's IdP yourself first."}}`)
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

// An Owner reads what an IdP's removal would do, names among it, before removing it, and the plan changes nothing. The
// removal answers the same, and the state holds neither the IdP nor its SCIM bearer any more. The server's refusal comes
// in its own words, and a removal whose answer is lost says that the IdP may be gone, never that it stayed.
func TestSidecarTeamPlansAndRemovesAnIdp(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("POST /network/idp", 0, `{"idp_id":"`+teamTestIdpId+`"}`)
	server.set("POST /network/scim-token", 0, `{"scim_bearer":"ur-scim-removebearer","scim_url":"https://api.example/scim/v2/remove/","scim_on":true}`)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	connect.AssertEqual(t, teamTestAnswerOf(t)(team.AddIdp(`{"issuer":"https://idp.example","client_id":"team-test","client_auth":"private_key_jwt"}`))["ok"], true)
	connect.AssertEqual(t, teamTestAnswerOf(t)(team.SetScimToken(`{}`))["ok"], true)

	const route = "POST /network/idp-remove"
	request := `{"idp_id":"` + teamTestIdpId + `"}`
	served := func(removed bool) string {
		idp := `{"connected":false,"sso_required":false,"providers":[]}`
		if !removed {
			idp = `{"connected":true,"sso_required":false,"providers":[{"idp_id":"` + teamTestIdpId + `","issuer":"https://idp.example","client_id":"team-test","client_auth":"private_key_jwt"}]}`
		}
		return `{"idp":` + idp + `,"scim_removed":true,"freed_member_count":2,"lapsed_member_count":1,"more_members":true,"members":[` +
			`{"member_id":"` + teamTestOtherMemberId + `","email":"priya@team-test.example","role":"member","access":"open","reauth_deadline":"2026-12-07T12:00:00Z"},` +
			`{"member_id":"` + teamTestMemberId + `","role":"admin","access":"over","reauth_deadline":"2026-11-07T12:00:00Z"}]}`
	}
	bodies := func() (bodies []string) {
		for _, seen := range server.take() {
			if seen.method+" "+seen.path == route {
				bodies = append(bodies, seen.body)
			}
		}
		return
	}
	check := func(answerJson string, err error, removed bool) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		answer := &sidecarTeamIdpRemoveAnswer{}
		if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
			t.Fatal(err)
		}
		if !answer.Ok || answer.Removed != removed || !answer.ScimRemoved || answer.OpenCount != 2 || answer.BoundedCount != 0 || answer.OverCount != 1 || !answer.MoreMembers ||
			answer.Providers == nil || (len(answer.Providers) == 0) != removed || len(answer.Members) != 2 {
			t.Fatalf("answered %s", answerJson)
		}
		open, over := answer.Members[0], answer.Members[1]
		if open.MemberId.String() != teamTestOtherMemberId || open.Email != "priya@team-test.example" || open.Role != "member" || open.Access != "open" ||
			open.ReauthDeadlineMillis != time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC).UnixMilli() || over.Access != "over" || over.Email != "" {
			t.Fatalf("the members: %s", answerJson)
		}
		// as the page of the sign-in shows it
		shown := sidecarTeamProviderEffectOf(answer).snapshot()
		if shown.OpenCount != 2 || shown.BoundedCount != 0 || shown.OverCount != 1 || !shown.HasMoreOpen || !shown.EndsSync || shown.Open.Len() != 1 ||
			*shown.Open.Get(0) != (SidecarTeamOpenPerson{MemberId: teamTestOtherMemberId, Email: "priya@team-test.example", RoleId: SidecarTeamRoleMember}) {
			t.Fatalf("shown as %+v", shown)
		}
	}
	server.take()

	server.set(route, 0, served(false))
	planJson, err := team.PlanRemoveIdp(request)
	check(planJson, err, false)
	connect.AssertEqual(t, bodies(), []string{`{"idp_id":"` + teamTestIdpId + `","plan":true}`})
	if state := teamTestRead(t, team); state.Idp == nil || state.Scim == nil || !state.Scim.On {
		t.Fatalf("the plan changed the state: %+v %+v", state.Idp, state.Scim)
	}

	for _, lost := range []teamTestAnswer{{status: http.StatusBadGateway, body: "bad gateway"}, {body: `{"idp":`}, {body: `{}`}, {body: served(false)}} {
		server.set(route, lost.status, lost.body)
		answer := teamTestAnswerOf(t)(team.RemoveIdp(request))
		if answer["ok"] != false || answer["code"] != sidecarTeamCodeAmbiguous || !strings.Contains(answer["message"].(string), "may be removed already") {
			t.Errorf("a lost answer %+v answered %+v", lost, answer)
		}
	}
	server.set(route, http.StatusForbidden, "Only the team's Owners may remove its IdPs.")
	if answer := teamTestAnswerOf(t)(team.RemoveIdp(request)); answer["code"] != sidecarTeamCodeRole {
		t.Errorf("an Admin's removal answered %+v", answer)
	}
	server.set(route, 0, `{"error":{"message":"Stop requiring it before you remove it."}}`)
	for _, run := range []func(string) (string, error){team.PlanRemoveIdp, team.RemoveIdp} {
		answer := teamTestAnswerOf(t)(run(request))
		if answer["ok"] != false || answer["code"] != sidecarTeamCodeRefused || answer["removed"] != false ||
			answer["message"] != "Stop requiring it before you remove it." {
			t.Errorf("a refused removal answered %+v", answer)
		}
	}
	if state := teamTestRead(t, team); state.Idp == nil {
		t.Fatal("a refused removal took the IdP out of the state")
	}

	bodies()
	server.set(route, 0, served(true))
	removedJson, err := team.RemoveIdp(request)
	check(removedJson, err, true)
	connect.AssertEqual(t, bodies(), []string{request})
	if state := teamTestRead(t, team); state.Idp != nil || state.Scim == nil || state.Scim.On || state.Scim.Url != "" {
		t.Fatalf("the state after the removal: %+v %+v", state.Idp, state.Scim)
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
		{sidecarTeamCodeRequest, func() (string, error) { return team.PlanRemoveIdp(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.RemoveIdp(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.SetSsoRequired(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.AddDomain(`{"domain":" "}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.AddAuditWebhook(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.RemoveAuditWebhook(`{}`) }},
		{sidecarTeamCodeRequest, func() (string, error) { return team.AcceptInvite(`{"invite":"not-an-invite"}`) }},
		{sidecarTeamCodeRequest, func() (string, error) {
			return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1,"tags":["tag:servers"]}`)
		}},
		{sidecarTeamCodeRequest, func() (string, error) {
			return team.CreateAuthKey(`{"duration_seconds":3600,"max_uses":1,"tags":["01234567-89abcdef-01234567-89abcdef"]}`)
		}},
		{sidecarTeamCodeRequest, func() (string, error) {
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

// QD-1763: a key's name is filed in the network's encrypted config under the id the server answered, and never sent;
// the state names the key from the config, a revoke removes the name, and a name that cannot be filed is refused before
// the key is made, whose secret is shown once.
func TestSidecarTeamAuthKeyNameStaysInTheConfig(t *testing.T) {
	const keyName = "CI runners"
	keyId := teamTestSidecarId(t, teamTestAuthKeyId)
	listed := `{"auth_keys":[{"auth_key_id":"` + teamTestAuthKeyId + `","tags":[],"create_time":"2026-12-01T12:00:00Z","expire_time":"2026-12-30T12:00:00Z","uses":0,"max_uses":1}]}`
	create := func(name string) string {
		return `{"name":"` + name + `","duration_seconds":3600,"max_uses":1}`
	}
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("GET /network/auth-keys", 0, listed)
	server.set("POST /network/auth-keys", 0, `{"auth_key_id":"`+teamTestAuthKeyId+`","auth_key":"ur-authkey-testbearer"}`)
	server.set("POST /network/auth-key-revoke", 0, `{"bundle_still_admits":false}`)
	core := &testTeamCore{keyNames: map[sidecar.Id]string{}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.CreateAuthKey(create(" " + keyName + " ")))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["auth_key"], "ur-authkey-testbearer")
	connect.AssertEqual(t, answer["name_unsaved"], nil)
	connect.AssertEqual(t, core.authKeyNames(t.Context())[keyId].name, keyName)
	sent := 0
	for _, request := range server.take() {
		if request.method+" "+request.path == "POST /network/auth-keys" {
			sent++
			connect.AssertEqual(t, request.body, `{"duration_seconds":3600,"max_uses":1}`)
		}
	}
	connect.AssertEqual(t, sent, 1)
	state := teamTestRead(t, team)
	connect.AssertEqual(t, len(state.AuthKeys), 1)
	connect.AssertEqual(t, state.AuthKeys[0].Name, keyName)
	connect.AssertEqual(t, state.InviteNotice, "")

	connect.AssertEqual(t, teamTestAnswerOf(t)(team.RevokeAuthKey(`{"auth_key_id":"` + teamTestAuthKeyId + `"}`))["ok"], true)
	connect.AssertEqual(t, len(core.authKeyNames(t.Context())), 0)
	connect.AssertEqual(t, teamTestRead(t, team).AuthKeys[0].Name, "")

	// the key stands where filing its name failed, and the answer says so beside the secret
	core.stateLock.Lock()
	core.keyNameErr = errors.New("the config did not take it")
	core.stateLock.Unlock()
	answer = teamTestAnswerOf(t)(team.CreateAuthKey(create(keyName)))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["auth_key"], "ur-authkey-testbearer")
	connect.AssertEqual(t, answer["name_unsaved"], "the config did not take it")

	// refused with nothing sent: a name no config takes, and any name over a backend that files none
	server.take()
	unnamed, _, _ := newTestTeamWithApi(t, server, &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()
	for _, refused := range []struct {
		team *SidecarTeam
		name string
		code string
	}{
		{team: team, name: strings.Repeat("n", 65), code: sidecarTeamCodeRequest},
		{team: team, name: `two\nlines`, code: sidecarTeamCodeRequest},
		{team: unnamed, name: keyName, code: sidecarTeamCodeNotBuilt},
	} {
		answer := teamTestAnswerOf(t)(refused.team.CreateAuthKey(create(refused.name)))
		if answer["ok"] != false || answer["code"] != refused.code || answer["auth_key"] != nil {
			t.Errorf("naming a key %q answered %v, not %s", refused.name, answer, refused.code)
		}
	}
	for _, request := range server.take() {
		if request.method == "POST" {
			t.Errorf("a refused name sent %s %s", request.method, request.path)
		}
	}
}

// §7.8, D-TEAM-22: a pre-approved key is the server's with the bundle this device signs, of exactly the key's tags, uses
// and expiry; the server is sent the request alone and nothing of the bundle. A device that could not sign it makes no
// key, one over ur daemon answers not_built, and a key whose Delegation then fails is revoked and not given.
func TestSidecarTeamPreApprovedKeyCarriesItsBundle(t *testing.T) {
	const bundle = "c3ludGhldGljLWJ1bmRsZQ"
	const create = `{"duration_seconds":3600,"max_uses":2,"tags":["` + teamTestTagId + `"],"ephemeral":true,"pre_approved":true}`
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("POST /network/auth-keys", 0, `{"auth_key_id":"`+teamTestAuthKeyId+`","auth_key":"ur-authkey-testbearer","expire_time":"2026-12-30T12:00:00Z"}`)
	server.set("POST /network/auth-key-revoke", 0, `{"bundle_still_admits":true}`)
	posts := func() []string {
		sent := []string{}
		for _, request := range server.take() {
			if request.method == "POST" {
				sent = append(sent, request.path+" "+request.body)
			}
		}
		return sent
	}
	core := &testTeamCore{bundle: bundle}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()

	team.settings.PreApproval = &sidecar.PreApprovalSettings{LandTimeout: 7 * time.Second, DeliverTimeout: 5 * time.Second, SignAttemptCount: 2}
	answer := teamTestAnswerOf(t)(team.CreateAuthKey(create))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["auth_key"], "ur-authkey-testbearer#"+bundle)
	connect.AssertEqual(t, answer["delegation_id"], hex.EncodeToString(teamTestDelegationId(1)))
	connect.AssertEqual(t, posts(), []string{"/network/auth-keys " + create})
	connect.AssertEqual(t, len(core.preApproved), 1)
	args := core.preApproved[0]
	if args.AuthKey != "ur-authkey-testbearer" || args.MaxUses != 2 || !args.NotAfter.Equal(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)) ||
		len(args.TagIds) != 1 || hex.EncodeToString(args.TagIds[0].Bytes()) != teamTestTagId {
		t.Errorf("the Delegation was asked for %+v", args)
	}
	if args.Settings != team.settings.PreApproval {
		t.Errorf("the pre-approval runs under %+v, not the team's settings", args.Settings)
	}

	// signed by nobody: the key the server made is ended, and the answer holds none of it
	core.preApproveErr = sidecar.ErrPreApprovalUnavailable
	answer = teamTestAnswerOf(t)(team.CreateAuthKey(create))
	if answer["ok"] != false || answer["code"] != sidecarTeamCodeError || answer["auth_key"] != nil || answer["auth_key_id"] != nil {
		t.Errorf("a Delegation that failed answered %v", answer)
	}
	connect.AssertEqual(t, posts(), []string{"/network/auth-keys " + create, `/network/auth-key-revoke {"auth_key_id":"` + teamTestAuthKeyId + `"}`})

	// the person didn't unlock this device for it: the same, and the answer says why by its id
	for _, refused := range []*sidecarTeamError{
		{code: sidecarTeamViewNotUnlocked}, {code: SidecarUnlockNoDisplay}, {code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNoPasscode},
	} {
		core.preApproveErr = refused
		answer := teamTestAnswerOf(t)(team.CreateAuthKey(create))
		if presenceId, _ := answer["presence_id"].(string); answer["ok"] != false || answer["code"] != refused.code || presenceId != refused.presenceId || answer["auth_key"] != nil {
			t.Errorf("%s answered %v", refused.code, answer)
		}
		connect.AssertEqual(t, len(posts()), 2)
	}

	// nothing is made where this device could not sign
	for _, refused := range []struct {
		err  error
		code string
	}{
		{err: fmt.Errorf("%w: no such tag of yours", sidecar.ErrPreApprovalRefused), code: sidecarTeamCodeRefused},
		{err: sidecar.ErrPreApprovalUnavailable, code: sidecarTeamCodeError},
		{err: (&sidecarTeamNoCore{}).preApprovalRefusal(t.Context(), nil), code: sidecarTeamCodeClosed},
	} {
		core.preApprovalErr = refused.err
		answer := teamTestAnswerOf(t)(team.CreateAuthKey(create))
		if answer["ok"] != false || answer["code"] != refused.code || answer["auth_key"] != nil {
			t.Errorf("%v answered %v", refused.err, answer)
		}
	}
	connect.AssertEqual(t, len(posts()), 0)
	connect.AssertEqual(t, len(core.preApproved), 5)
}

// The state names the Delegations that still admit a device, each on the key of its tags and expiry where no other has
// both, and RevokeAuthKey ends one before the key's bearer: alone, or with a key; a failed end revokes nothing.
func TestSidecarTeamRevokesAPreApprovedKeysDelegation(t *testing.T) {
	expire := teamTestNow.Add(24 * time.Hour)
	key := func(authKeyId string, tag string, expire time.Time, preApproved bool) string {
		return fmt.Sprintf(`{"auth_key_id":%q,"tags":[%q],"create_time":"2026-12-01T12:00:00Z","expire_time":%q,"uses":0,"max_uses":1,"pre_approved":%t}`,
			authKeyId, tag, expire.Format(time.RFC3339Nano), preApproved)
	}
	otherTag := strings.Repeat("ab", 16)
	tagId := func(tag string) sidecar.Id {
		data, err := hex.DecodeString(tag)
		if err != nil {
			t.Fatal(err)
		}
		id, err := sidecar.IdFromBytes(data)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	delegation := func(value byte, tag string, notAfter time.Time) *sidecar.DelegationState {
		return &sidecar.DelegationState{DelegationId: teamTestDelegationId(value), TagIds: []sidecar.Id{tagId(tag)}, NotAfter: notAfter, AdmissionsLeft: 1}
	}
	server := newTeamTestServer()
	teamTestServeTeam(server)
	server.set("GET /network/auth-keys", 0, `{"auth_keys":[`+key(teamTestAuthKeyId, teamTestTagId, expire, true)+`,`+
		key(teamTestOtherKeyId, otherTag, expire, false)+`]}`)
	server.set("POST /network/auth-key-revoke", 0, `{"bundle_still_admits":true,"note":"a copy still admits"}`)
	core := &testTeamCore{delegations: []*sidecar.DelegationState{
		delegation(1, teamTestTagId, expire),
		delegation(2, otherTag, expire),
		delegation(3, teamTestTagId, teamTestNow),
	}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	state := teamTestRead(t, team)
	first, second := hex.EncodeToString(teamTestDelegationId(1)), hex.EncodeToString(teamTestDelegationId(2))
	connect.AssertEqual(t, len(state.PreApprovals), 2)
	connect.AssertEqual(t, *state.PreApprovals[0], sidecarTeamPreApproval{
		DelegationId: first, Tags: []string{teamTestTagId}, AdmissionsLeft: 1, ExpireMillis: expire.UnixMilli(),
	})
	connect.AssertEqual(t, state.PreApprovals[1].DelegationId, second)
	connect.AssertEqual(t, state.AuthKeys[0].DelegationId, first)
	connect.AssertEqual(t, state.AuthKeys[1].DelegationId, "")

	// two of the same tags and expiry are no key's for certain: the state lists both and names neither on the key
	core.delegations = append(core.delegations, delegation(4, teamTestTagId, expire))
	state = teamTestRead(t, team)
	connect.AssertEqual(t, len(state.PreApprovals), 3)
	connect.AssertEqual(t, state.AuthKeys[0].DelegationId, "")

	posts := func() []string {
		sent := []string{}
		for _, request := range server.take() {
			if request.method == "POST" {
				sent = append(sent, request.path+" "+request.body)
			}
		}
		return sent
	}
	posts()
	revoked := []string{`/network/auth-key-revoke {"auth_key_id":"` + teamTestAuthKeyId + `"}`}
	revoke := func(request string) map[string]any {
		return teamTestAnswerOf(t)(team.RevokeAuthKey(request))
	}

	// the key alone: the server's own answer on its bundle, and no Delegation ended
	answer := revoke(`{"auth_key_id":"` + teamTestAuthKeyId + `"}`)
	connect.AssertEqual(t, answer["bundle_still_admits"], true)
	connect.AssertEqual(t, len(core.ended), 0)
	connect.AssertEqual(t, posts(), revoked)

	// with its Delegation: no copy admits, and the server is told the key alone
	answer = revoke(`{"auth_key_id":"` + teamTestAuthKeyId + `","delegation_id":"` + first + `"}`)
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["bundle_still_admits"], nil)
	connect.AssertEqual(t, answer["note"], nil)
	connect.AssertEqual(t, core.ended, []string{first})
	connect.AssertEqual(t, posts(), revoked)

	// a Delegation alone asks the server nothing, and one still on its way to the log says that a copy admits
	core.endPending = true
	answer = revoke(`{"delegation_id":"` + second + `"}`)
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["pending"], true)
	connect.AssertEqual(t, answer["bundle_still_admits"], true)
	connect.AssertEqual(t, core.ended, []string{first, second})

	// one this device cannot end leaves the key standing, and a malformed one is refused
	core.endApprovalOf = fmt.Errorf("%w: not yours to end", sidecar.ErrPreApprovalRefused)
	answer = revoke(`{"auth_key_id":"` + teamTestAuthKeyId + `","delegation_id":"` + first + `"}`)
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRefused)
	for _, malformed := range []string{"ab", "not hex", first + "00"} {
		connect.AssertEqual(t, revoke(`{"delegation_id":"` + malformed + `"}`)["code"], sidecarTeamCodeRequest)
	}
	connect.AssertEqual(t, len(posts()), 0)
}

// Over ur daemon a Delegation ends by the Confirm method ur admin delegations revoke calls, naming it alone.
func TestSidecarTeamRemoteCoreEndsADelegation(t *testing.T) {
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{sidecarControlMethodAdminDelegationRevoke: map[string]any{}}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	pending, err := core.endPreApproval(context.Background(), teamTestDelegationId(1))
	if err != nil || pending {
		t.Fatal(pending, err)
	}
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 1)
	connect.AssertEqual(t, calls[0].method, sidecarControlMethodAdminDelegationRevoke)
	connect.AssertEqual(t, calls[0].confirmed, true)
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_admin_delegations.go"))
	if !strings.Contains(cli["urMethodAdminDelegationRevoke"], strconv.Quote(sidecarControlMethodAdminDelegationRevoke)) ||
		!strings.Contains(cli["urDelegationRevokeParams"], `json:"delegation_id"`) || !strings.Contains(cli["urDelegationRevokeParams"], `json:"network,omitempty"`) {
		t.Error("ur admin delegations revoke's method or params moved")
	}
}

// An invite with its link's client-only fragment: only the bearer is sent, and nothing of the fragment, whose join
// secret is erased with it.
func TestSidecarTeamAcceptInviteSendsTheBearerAlone(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-invite-accept", 0, `{"network_id":"`+credentialTestOtherNetworkId+`","member_id":"`+teamTestOtherMemberId+`","invited_role":"admin","waiting_for_seat":true,"approver_roles":["owner","billing_admin"]}`)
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
	// the team's seats are taken: the person waits for one, and hears who adds it
	connect.AssertEqual(t, answer["waiting_for_seat"], true)
	connect.AssertEqual(t, answer["approver_roles"], []any{"owner", "billing_admin"})
	requests := server.take()
	connect.AssertEqual(t, len(requests), 1)
	connect.AssertEqual(t, requests[0].body, `{"invite_bearer":"`+bearer+`"}`)
	if strings.Contains(requests[0].body, "#") || strings.Contains(requests[0].body, fragmentText) {
		t.Error("the fragment rode in the request")
	}
}

// A removal: this device signs, the server denies by its statement, and then the MemberRevoke is filed, with what each did.
func TestSidecarTeamRemoveMemberSignsThenDeniesThenFiles(t *testing.T) {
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
	connect.AssertEqual(t, core.taken(), []string{
		"plan " + teamTestOtherMemberId, "hold " + teamTestOtherMemberId + " shown", "file " + teamTestOtherMemberId,
	})
	connect.AssertEqual(t, core.requestsBeforeHold, 0)
	connect.AssertEqual(t, core.requestsBeforeFile, 1)
	requests := server.take()
	connect.AssertEqual(t, teamTestRoutes(requests), []string{"POST /network/member-remove"})
	connect.AssertEqual(t, requests[0].body, teamTestSignedBody("remove", teamTestOtherMemberId))
}

// A removal that would take a shared inbox's keys along asks the server and the device for nothing and answers the plan,
// which says what to do first; lose_inboxes, the person having read it, removes the member all the same.
func TestSidecarTeamRemoveMemberIsHeldForAnInboxsKeys(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"member_id":"`+teamTestOtherMemberId+`","signature_owed":true}`)
	notice := "the admin inbox: its keys have not reached this device yet"
	core := &testTeamCore{
		revocation: &sidecarTeamRevocation{EntryVersion: 42},
		plan:       &sidecarTeamRevokePlan{Inboxes: []*sidecarTeamRevokeInbox{{Inbox: "admin", Keys: sidecar.InboxKeysWaiting, Notice: notice, Holds: true}}},
	}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeInboxKeys)
	connect.AssertEqual(t, answer["message"], notice)
	plan, _ := answer["plan"].(map[string]any)
	inboxes, _ := plan["inboxes"].([]any)
	connect.AssertEqual(t, len(inboxes), 1)
	connect.AssertEqual(t, core.taken(), []string{"plan " + teamTestOtherMemberId})
	connect.AssertEqual(t, teamTestRoutes(server.take()), []string{})

	answer = teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `","lose_inboxes":true}`))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["denied"], true)
	connect.AssertEqual(t, core.taken(), []string{
		"plan " + teamTestOtherMemberId, "hold losing inboxes " + teamTestOtherMemberId, "file " + teamTestOtherMemberId,
	})
}

// A device that can't look for the inboxes' keys, its daemon down or its log not verified yet, asks the server for
// nothing: after the denial the member's devices hand no key on. The person who removes the member all the same is not
// asked again, and a member the log does not hold takes no keys along.
func TestSidecarTeamRemoveMemberIsHeldWhileItsPlanCannotBeRead(t *testing.T) {
	removal := func(planErr error, request string) (map[string]any, []string, []string) {
		server := newTeamTestServer()
		server.set("POST /network/member-remove", 0, `{"member_id":"`+teamTestOtherMemberId+`","signature_owed":true}`)
		core := &testTeamCore{planErr: planErr, revocation: &sidecarTeamRevocation{EntryVersion: 42}}
		team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
		server.take()
		answer := teamTestAnswerOf(t)(team.RemoveMember(request))
		return answer, core.taken(), teamTestRoutes(server.take())
	}
	plain, losing := `{"member_id":"`+teamTestOtherMemberId+`"}`, `{"member_id":"`+teamTestOtherMemberId+`","lose_inboxes":true}`
	for _, held := range []struct {
		planErr error
		code    string
	}{
		{planErr: errSidecarRemoteOffline, code: sidecarTeamCodeInboxKeys},
		{planErr: sidecar.ErrMemberPlanNoState, code: sidecarTeamCodeInboxKeys},
		{planErr: context.DeadlineExceeded, code: sidecarTeamCodeInboxKeys},
		{planErr: errSidecarTeamNoCore, code: sidecarTeamCodeClosed},
	} {
		answer, calls, routes := removal(held.planErr, plain)
		connect.AssertEqual(t, answer["ok"], false)
		connect.AssertEqual(t, answer["code"], held.code)
		connect.AssertEqual(t, answer["denied"], nil)
		if message, _ := answer["message"].(string); !strings.Contains(message, held.planErr.Error()) {
			t.Errorf("the refusal does not say why: %q", message)
		} else if held.code == sidecarTeamCodeInboxKeys && !strings.Contains(message, "a repo what they moved into it") {
			t.Errorf("the refusal leaves out what the member moved into a repo: %q", message)
		}
		connect.AssertEqual(t, calls, []string{"plan " + teamTestOtherMemberId})
		connect.AssertEqual(t, routes, []string{})
	}
	for _, goesOn := range []struct {
		planErr error
		request string
		calls   []string
	}{
		{planErr: errSidecarRemoteOffline, request: losing, calls: []string{"hold losing inboxes " + teamTestOtherMemberId, "file " + teamTestOtherMemberId}},
		{planErr: sidecar.ErrMemberPlanNoMember, request: plain, calls: []string{"plan " + teamTestOtherMemberId, "hold " + teamTestOtherMemberId}},
	} {
		answer, calls, routes := removal(goesOn.planErr, goesOn.request)
		connect.AssertEqual(t, answer["ok"], true)
		connect.AssertEqual(t, answer["denied"], true)
		connect.AssertEqual(t, calls, goesOn.calls)
		connect.AssertEqual(t, routes, []string{"POST /network/member-remove"})
	}
}

// Over the daemon, a member the log does not hold is told from every other failure by the core's own words, by the plan and
// by the signature alike.
func TestSidecarTeamRemotePlanTellsAMemberTheLogDoesNotHold(t *testing.T) {
	var reply error
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(context.Context, string, json.RawMessage, bool) (any, error) { return nil, reply }
	core := &sidecarTeamRemoteCore{remote: daemon}
	for _, reply = range []error{sidecar.ErrMemberPlanNoMember, sidecar.ErrMemberPlanNoState} {
		_, err := core.planMemberRevoke(t.Context(), teamTestSidecarId(t, teamTestOtherMemberId))
		if err == nil || errors.Is(err, sidecar.ErrMemberPlanNoMember) != (reply == sidecar.ErrMemberPlanNoMember) {
			t.Errorf("the daemon's %q reads as %v", reply, err)
		}
		_, err = core.holdMemberRemoval(t.Context(), teamTestSidecarId(t, teamTestOtherMemberId), "shown", false)
		if err == nil || errors.Is(err, sidecar.ErrMemberPlanNoMember) != (reply == sidecar.ErrMemberPlanNoMember) {
			t.Errorf("the daemon's %q to the signature reads as %v", reply, err)
		}
	}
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
	connect.AssertEqual(t, core.taken(), []string{"plan " + teamTestOwedMemberId, "hold " + teamTestOwedMemberId, "file " + teamTestOwedMemberId})
}

// Without this device's signature, as when the person doesn't confirm it, the server is asked for nothing: a sign-in alone
// ends nobody's access, and gives nobody's back.
func TestSidecarTeamMemberActsAskTheServerNothingUnsigned(t *testing.T) {
	server := newTeamTestServer()
	core := &testTeamCore{holdErr: sidecar.ErrSidecarActPresence}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	server.take()
	for _, act := range []func(requestJson string) (string, error){team.RemoveMember, team.SuspendMember, team.RestoreMember} {
		answer := teamTestAnswerOf(t)(act(`{"member_id":"` + teamTestOtherMemberId + `"}`))
		connect.AssertEqual(t, answer["ok"], false)
		connect.AssertEqual(t, answer["code"], sidecarTeamCodeError)
		connect.AssertEqual(t, answer["message"], sidecar.ErrSidecarActPresence.Error())
		connect.AssertEqual(t, answer["denied"], nil)
	}
	connect.AssertEqual(t, teamTestRoutes(server.take()), []string{})
	connect.AssertEqual(t, core.taken(), []string{
		"plan " + teamTestOtherMemberId, "hold " + teamTestOtherMemberId, "suspend " + teamTestOtherMemberId, "restore " + teamTestOtherMemberId,
	})
}

// A MemberRevoke that can't be filed leaves the server's denial standing and the removal owed.
func TestSidecarTeamRemoveMemberOwesTheSignatureWhenFilingFails(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"member_id":"`+teamTestOtherMemberId+`","signature_owed":true}`)
	core := &testTeamCore{fileErr: sidecar.ErrSidecarActPresence}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], false)
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeSignatureOwed)
	connect.AssertEqual(t, answer["message"], sidecar.ErrSidecarActPresence.Error())
	connect.AssertEqual(t, answer["denied"], true)
	connect.AssertEqual(t, answer["revocation"], nil)
}

// A member the verified log does not hold, as an invited one no admin device admitted yet, has no MemberRevoke to land:
// the server's denial is the whole removal, and one the server denied already leaves nothing to do. Neither is owed.
func TestSidecarTeamRemoveMemberTheLogDoesNotHoldOwesNoSignature(t *testing.T) {
	server := newTeamTestServer()
	core := &testTeamCore{planErr: sidecar.ErrMemberPlanNoMember}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	for _, removal := range []struct{ reply, said string }{
		{reply: `{"member_id":"` + teamTestOtherMemberId + `","signature_owed":true,"deactivated_client_count":1}`, said: "denied"},
		{reply: `{"error":{"message":"` + sidecarTeamNoSuchMemberMessage + `"}}`, said: "denied_already"},
	} {
		server.set("POST /network/member-remove", 0, removal.reply)
		for _, request := range []string{
			`{"member_id":"` + teamTestOtherMemberId + `"}`, `{"member_id":"` + teamTestOtherMemberId + `","lose_inboxes":true}`,
		} {
			answer := teamTestAnswerOf(t)(team.RemoveMember(request))
			if answer["ok"] != true || answer["code"] != nil || answer[removal.said] != true || answer["revocation"] != nil {
				t.Errorf("%s: %v", removal.said, answer)
			}
		}
	}
}

// A removal the server refuses files nothing: its own refusal, and the role gate's.
func TestSidecarTeamRemoveMemberRefusedFilesNothing(t *testing.T) {
	server := newTeamTestServer()
	server.set("POST /network/member-remove", 0, `{"error":{"message":"Only the team's Owners may remove a member of the admin set."}}`)
	core := &testTeamCore{revocation: &sidecarTeamRevocation{EntryVersion: 1}}
	team, _, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))

	answer := teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRefused)
	server.set("POST /network/member-remove", http.StatusForbidden, RolePermissionRefusedMessage)
	answer = teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeRole)
	connect.AssertEqual(t, core.taken(), []string{
		"plan " + teamTestOtherMemberId, "hold " + teamTestOtherMemberId, "plan " + teamTestOtherMemberId, "hold " + teamTestOtherMemberId,
	})
}

// A removal that waits says so with the way to end the access at once, and files nothing; that end and its return are one
// request each, by a statement of their own.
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
		connect.AssertEqual(t, requests[i].body, teamTestSignedBody(strings.TrimPrefix(path, "/network/member-"), teamTestOtherMemberId))
	}
	connect.AssertEqual(t, core.taken(), []string{
		"plan " + teamTestOtherMemberId, "hold " + teamTestOtherMemberId, "suspend " + teamTestOtherMemberId, "restore " + teamTestOtherMemberId,
	})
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

	// but one that couldn't be read has no id, and the person who goes on all the same read that
	server.set("POST /network/member-remove", 0, `{"member_id":"`+teamTestOtherMemberId+`","signature_owed":true}`)
	core.planErr, core.revocation = sidecar.ErrMemberPlanNoState, &sidecarTeamRevocation{EntryVersion: 42}
	answer = teamTestAnswerOf(t)(team.RemoveMember(`{"member_id":"` + teamTestOtherMemberId + `","lose_inboxes":true}`))
	connect.AssertEqual(t, answer["denied"], true)
	connect.AssertEqual(t, core.taken(), []string{"hold losing inboxes " + teamTestOtherMemberId, "file " + teamTestOtherMemberId})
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
	// the app says before the person confirms that nothing already read is taken back
	connect.AssertEqual(t, planned["keeps_note"], sidecarTeamRemovedKeepsNote)
	connect.AssertEqual(t, core.taken(), []string{"plan " + teamTestOtherMemberId})
	connect.AssertEqual(t, len(server.take()), 0)

	core.planErr = sidecar.ErrMemberPlanNoState
	answer = teamTestAnswerOf(t)(team.PlanRemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["code"], sidecarTeamCodeError)
}

// A core that gives no plan and no refusal is answered as it is, with no plan to put the note on.
func TestSidecarTeamPlanRemoveMemberAnswersNoPlan(t *testing.T) {
	team, _, _ := newTestTeamWithApi(t, newTeamTestServer(), &testTeamCore{}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	answer := teamTestAnswerOf(t)(team.PlanRemoveMember(`{"member_id":"` + teamTestOtherMemberId + `"}`))
	connect.AssertEqual(t, answer["ok"], true)
	connect.AssertEqual(t, answer["plan"], nil)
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
	for _, kind := range []sidecar.SidecarEventKind{sidecar.SidecarEventMemberAdded, sidecar.SidecarEventMemberRemoved, sidecar.SidecarEventApprovalPending,
		sidecar.SidecarEventSocketKeyOverdue} {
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

// A removal that waits for other admins says for whom and until when, from the daemon's approvals.
func TestSidecarTeamRemoteCoreTellsWhomAChangeWaitsFor(t *testing.T) {
	memberId := teamTestSidecarId(t, teamTestOtherMemberId)
	act := map[string]any{"proposal_id": "ab12"}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminMemberHold: map[string]any{"hold_id": "held", "statement": []byte("signed")},
		sidecarControlMethodAdminMemberAct:  act,
		sidecarControlMethodApprovalsList: map[string]any{"items": []map[string]any{
			{"approval_id": teamTestOwedMemberId, "kind": "proposal", "proposal_id": "cd34", "text": "another act", "decisions": []string{}},
			{"approval_id": teamTestOtherMemberId, "kind": "proposal", "proposal_id": "ab12", "text": "It waits for ada@team.example.", "not_after_ms": int64(1700000002000), "decisions": []string{}},
		}},
	}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	held, err := core.holdMemberRemoval(t.Context(), memberId, "", false)
	if err != nil {
		t.Fatal(err)
	}
	removal, err := held.file(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, removal.ProposalId, "ab12")
	connect.AssertEqual(t, removal.Waits, "It waits for ada@team.example.")
	connect.AssertEqual(t, removal.ExpiresMillis, int64(1700000002000))
}

// On the remote backend the plan is the daemon's admin.members.plan, unconfirmed, and the signing its Confirm methods, sent
// confirmed: admin.members.hold, and admin.members.act, which files what the daemon held.
func TestSidecarTeamRemoteCoreCallsTheDaemonsMemberMethods(t *testing.T) {
	memberId := teamTestSidecarId(t, teamTestOtherMemberId)
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminMemberPlan: map[string]any{
			"member_id": teamTestOtherMemberId, "plan_id": "shown", "role": "member", "signatures": 1,
			"device_ids": []string{credentialTestClientId}, "agent_ids": []string{}, "repos_rotating": []string{credentialTestNetworkId},
		},
		sidecarControlMethodAdminMemberHold:      map[string]any{"hold_id": "held", "statement": []byte("signed")},
		sidecarControlMethodAdminMemberAct:       map[string]any{"entry_version": 9},
		sidecarControlMethodAdminMemberStatement: map[string]any{"statement": []byte("signed too")},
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
	held, err := core.holdMemberRemoval(context.Background(), memberId, plan.PlanId, false)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, string(held.statement), "signed")
	revocation, err := held.file(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, revocation.EntryVersion, uint64(9))
	calls := daemon.take()
	connect.AssertEqual(t, len(calls), 3)
	for i, expected := range []struct {
		method    string
		confirmed bool
		params    string
	}{
		{sidecarControlMethodAdminMemberPlan, false, `{"member_id":"` + teamTestOtherMemberId + `"}`},
		{sidecarControlMethodAdminMemberHold, true, `{"member_id":"` + teamTestOtherMemberId + `","plan_id":"shown"}`},
		{sidecarControlMethodAdminMemberAct, true, `{"member_id":"` + teamTestOtherMemberId + `","plan_id":"shown","hold_id":"held"}`},
	} {
		connect.AssertEqual(t, calls[i].method, expected.method)
		connect.AssertEqual(t, calls[i].confirmed, expected.confirmed)
		connect.AssertEqual(t, string(calls[i].params), expected.params)
	}

	if _, err := core.holdMemberRemoval(context.Background(), memberId, plan.PlanId, true); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, string(daemon.take()[0].params), `{"member_id":"`+teamTestOtherMemberId+`","plan_id":"shown","lose_inboxes":true}`)

	// what the server asks for before the other acts
	for _, asked := range []struct {
		act       string
		memberId  sidecar.Id
		clientIds []sidecar.Id
		params    string
	}{
		{sidecarTeamActSuspend, memberId, nil, `{"act":"suspend","member_id":"` + teamTestOtherMemberId + `"}`},
		{sidecarTeamActRemoveClients, sidecar.Id{}, []sidecar.Id{memberId}, `{"act":"remove_clients","client_ids":["` + teamTestOtherMemberId + `"]}`},
	} {
		statement, err := core.signMemberAct(context.Background(), asked.act, asked.memberId, asked.clientIds)
		if err != nil || string(statement) != "signed too" {
			t.Errorf("%s: %q, %v", asked.act, statement, err)
		}
		calls := daemon.take()
		connect.AssertEqual(t, len(calls), 1)
		connect.AssertEqual(t, calls[0].method, sidecarControlMethodAdminMemberStatement)
		connect.AssertEqual(t, calls[0].confirmed, true)
		connect.AssertEqual(t, string(calls[0].params), asked.params)
	}

	// whom the server lists is no removal, whatever the daemon says
	daemon.replies[sidecarControlMethodAdminMemberOwed] = map[string]any{"member_ids": []string{teamTestOwedMemberId, teamTestOtherMemberId}}
	owed, err := core.removalsOwed(context.Background(), []sidecar.Id{memberId})
	if err != nil || !slices.Equal(owed, []sidecar.Id{teamTestSidecarId(t, teamTestOwedMemberId)}) {
		t.Errorf("owed: %v, %v", owed, err)
	}
	calls = daemon.take()
	connect.AssertEqual(t, len(calls), 1)
	connect.AssertEqual(t, calls[0].confirmed, false)
	connect.AssertEqual(t, string(calls[0].params), `{"member_ids":["`+teamTestOtherMemberId+`"]}`)

	daemon.refusal = &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: "the presence check failed"}
	if _, err := core.holdMemberRemoval(context.Background(), memberId, plan.PlanId, false); err == nil {
		t.Error("a refusal signed")
	}
	if _, err := (&sidecarTeamNoCore{}).holdMemberRemoval(context.Background(), memberId, "", false); !errors.Is(err, errSidecarTeamNoCore) {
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

		sidecarControlMethodAdminMemberHold:      "urMethodAdminMemberHold",
		sidecarControlMethodAdminMemberStatement: "urMethodAdminMemberStatement",
	} {
		if !strings.Contains(cli[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, cli[name])
		}
	}
	for declaration, fields := range map[string][]string{
		"urMemberRevokeParams": {`json:"network,omitempty"`, `json:"member_id"`, `json:"plan_id,omitempty"`, `json:"lose_inboxes,omitempty"`, `json:"hold_id,omitempty"`},
		"urMemberRevokePlanReply": {`json:"member_id"`, `json:"plan_id"`, `json:"role"`, `json:"admin_set,omitempty"`, `json:"signatures"`, `json:"needs_owner,omitempty"`,
			`json:"device_ids"`, `json:"agent_ids"`, `json:"repos_rotating"`, `json:"inboxes,omitempty"`},
		"urMemberRemovalsOwed":   {`json:"network,omitempty"`, `json:"member_ids"`},
		"urMemberRevokeActReply": {`json:"entry_version,omitempty"`, `json:"proposal_id,omitempty"`, `json:"pending,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(cli[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
	statements := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_admin_member_statement.go"))
	for declaration, fields := range map[string][]string{
		"urMemberHoldReply":       {`json:"hold_id"`, `json:"statement"`},
		"urMemberStatementParams": {`json:"network,omitempty"`, `json:"act"`, `json:"member_id,omitempty"`, `json:"client_ids,omitempty"`},
		"urMemberStatementReply":  {`json:"statement"`},
		"urMemberActs":            {strconv.Quote(sidecarTeamActSuspend), strconv.Quote(sidecarTeamActRestore), strconv.Quote(sidecarTeamActRemoveClients)},
	} {
		for _, field := range fields {
			if !strings.Contains(statements[declaration], field) {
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
	findings := testComputeSignatureFindings(t, []string{
		"sidecar_team.go", "sidecar_team_actions.go", "sidecar_team_reads.go", "sidecar_team_join.go",
		"sidecar_team_accept.go", "sidecar_team_idp_changes.go", "sidecar_team_policy.go",
	}, map[string]string{
		"Sidecar": "struct", "Sub": "interface", "Api": "struct", "SidecarKeyStore": "interface",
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
		"OwnerCheckTimeout": 0 < settings.OwnerCheckTimeout, "OwnerCheckPause": 0 < settings.OwnerCheckPause,
		"InviteCheckPause": 0 < settings.InviteCheckPause, "PresenceTimeout": 0 < settings.PresenceTimeout,
		"RefreshInterval": 0 < settings.RefreshInterval, "RefreshMinInterval": 0 < settings.RefreshMinInterval,
		"InviteDefaultExpireDays": 0 < settings.InviteDefaultExpireDays, "MessageMaxByteCount": 0 < settings.MessageMaxByteCount,
		"UsageDayCount": 0 < settings.UsageDayCount, "AdminEventPageCount": 0 < settings.AdminEventPageCount, "NetworksReadPause": 0 < settings.NetworksReadPause,
	} {
		if !positive {
			t.Errorf("%s is not positive", name)
		}
	}
	if defaultSidecarTeamSettings() == settings {
		t.Error("the defaults are one shared value")
	}
}

// A connection key overdue to change stands in the team's state, with the words a screen shows, until a device of an
// Owner or Admin has changed it; the event that says so has the state read again.
func TestTeamStateNamesAnOverdueSocketKey(t *testing.T) {
	core := &testTeamCore{signedKnown: true}
	team, _, _ := newTestTeamWithApi(t, newTeamTestServer(), core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	if state := teamTestRead(t, team); state.SocketKeyOverdueMillis != 0 || state.SocketKeyOverdueNotice != "" {
		t.Fatalf("a key in time: %+v", state)
	}
	core.stateLock.Lock()
	core.overdueMs = 1800000000000
	core.stateLock.Unlock()
	state := teamTestRead(t, team)
	if state.SocketKeyOverdueMillis != 1800000000000 || !strings.Contains(state.SocketKeyOverdueNotice, "Owner or Admin") {
		t.Fatalf("an overdue key: %d, %q", state.SocketKeyOverdueMillis, state.SocketKeyOverdueNotice)
	}
}

// ur daemon names it on the network's row of its status, and another network's is not this one's.
func TestTeamRemoteCoreReadsAnOverdueSocketKeyFromTheStatus(t *testing.T) {
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodStatus: map[string]any{"networks": []map[string]any{
			{"network_id": teamTestOtherMemberId, "socket_key_overdue_since_ms": 7},
			{"network_id": credentialTestNetworkId, "socket_key_overdue_since_ms": int64(1800000000000)},
		}},
	}}
	core := &sidecarTeamRemoteCore{remote: &testTeamPairedDaemon{testAuthFeaturesDaemon: daemon}}
	connect.AssertEqual(t, core.socketKeyOverdueSinceMs(t.Context()), int64(1800000000000))
	daemon.replies[sidecarControlMethodStatus] = map[string]any{"networks": []map[string]any{{"network_id": credentialTestNetworkId}}}
	connect.AssertEqual(t, core.socketKeyOverdueSinceMs(t.Context()), int64(0))
}

// A daemon paired in the tests' network.
type testTeamPairedDaemon struct {
	*testAuthFeaturesDaemon
}

func (self *testTeamPairedDaemon) network() string {
	return credentialTestNetworkId
}
