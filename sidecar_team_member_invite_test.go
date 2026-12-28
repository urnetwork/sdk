//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const testTeamInviteApiHost = "team-invite-api.example"
const testTeamInviteEmail = "invitee@team.example"
const testTeamInviteRequest = `{"email":"` + testTeamInviteEmail + `"}`

// The public method uses a real native strategy with one in-process route.
type testTeamInviteWire struct {
	api        *Api
	jwt        string
	discovered atomic.Bool
	posts      atomic.Int32
	gets       atomic.Int32
}

// The only dial is mapped to the fixture listener. Cold route discovery may
// read /hello without an Authorization header before the mutation is admitted.
func newTestTeamInviteWire(t *testing.T, ctx context.Context, owner *testTeamEnrolledOwner,
	beforeMutationDial func(context.Context) error, reply func(http.ResponseWriter, string),
) *testTeamInviteWire {
	t.Helper()
	wire := &testTeamInviteWire{jwt: owner.sign(gojwt.MapClaims{})}
	server := httptest.NewTestServer(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet && request.URL.Path == "/hello" {
			if request.Header.Get("Authorization") != "" {
				t.Error("discovery carried the person credential")
			}
			wire.discovered.Store(true)
			return
		}
		if request.Method != http.MethodPost || request.URL.Path != "/network/member-invite" {
			wire.gets.Add(1)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		wire.posts.Add(1)
		var body map[string]any
		err := json.NewDecoder(request.Body).Decode(&body)
		if err != nil || len(body) != 3 || body["email"] != testTeamInviteEmail || body["role"] != "member" ||
			body["expire_days"] != float64(defaultSidecarTeamSettings().InviteDefaultExpireDays) ||
			request.Header.Get("Authorization") != "Bearer "+wire.jwt || request.Header.Get(connect.ClientInfoHeader) == "" {
			t.Error("the invite sent an unexpected body, credential, or metadata")
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		reply(writer, wire.jwt)
	}))
	// Connect uses its own native dialer, so start the real loopback listener.
	server.Start()
	loopback, ok := server.Listener.Addr().(*net.TCPAddr)
	if !ok || !loopback.IP.IsLoopback() {
		t.Fatal("the Team invite fixture needs a loopback listener")
	}
	loopbackAddress := loopback.String()
	settings := connect.DefaultClientStrategySettings()
	settings.Log = connect.NewNoopLogger()
	settings.EnableResilient = false
	settings.ConnectSettings.DialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			if address != testTeamInviteApiHost+":80" {
				return nil, errors.New("the Team invite fixture refuses that destination")
			}
			if wire.discovered.Load() && beforeMutationDial != nil {
				if err := beforeMutationDial(ctx); err != nil {
					return nil, err
				}
			}
			dialer := net.Dialer{}
			return dialer.DialContext(ctx, network, loopbackAddress)
		},
	}
	strategy := connect.NewDirectClientStrategy(ctx, settings, 0)
	t.Cleanup(strategy.Close)
	wire.api = newApi(ctx, strategy, "http://"+testTeamInviteApiHost)
	t.Cleanup(func() { testingCloseAndJoin(t, "Team invite API", wire.api) })
	// Keep scheduled credential observers out of these scope interleavings.
	// The fixture still publishes and rejects real API and LocalState credentials.
	wire.api.tokenManager.Close()
	testingAwaitAuthBoundary(t, wire.api.tokenManager.done)
	wire.api.networkRenewer = nil
	wire.api.SetByJwt(wire.jwt)
	wire.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		wire.gets.Add(1)
		return nil, errors.New("the invite attempted a Team read")
	})
	return wire
}

