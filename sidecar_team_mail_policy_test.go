//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

// Exercise TM10 through the two mobile methods. Only synthetic credentials
// and a private fixture listener can reach the connected write.
package sdk

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const testTeamMailPreview = `{"domain":"example.org","mail_policy":"preview"}`
const testTeamMailHost = "mta-sts.example.org"
const testTeamMailOwner = "mta-sts.example01.root.example."

// All private fixture mutations occur between synchronous calls except
// those explicitly shared with the HTTP and daemon handlers.
type testTeamMailPolicy struct {
	api                                *Api
	team                               *SidecarTeam
	zone                               sidecarTeamMailZone
	identity, jwt                      string
	change                             func(string, string) (string, error)
	posts, gets                        atomic.Int32
	role                               atomic.Int32
	changed, wrongAnswer, expireAtDial atomic.Bool
}

// A real one-shot POST to a private listener. The API host always resolves
// here through a local dialer. Discovery must carry no sign-in.
func (self *testTeamMailPolicy) open(t *testing.T, network sidecar.Id, owner *Sidecar) {
	t.Helper()
	server := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet && request.URL.Path == "/hello" {
			if request.Header.Get("Authorization") != "" {
				t.Error("discovery exposed the credential")
			}
			return
		}
		self.posts.Add(1)
		var body map[string]any
		if request.Method != http.MethodPost || request.URL.Path != "/network/dns/custom-host-add" || request.URL.RawQuery != "" ||
			request.Header.Get("Authorization") != "Bearer "+self.jwt || request.Header.Get(connect.ClientInfoHeader) == "" ||
			json.NewDecoder(request.Body).Decode(&body) != nil || len(body) != 4 ||
			body["host"] != testTeamMailHost || body["owner"] != testTeamMailOwner ||
			body["mode"] != "weak" || body["weak_disclosure_accepted"] != true {
			t.Error("unexpected request or actor reached the protected endpoint")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		host := testTeamMailHost
		if self.wrongAnswer.Load() {
			host = "mta-sts.another.example"
		}
		_ = json.NewEncoder(w).Encode(sidecar.DnsCustomHostAnswer{
			Disclosure: sidecar.DnsCustomHostWeakDisclosure,
			CustomHost: &sidecar.DnsCustomHost{Host: host, Owner: testTeamMailOwner, State: "active", CaaMode: "weak"},
		})
	}))
	server.Start()
	address, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok || !address.IP.IsLoopback() {
		t.Fatal("expected a private listener")
	}
	settings := connect.DefaultClientStrategySettings()
	settings.Log = connect.NewNoopLogger()
	settings.EnableResilient = false
	settings.ConnectSettings.DialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network, destination string) (net.Conn, error) {
			if destination != "mail-policy.example:80" {
				return nil, errors.New("unexpected destination")
			}
			if self.expireAtDial.Load() {
				self.changed.Store(true)
			}
			return (&net.Dialer{}).DialContext(ctx, network, address.String())
		},
	}
	strategy := connect.NewDirectClientStrategy(t.Context(), settings, 0)
	t.Cleanup(strategy.Close)
	self.api = newApi(t.Context(), strategy, "http://mail-policy.example")
	t.Cleanup(func() { testingCloseAndJoin(t, "Team mail API", self.api) })
	self.api.tokenManager.Close()
	testingAwaitAuthBoundary(t, self.api.tokenManager.done)
	self.api.networkRenewer = nil
	self.api.SetByJwt(self.jwt)
	version := uint64(7)
	self.zone = sidecarTeamMailZone{
		NetworkId: network, Label: "example01", Root: "root.example.", Version: &version,
		CustomDomains: []sidecar.DnsCustomDomain{{Domain: "example.org", AcmeChallengeTarget: strings.Repeat("a", 26) + ".acme.root.example"}},
		RecordSets: []sidecar.DnsZoneRecordSet{{
			Name: "_mta-sts.example01.root.example.", Type: "TXT", Kind: "system", Values: []string{`"v=STSv1; id=20261219010203"`},
		}},
	}
	self.api.setHttpGetRaw(func(_ context.Context, url, token string) ([]byte, error) {
		self.gets.Add(1)
		if token != self.jwt || url != "http://mail-policy.example/network/dns" {
			t.Error("the zone read used another route or credential")
			return nil, errors.New("wrong request")
		}
		return json.Marshal(&self.zone)
	})
	self.team = newTeamReadFixture(t, owner, self.api)
	self.change = self.team.ChangeMailDomain
}