// WaitStanding can return before the follower announces that the replica is
// ready, and that announcement ends a scope captured before it. A read that
// makes no check again can meet a busy proof lock as well. Start the aggregate
// reader first and require the same signed scope to remain current over a
// local read interval. Only the local proof can repeat. Each invitation is
// dispatched once.
func awaitTestTeamInviteScope(t *testing.T, ctx context.Context, owner *testTeamEnrolledOwner) {
	t.Helper()
	owner.local.Team()
	core := owner.local.Core()
	for range testTeamEnrolledReadAttempts {
		replica, changed := core.WatchMemberReplica()
		scope, err := core.CaptureMemberTeamScope(ctx, owner.memberId)
		if err != nil && !errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
			t.Fatal("the fixture could not capture the enrolled Owner's signed member scope")
		}
		select {
		case <-ctx.Done():
			t.Fatal("the enrolled Owner's scope did not become ready")
		case <-time.After(testTeamEnrolledReadPause):
		}
		if err == nil && replica != nil && testTeamInviteScopeStable(changed, scope.Current) {
			return
		}
	}
	t.Fatal("the enrolled Owner's signed member scope did not settle")
}

// Current refuses a busy or superseded signed scope. The replica can also
// announce readiness without invalidating a scope captured just before it.
func testTeamInviteScopeStable(changed <-chan struct{}, current func() bool) bool {
	select {
	case <-changed:
		return false
	default:
		return current()
	}
}

func TestSidecarTeamMemberInviteRequiresStableScope(t *testing.T) {
	changed := make(chan struct{})
	current := func() bool { return true }
	if !testTeamInviteScopeStable(changed, current) {
		t.Fatal("a stable signed scope was refused")
	}
	if testTeamInviteScopeStable(changed, func() bool { return false }) {
		t.Fatal("the initial successful capture outlived a busy or superseded scope")
	}
	close(changed)
	if testTeamInviteScopeStable(changed, current) {
		t.Fatal("a later replica wake did not require a new capture")
	}
}

func testTeamInviteReceipt(t *testing.T) (sidecar.Id, string, []byte) {
	t.Helper()
	inviteId := sidecar.NewId()
	encoding := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	bearer := "ur-invite-" + encoding.EncodeToString(inviteId.Bytes()) + "-" + encoding.EncodeToString(bytes.Repeat([]byte{0x39}, 32))
	body, err := json.Marshal(map[string]any{
		"invite_id": inviteId.String(), "invite_bearer": bearer, "expire_time": time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal("the fixture could not make its invite reply")
	}
	return inviteId, bearer, body
}

// The enrolled owner signs an ordinary member admission. The native follower
// verifies and applies it from the fixture's existing projection transport.
func advanceTestTeamInviteHead(t *testing.T, ctx context.Context, owner *testTeamEnrolledOwner) {
	t.Helper()
	core := owner.local.Core()
	client := core.ConfigFollower().Client()
	if client == nil || client.Pin().GetVersion() != 1 {
		t.Fatal("the fixture did not hold its initial verified config")
	}
	previous := client.Pin()
	now := time.Now()
	memberId := sidecar.NewId()
	nonce := sidecar.NewId()
	body, err := proto.Marshal(&protocol.MemberAdmit{
		Header: &bridge.StatementHeader{
			NetworkId: owner.wire.networkId.Bytes(), At: previous, Nonce: nonce.Bytes(), NotAfterMs: now.Add(time.Hour).UnixMilli(),
		},
		MemberId: memberId.Bytes(), Role: bridge.MemberRole_MEMBER_ROLE_MEMBER,
	})
	if err != nil {
		t.Fatal("the member update could not be encoded")
	}
	signedType := bridge.SignedType_SIGNED_MEMBER_ADMIT
	purpose, ok := sidecar.ConfigStatementPurpose(signedType)
	if !ok {
		t.Fatal("the member update has no config signing purpose")
	}
	signed, err := core.Sign(purpose, signedType, body, nil)
	if err != nil {
		t.Fatal("the enrolled owner could not sign the member update")
	}
	signedBytes, err := proto.Marshal(signed)
	if err != nil {
		t.Fatal("the signed member update could not be encoded")
	}
	entry := &bridge.AuthEntry{
		NetworkId: owner.wire.networkId.Bytes(), N: previous.GetVersion() + 1, PrevChain: previous.GetChain(),
		TimeMs: now.UnixMilli(), Kind: bridge.AuthEntryKindStatement, Body: signedBytes,
	}
	entryBytes, err := proto.Marshal(entry)
	if err != nil {
		t.Fatal("the config entry could not be encoded")
	}
	chain, err := bridge.AuthChainDigest(entry.GetN(), entry.GetPrevChain(), entry.GetKind(), entry.GetTimeMs(), entry.GetBody())
	if err != nil {
		t.Fatal("the config entry could not be chained")
	}
	tail, err := json.Marshal(map[string]any{
		"entries": [][]byte{entryBytes}, "tip": map[string]any{"n": entry.GetN(), "chain": chain[:]},
	})
	if err != nil {
		t.Fatal("the projected config could not be encoded")
	}
	next := *owner.wire.config.Load()
	next.tail = tail
	owner.wire.config.Store(&next)
	state, err := client.WaitForPin(ctx, entry.GetN())
	if err != nil || state == nil || !proto.Equal(state.Pin(), &bridge.AuthPin{Version: entry.GetN(), Chain: chain[:]}) ||
		state.Member(memberId).GetRole() != bridge.MemberRole_MEMBER_ROLE_MEMBER {
		t.Fatal("the native config did not apply the signed member update")
	}
}

// An observer that records aggregate Team state publications synchronously.
type testTeamInviteListener struct {
	changes atomic.Int32
}

func (self *testTeamInviteListener) OnTeamChanged() {
	self.changes.Add(1)
}

func startTestTeamInvite(team *SidecarTeam, api *Api, memberId string) <-chan testTeamPageReply {
	done := make(chan testTeamPageReply, 1)
	go func() {
		answer, err := team.InviteForMemberWithApi(api, memberId, testTeamInviteRequest)
		done <- testTeamPageReply{data: answer, err: err}
	}()
	return done
}

// Whether an invitation startTestTeamInvite started waits for a lock in the core as it keeps the invite. That is before
// the reply's own check, and in the core's own wait, which makes no check again.
func testTeamInviteWaitsToBeKept() bool {
	for stack := range captureGoroutineStacks() {
		if strings.Contains(stack, "(*Sidecar).KeepMemberInvite") && strings.Contains(stack, "(*Mutex).lockSlow") &&
			strings.Contains(stack, "startTestTeamInvite") {
			return true
		}
	}
	return false
}

func testTeamInviteAnswer(t *testing.T, result string, err error, hidden ...string) sidecarTeamInviteAnswer {
	t.Helper()
	var answer sidecarTeamInviteAnswer
	if err != nil || json.Unmarshal([]byte(result), &answer) != nil || !strings.Contains(result, `"fragment":`) || answer.Fragment != answer.Ok {
		t.Fatal("the facade did not return its public invite shape")
	}
	for _, value := range hidden {
		if strings.Contains(result, value) {
			t.Fatal("a public invite reply carried private input")
		}
	}
	return answer
}

func TestSidecarTeamMemberInvitePublishesOneVerifiedReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	inviteId, bearer, response := testTeamInviteReceipt(t)
	wire := newTestTeamInviteWire(t, ctx, owner, nil, func(writer http.ResponseWriter, _ string) {
		writer.Write(response)
	})
	backTestTeamEnrolledApi(t, wire.api, wire.jwt)

	aggregate := newApi(ctx, nil, "https://aggregate-team.example")
	t.Cleanup(func() { testingCloseAndJoin(t, "aggregate Team API", aggregate) })
	aggregate.SetByJwt(wire.jwt)
	var aggregateRequests atomic.Int32
	aggregate.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		aggregateRequests.Add(1)
		return nil, errors.New("unexpected aggregate Team read")
	})
	aggregate.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		aggregateRequests.Add(1)
		return nil, errors.New("unexpected aggregate Team write")
	})
	// Register the ordinary controller without running its refresh loop so
	// that a refresh scheduled by the invite stays observable in its queue.
	owner.local.stateLock.Lock()
	if owner.local.team != nil {
		owner.local.stateLock.Unlock()
		t.Fatal("the enrollment fixture started an aggregate Team reader")
	}
	team := newSidecarTeamWith(owner.local.ctx, sidecarTeamCoreOfWithLock(owner.local), nil, defaultSidecarTeamSettings(), time.After, time.Now)
	team.owner = owner.local
	owner.local.team = team
	owner.local.stateLock.Unlock()
	team.SetApi(aggregate)
	listener := &testTeamInviteListener{}
	sub := team.AddListener(listener)
	defer sub.Close()
	select {
	case <-team.wake:
	default:
		t.Fatal("the aggregate refresh fixture did not observe its setup wake")
	}

	before, _ := team.State()
	awaitTestTeamInviteScope(t, ctx, owner)
	data, err := owner.local.Team().InviteForMemberWithApi(wire.api, owner.memberId.String(), testTeamInviteRequest)
	answer := testTeamInviteAnswer(t, data, err, wire.jwt, owner.wire.clientJwt)
	if !answer.Ok || answer.InviteId == nil || answer.InviteId.String() != inviteId.String() || !strings.HasPrefix(answer.Invite, bearer+"#") || answer.ExpireMillis <= 0 {
		t.Fatalf("the verified Owner did not receive the one-time receipt, code %q", answer.Code)
	}
	kept, err := owner.local.Core().MemberInvites()
	if err != nil || len(kept) != 1 || kept[0].InviteId != inviteId || kept[0].Email != testTeamInviteEmail || kept[0].Role != bridge.MemberRole_MEMBER_ROLE_MEMBER {
		t.Fatalf("the device keeps %+v, %v", kept, err)
	}
	after, _ := team.State()
	select {
	case <-team.wake:
		t.Fatal("the public invite scheduled an aggregate refresh")
	default:
	}
	if wire.posts.Load() != 1 || wire.gets.Load() != 0 || aggregateRequests.Load() != 0 || listener.changes.Load() != 0 ||
		before != after || strings.Contains(after, bearer) || team.currentApi() != aggregate {
		t.Fatal("the invite replayed, populated Team state, or issued an aggregate read")
	}
}