// A selected daemon with mutable signed-role and enrollment pins.
func newTestTeamMailPolicy(t *testing.T, personal bool) *testTeamMailPolicy {
	t.Helper()
	fixture := &testTeamMailPolicy{identity: teamTestMemberId}
	fixture.role.Store(int32(bridge.MemberRole_MEMBER_ROLE_ADMIN))
	socket := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socket)
	daemon.state, daemon.generation = "online", 1
	member := teamTestMemberId
	if personal {
		member, fixture.identity = "", credentialTestUserId
		fixture.role.Store(int32(bridge.MemberRole_MEMBER_ROLE_OWNER))
	}
	fixture.jwt = teamTestNetworkJwt(t, daemon.networkId.String(), member)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != "team.read.scope" {
			return nil, nil, false
		}
		var scope struct {
			Member     sidecar.Id `json:"member_id"`
			Network    string     `json:"network"`
			Generation int64      `json:"generation"`
		}
		if request.UrConfirmed || strings.Contains(string(request.line), fixture.jwt) ||
			json.Unmarshal(request.Params, &scope) != nil || scope.Member.String() != fixture.identity ||
			scope.Network != daemon.networkId.String() || scope.Generation != 1 {
			t.Error("the scope read lost the enrolled identity")
		}
		letter := "a"
		if fixture.changed.Load() {
			letter = "b"
		}
		return teamDaemonReadPin{Role: bridge.MemberRole(fixture.role.Load()), Chain: strings.Repeat(letter, 64)}, nil, true
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socket)
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	fixture.open(t, daemon.networkId, remote)
	if personal {
		fixture.change = fixture.team.ChangePersonalMailDomain
	}
	return fixture
}

// An unsuccessful call cannot return either name or the challenge.
func (self *testTeamMailPolicy) check(t *testing.T, request, state string) string {
	t.Helper()
	result, err := self.change(self.identity, request)
	var answer sidecarTeamMailPreview
	if err != nil || strings.Contains(result, self.jwt) || json.Unmarshal([]byte(result), &answer) != nil ||
		answer.State != state || answer.Ok != (state != "") {
		t.Fatalf("expected mail policy state %q, received %q", state, answer.State)
	}
	if state == "" {
		if answer != (sidecarTeamMailPreview{}) {
			t.Fatal("a refused operation retained private review fields")
		}
		return ""
	}
	if answer.Domain != "example.org" || answer.Host != testTeamMailHost || answer.Owner != testTeamMailOwner {
		t.Fatal("the mail disclosure changed its subject")
	}
	if state != "review" {
		if answer.Disclosure != "" || answer.Challenge != "" {
			t.Fatal("approved and strict hosts cannot authorize another write")
		}
		return ""
	}
	nonce, err := hex.DecodeString(answer.Challenge)
	if answer.Disclosure != sidecar.DnsCustomHostWeakDisclosure || err != nil || len(nonce) != 16 || answer.Challenge != strings.ToLower(answer.Challenge) {
		t.Fatal("missing the CAA explanation or fresh decision binding")
	}
	decision := sidecarTeamMailDecision{Domain: answer.Domain, Action: "accept", Accepted: true, Host: answer.Host, Owner: answer.Owner, Challenge: answer.Challenge}
	encoded, err := sidecarTeamJson(decision)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

// A real locally enrolled Owner must be able to finish the Android path.
func TestTeamMailPolicyEnrolledOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	fixture := &testTeamMailPolicy{identity: owner.memberId.String(), jwt: owner.sign(gojwt.MapClaims{})}
	fixture.open(t, owner.wire.networkId, owner.local)
	awaitTestTeamInviteScope(t, ctx, owner)
	decision := fixture.check(t, testTeamMailPreview, "review")
	fixture.check(t, decision, "approved")
	fixture.check(t, decision, "")
	if fixture.posts.Load() != 1 || fixture.gets.Load() != 2 {
		t.Fatal("the enrolled operator's decision did not send exactly once")
	}
}

// The implicit personal Owner cannot act as an explicit Team member.
func TestTeamMailPolicyPersonal(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, true)
	fixture.change = fixture.team.ChangeMailDomain
	fixture.check(t, testTeamMailPreview, "")
	fixture.change = fixture.team.ChangePersonalMailDomain
	fixture.role.Store(int32(bridge.MemberRole_MEMBER_ROLE_ADMIN))
	fixture.check(t, testTeamMailPreview, "")
	if fixture.gets.Load() != 0 {
		t.Fatal("another sign-in reached the zone read")
	}
	fixture.role.Store(int32(bridge.MemberRole_MEMBER_ROLE_OWNER))
	decision := fixture.check(t, testTeamMailPreview, "review")
	fixture.check(t, decision, "approved")
	fixture.check(t, decision, "")
	if fixture.posts.Load() != 1 || fixture.gets.Load() != 2 {
		t.Fatal("personal approval did not stay bound to the owner")
	}
}

// An active weak mapping and the domain's own strict MX require no new grant.
func TestTeamMailPolicyProjection(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, false)
	zone := &fixture.zone
	row := sidecar.DnsCustomHost{Owner: testTeamMailOwner, Host: testTeamMailHost, CaaMode: "weak", State: "active"}
	zone.CustomHosts = []sidecar.DnsCustomHost{row}
	fixture.check(t, testTeamMailPreview, "approved")
	strict := sidecar.DnsCustomHost{Owner: "mx.example01.root.example.", Host: "mx.example.org", CaaMode: "strong", State: "active"}
	zone.CustomHosts = append(zone.CustomHosts, strict)
	fixture.check(t, testTeamMailPreview, "")
	zone.CustomHosts = []sidecar.DnsCustomHost{strict}
	fixture.check(t, testTeamMailPreview, "strict")
	zone.CustomHosts[0].Host = "otherexample.org"
	fixture.check(t, testTeamMailPreview, "review")
	zone.CustomHosts = []sidecar.DnsCustomHost{row}
	zone.CustomHosts[0].Owner = "mta-sts.other.root.example."
	fixture.check(t, testTeamMailPreview, "")
	zone.CustomHosts = nil
	zone.RecordSets[0].Kind = "user"
	fixture.check(t, testTeamMailPreview, "")
	zone.RecordSets[0].Kind = "system"
	zone.CustomDomains[0].AcmeChallengeTarget += "."
	fixture.check(t, testTeamMailPreview, "")
	zone.CustomDomains = nil
	fixture.check(t, testTeamMailPreview, "")
	if fixture.posts.Load() != 0 {
		t.Fatal("a DNS read authorized a write")
	}
}

// No group choice, malformed decision, stale challenge or name substitution
// can authorize the protected POST. An explicit negative spends its review.
func TestTeamMailPolicyRequiresExactDecision(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, false)
	for _, change := range [][2]string{
		{`"accepted":true`, `"accepted":false`},
		{`"accepted":true`, `"accepted":true,"accepted":true`},
		{`"accepted":true`, `"ACCEPTED":true`},
		{`"accepted":true`, `"accepted":true,"manage":true`},
		{`"accepted":true`, `"accepted":true,"groups":["delegate"]`},
		{testTeamMailOwner, "mta-sts.other.root.example."},
		{testTeamMailHost, "mta-sts.alt.example.org"},
	} {
		decision := fixture.check(t, testTeamMailPreview, "review")
		fixture.check(t, strings.Replace(decision, change[0], change[1], 1), "")
		fixture.check(t, decision, "")
	}
	previous := fixture.check(t, testTeamMailPreview, "review")
	current := fixture.check(t, testTeamMailPreview, "review")
	if current == previous {
		t.Fatal("review reused its challenge")
	}
	fixture.check(t, previous, "")
	fixture.check(t, current, "")
	if fixture.posts.Load() != 0 {
		t.Fatal("a partial or stale choice was accepted")
	}
}