func TestSidecarTeamMemberInviteRefusesForeignOrOpaqueScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	wire := newTestTeamInviteWire(t, ctx, owner, nil, func(http.ResponseWriter, string) {
		t.Error("an ineligible scope reached the invite route")
	})
	team := owner.local.Team()
	awaitTestTeamInviteScope(t, ctx, owner)
	foreignMember, foreignNetwork := sidecar.NewId().String(), sidecar.NewId().String()
	for _, row := range []struct{ jwt, member, code string }{
		{jwt: wire.jwt, member: foreignMember, code: sidecarTeamCodeWrongMember},
		{jwt: teamTestNetworkJwt(t, foreignNetwork, owner.memberId.String()), member: owner.memberId.String(), code: sidecarTeamCodeWrongNetwork},
		{jwt: owner.sign(gojwt.MapClaims{"api_key_id": sidecar.NewId().String()}), member: owner.memberId.String(), code: sidecarTeamCodeCredential},
	} {
		wire.api.SetByJwt(row.jwt)
		data, err := team.InviteForMemberWithApi(wire.api, row.member, testTeamInviteRequest)
		if answer := testTeamInviteAnswer(t, data, err, row.jwt); answer.Ok || answer.Code != row.code {
			t.Fatalf("an ineligible scope answered %q instead of %q", answer.Code, row.code)
		}
	}
	wire.api.SetByJwt(wire.jwt)
	wire.api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		wire.posts.Add(1)
		return nil, errors.New("the opaque transport must stay unused")
	})
	data, err := team.InviteForMemberWithApi(wire.api, owner.memberId.String(), testTeamInviteRequest)
	if answer := testTeamInviteAnswer(t, data, err, wire.jwt); answer.Ok || answer.Code != sidecarTeamCodeUnavailable ||
		wire.posts.Load() != 0 || wire.gets.Load() != 0 || team.currentApi() != nil {
		t.Fatal("an incompatible installed transport reached Team I/O")
	}
}

func TestSidecarTeamMemberInviteFencesTheSelectedConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	entered, resume := make(chan struct{}), make(chan struct{})
	enter := sync.OnceFunc(func() { close(entered) })
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	wire := newTestTeamInviteWire(t, ctx, owner, func(ctx context.Context) error {
		enter()
		select {
		case <-resume:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, func(http.ResponseWriter, string) { t.Error("the superseded POST reached the invite route") })
	team := owner.local.Team()
	awaitTestTeamInviteScope(t, ctx, owner)
	done := startTestTeamInvite(team, wire.api, owner.memberId.String())
	select {
	case <-entered:
	case reply := <-done:
		answer := testTeamInviteAnswer(t, reply.data, reply.err, wire.jwt)
		t.Fatalf("the invite answered %q before its connection barrier", answer.Code)
	case <-ctx.Done():
		t.Fatal("the fixture did not reach the selected dial")
	}
	wire.api.setHttpPostRaw(nil)
	release()
	reply := awaitTestSidecarCloseValue(t, done)
	if answer := testTeamInviteAnswer(t, reply.data, reply.err, wire.jwt); answer.Ok || answer.Code != sidecarTeamCodeSessionChanged ||
		wire.posts.Load() != 0 || wire.gets.Load() != 0 {
		t.Fatal("a default-to-default publication did not fence transport admission")
	}
}

func TestSidecarTeamMemberInviteFencesHeldResults(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	_, bearer, response := testTeamInviteReceipt(t)
	for _, change := range []string{"credential", "store", "post", "close API", "signed head", "close owner"} {
		func() {
			entered, resume := make(chan struct{}), make(chan struct{})
			enter := sync.OnceFunc(func() { close(entered) })
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			wire := newTestTeamInviteWire(t, ctx, owner, nil, func(writer http.ResponseWriter, _ string) {
				enter()
				<-resume
				if change == "credential" {
					writer.WriteHeader(http.StatusUnauthorized)
					return
				}
				writer.Write(response)
			})
			store := backTestTeamEnrolledApi(t, wire.api, wire.jwt)
			awaitTestTeamInviteScope(t, ctx, owner)
			done := startTestTeamInvite(owner.local.Team(), wire.api, owner.memberId.String())
			select {
			case <-entered:
			case reply := <-done:
				answer := testTeamInviteAnswer(t, reply.data, reply.err, wire.jwt, bearer)
				t.Fatalf("%s answered %q before the result barrier (hello=%t, posts=%d)", change, answer.Code, wire.discovered.Load(), wire.posts.Load())
			case <-ctx.Done():
				t.Fatalf("%s did not receive an admitted mutation", change)
			}
			want := sidecarTeamCodeSessionChanged
			switch change {
			case "credential":
				wire.api.SetByJwt(wire.jwt)
			case "store":
				if err := store.SetByJwt(wire.jwt); err != nil {
					t.Fatal("the store could not install its replacement sign-in")
				}
			case "post":
				wire.api.setHttpPostRaw(nil)
			case "close API":
				wire.api.Close()
				want = sidecarTeamCodeClosed
			case "signed head":
				advanceTestTeamInviteHead(t, ctx, owner)
			case "close owner":
				owner.local.Close()
				want = sidecarTeamCodeClosed
			}
			release()
			reply := awaitTestSidecarCloseValue(t, done)
			if answer := testTeamInviteAnswer(t, reply.data, reply.err, wire.jwt, bearer); answer.Ok || answer.Code != want ||
				wire.posts.Load() != 1 || wire.gets.Load() != 0 || !wire.api.HasNetworkCredential() || store.GetByJwt() != wire.jwt {
				t.Fatalf("%s published a retired result or retired the replacement credential", change)
			}
		}()
	}
}

// Other work that holds a lock the invitation's checks read says nothing of the person who invites: here a write of
// sidecar.json under the instance's operation lock, then a read of the sign-in by the Api's own worker. The invitation
// makes the check again wherever it met the lock: before anything is sent, at the connection its one POST goes over, and
// with the reply here, where a refusal would lose the only receipt. A device keeps the invite before it is given, so with
// the reply here a write of sidecar.json is waited out by the core that keeps it.
func TestSidecarTeamMemberInviteOutwaitsOtherWork(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	var gate *testTeamKeychainGate
	owner := newTestTeamEnrolledOwner(t, ctx, func(stateDir string) sidecar.SidecarStoreBackend {
		gate = newTestTeamKeychainGate(t, stateDir)
		return gate
	})
	inviteId, bearer, response := testTeamInviteReceipt(t)
	team := owner.local.Team()
	unsettled := make(chan struct{}, 1)
	team.testingInviteCheckUnsettled = func() {
		select {
		case unsettled <- struct{}{}:
		default:
		}
	}
	for _, test := range []struct{ work, stage string }{
		{"sidecar.json", "capture"}, {"sidecar.json", "connection"}, {"sidecar.json", "reply"},
		{"sign-in", "capture"}, {"sign-in", "connection"}, {"sign-in", "reply"},
	} {
		func() {
			entered, resume := make(chan struct{}), make(chan struct{})
			enter := sync.OnceFunc(func() { close(entered) })
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			pause := func(ctx context.Context, stage string) error {
				if stage != test.stage {
					return nil
				}
				enter()
				select {
				case <-resume:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			wire := newTestTeamInviteWire(t, ctx, owner, func(ctx context.Context) error {
				return pause(ctx, "connection")
			}, func(writer http.ResponseWriter, _ string) {
				if pause(ctx, "reply") == nil {
					writer.Write(response)
				}
			})
			backTestTeamEnrolledApi(t, wire.api, wire.jwt)
			awaitTestTeamInviteScope(t, ctx, owner)
			// begins the other work and answers what ends it, safe to call again
			begin := func() func() {
				if test.work == "sign-in" {
					wire.api.mutex.Lock()
					return sync.OnceFunc(wire.api.mutex.Unlock)
				}
				return gate.holdCommit(t, ctx, "sidecar.json", owner.local.instance.AcceptRestored)
			}
			end := func() {}
			defer func() { end() }()
			var done <-chan testTeamPageReply
			if test.stage == "capture" {
				end = begin()
				done = startTestTeamInvite(team, wire.api, owner.memberId.String())
			} else {
				done = startTestTeamInvite(team, wire.api, owner.memberId.String())
				select {
				case <-entered:
				case reply := <-done:
					answer := testTeamInviteAnswer(t, reply.data, reply.err, wire.jwt)
					t.Fatalf("the invite answered %q before its %s", answer.Code, test.stage)
				case <-ctx.Done():
					t.Fatalf("the invite never reached its %s", test.stage)
				}
				end = begin()
				// what the invitation met before this stage
				select {
				case <-unsettled:
				default:
				}
				release()
			}
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			for waits := false; !waits; {
				select {
				case <-unsettled:
					waits = true
				case reply := <-done:
					answer := testTeamInviteAnswer(t, reply.data, reply.err, wire.jwt)
					t.Fatalf("the invite answered %q at its %s while the %s was held (posts=%d)", answer.Code, test.stage, test.work, wire.posts.Load())
				case <-ctx.Done():
					t.Fatalf("the invite's %s met no lock while the %s was held", test.stage, test.work)
				case <-tick.C:
					waits = testTeamInviteWaitsToBeKept()
				}
			}
			end()
			reply := awaitTestSidecarCloseValue(t, done)
			answer := testTeamInviteAnswer(t, reply.data, reply.err, wire.jwt)
			// the receipt's bearer with this device's own part, which the device keeps too
			if !answer.Ok || answer.InviteId == nil || answer.InviteId.String() != inviteId.String() || !strings.HasPrefix(answer.Invite, bearer+"#") ||
				wire.posts.Load() != 1 || wire.gets.Load() != 0 {
				t.Fatalf("with the %s held at its %s the invite answered %q, not its one receipt (posts=%d)", test.work, test.stage, answer.Code, wire.posts.Load())
			}
			select {
			case <-unsettled:
			default:
			}
		}()
	}
}

func TestSidecarTeamMemberInviteClassifiesCurrentVerdicts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	_, bearer, response := testTeamInviteReceipt(t)
	for _, test := range []struct {
		label   string
		status  int
		code    string
		ends    bool
		replace bool
	}{
		{label: "role", status: http.StatusForbidden, code: sidecarTeamCodeRole},
		{label: "limited sign-in", status: http.StatusForbidden, code: sidecarTeamCodeSignInAgain},
		{label: "gateway", status: http.StatusBadGateway, code: sidecarTeamCodeAmbiguous},
		{label: "missing bearer", code: sidecarTeamCodeAmbiguous},
		{label: "escaped reflection", code: sidecarTeamCodeAmbiguous},
		{label: "incomplete", status: http.StatusUnauthorized, code: sidecarTeamCodeAmbiguous},
		{label: "current rejection", status: http.StatusUnauthorized, code: sidecarTeamCodeSignedOut, ends: true},
		{label: "rejection callback republishes POST", status: http.StatusUnauthorized, code: sidecarTeamCodeSessionChanged, ends: true, replace: true},
	} {
		wire := newTestTeamInviteWire(t, ctx, owner, nil, func(writer http.ResponseWriter, jwt string) {
			if test.label == "incomplete" {
				writer.Header().Set("Content-Length", "256")
			}
			if test.status != 0 {
				writer.WriteHeader(test.status)
			}
			switch test.label {
			case "escaped reflection":
				reflected := strings.ReplaceAll(jwt, ".", `\u002e`)
				writer.Write(response[:len(response)-1])
				io.WriteString(writer, `,"extra":"`+reflected+`"}`)
			case "limited sign-in":
				io.WriteString(writer, `{"error":"Sign in again to do this.","code":"sign_in_again"}`)
			default:
				io.WriteString(writer, `{}`)
			}
		})
		store := backTestTeamEnrolledApi(t, wire.api, wire.jwt)
		if test.replace {
			wire.api.AddAuthLogoutListener(authLogoutListenerFunc(func() { wire.api.setHttpPostRaw(nil) }))
		}
		awaitTestTeamInviteScope(t, ctx, owner)
		data, err := owner.local.Team().InviteForMemberWithApi(wire.api, owner.memberId.String(), testTeamInviteRequest)
		if answer := testTeamInviteAnswer(t, data, err, wire.jwt, bearer); answer.Ok || answer.Code != test.code ||
			wire.posts.Load() != 1 || wire.gets.Load() != 0 || wire.api.HasNetworkCredential() == test.ends || (store.GetByJwt() == "") != test.ends {
			t.Fatalf("%s answered %q or changed the credential unexpectedly (hello=%t, posts=%d)", test.label, answer.Code, wire.discovered.Load(), wire.posts.Load())
		}
	}
}

func TestSidecarTeamMemberInviteAllowsOnlySignedOwnerAndAdmin(t *testing.T) {
	for _, role := range []bridge.MemberRole{
		bridge.MemberRole_MEMBER_ROLE_OWNER, bridge.MemberRole_MEMBER_ROLE_ADMIN, bridge.MemberRole_MEMBER_ROLE_NETWORK_ADMIN,
		bridge.MemberRole_MEMBER_ROLE_IT_ADMIN, bridge.MemberRole_MEMBER_ROLE_BILLING_ADMIN, bridge.MemberRole_MEMBER_ROLE_AUDITOR,
		bridge.MemberRole_MEMBER_ROLE_MEMBER, bridge.MemberRole_MEMBER_ROLE_UNSPECIFIED,
	} {
		want := role == bridge.MemberRole_MEMBER_ROLE_OWNER || role == bridge.MemberRole_MEMBER_ROLE_ADMIN
		if teamMemberInviteRoleAllowed(role, false) || teamMemberInviteRoleAllowed(role, true) != want {
			t.Fatalf("unexpected invite permission for signed role %s", role)
		}
	}
}