// Replacements and changes to the signed head retire a review, even when
// the same API or the same sign-in bytes appear again.
func TestTeamMailPolicyRetiresOldReview(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, false)
	for _, retire := range []func(){
		func() { *fixture.zone.Version++ },
		func() {
			fixture.zone.CustomDomains[0].AcmeChallengeTarget = strings.Repeat("b", 25) + "a.acme.root.example"
		},
		func() { fixture.team.SetApi(nil); fixture.team.SetApi(fixture.api) },
		func() { fixture.api.SetByJwt(""); fixture.api.SetByJwt(fixture.jwt) },
		func() { fixture.api.setHttpPostRaw(nil) },
		func() { fixture.changed.Store(true) },
		func() {
			fixture.team.now = func() time.Time { return teamTestNow.Add(fixture.team.settings.MailPolicyReviewLifetime) }
		},
		func() { fixture.role.Store(int32(bridge.MemberRole_MEMBER_ROLE_MEMBER)) },
	} {
		decision := fixture.check(t, testTeamMailPreview, "review")
		retire()
		fixture.check(t, decision, "")
	}
	if fixture.posts.Load() != 0 {
		t.Fatal("a review outlived its authorization")
	}
}

// A connected attempt rechecks the signed configuration before sending.
func TestTeamMailPolicyRefusesChangedAtDial(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, false)
	decision := fixture.check(t, testTeamMailPreview, "review")
	fixture.expireAtDial.Store(true)
	fixture.check(t, decision, "")
	if !fixture.changed.Load() || fixture.posts.Load() != 0 {
		t.Fatal("a stale approval crossed the connected admission check")
	}
}

// A missing or unrelated acknowledgment never authorizes reuse after a send.
func TestTeamMailPolicyVerifiesReceipt(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, false)
	fixture.wrongAnswer.Store(true)
	decision := fixture.check(t, testTeamMailPreview, "review")
	fixture.check(t, decision, "")
	fixture.check(t, decision, "")
	fixture.wrongAnswer.Store(false)
	fixture.check(t, fixture.check(t, testTeamMailPreview, "review"), "approved")
	if fixture.posts.Load() != 2 {
		t.Fatal("a receipt was retried or a new decision was lost")
	}
}

// With both credentials installed only the person's sign-in may reach
// the endpoint. A client-only device cannot even open a review.
func TestTeamMailPolicyNetworkCredentialOnly(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, false)
	client := credentialTestClientJwt(t, fixture.zone.NetworkId.String(), "mail-policy")
	installTestDeviceByJwt(t, fixture.api, nil, client, nil)
	decision := fixture.check(t, testTeamMailPreview, "review")
	fixture.check(t, decision, "approved")
	fixture.api.SetByJwt(client)
	fixture.check(t, testTeamMailPreview, "")
	if fixture.gets.Load() != 2 || fixture.posts.Load() != 1 {
		t.Fatal("client-only access reached the network")
	}
}

// Unsupported POST bindings cannot bypass the final signed-scope check.
func TestTeamMailPolicyRefusesOpaqueTransport(t *testing.T) {
	fixture := newTestTeamMailPolicy(t, false)
	decision := fixture.check(t, testTeamMailPreview, "review")
	fixture.api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		t.Error("an opaque transport received approval")
		return nil, errors.New("opaque transport")
	})
	fixture.check(t, decision, "")
	fixture.check(t, testTeamMailPreview, "")
	if fixture.posts.Load() != 0 {
		t.Fatal("an unpinned transport submitted the change")
	}
}
