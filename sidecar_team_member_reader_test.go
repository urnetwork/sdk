//go:build !ios_extension && !sidecar_http && !js

// Exercise member page admission and publication with a native owner and a controlled transport.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// This fixture isolates SDK publication from Core, whose signed config and enrollment have their own tests.
type testTeamPageConfig struct {
	network sidecar.Id
	member  sidecar.Id
}

func (self *testTeamPageConfig) NetworkId() sidecar.Id { return self.network }
func (self *testTeamPageConfig) Current() bool         { return true }
func (self *testTeamPageConfig) MemberRole(member sidecar.Id) (bridge.MemberRole, bool) {
	return bridge.MemberRole_MEMBER_ROLE_OWNER, member == self.member
}

// An actual SDK owner and API, with the network transport installed by each test.
type testTeamPageRead struct {
	t     *testing.T
	owner *Sidecar
	api   *Api
	jwt   string
}

// Keep the real sign-in and rejection paths without scheduled credential reads.
func newTestTeamPageRead(t *testing.T) *testTeamPageRead {
	t.Helper()
	settings := DefaultSidecarSettings()
	settings.Instance, settings.HostClass = "team-page", SidecarHostClassIos
	owner := newTestSidecarWorld(t).openWith(t, settings, &sidecarLocalOptions{
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	// Even a dormant token worker reads the credential after sign-in. Join it
	// before that wake so only the test can contend with the nonblocking capture.
	api.tokenManager.Close()
	testingAwaitAuthBoundary(t, api.tokenManager.done)
	api.networkRenewer = nil
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		return nil, errors.New("the fixture has no POST transport")
	})
	jwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	api.SetByJwt(jwt)
	return &testTeamPageRead{t: t, owner: owner, api: api, jwt: jwt}
}

// Captures the real API and SDK owner after installing a fixture transport.
func (self *testTeamPageRead) capture() *sidecarTeamMemberRead {
	self.t.Helper()
	credential := sidecarTeamCredentialOf(self.jwt)
	read := &sidecarTeamMemberRead{
		team: self.owner.Team(), local: self.owner.Core(), credential: credential,
		config: &testTeamPageConfig{network: sidecar.Id(credential.networkId.id), member: sidecar.Id(credential.memberId.id)},
	}
	if !read.captureApi(self.api) {
		self.t.Fatal("the fixture could not capture its API")
	}
	return read
}

// Puts the synthetic network credential in a real temporary LocalState.
func (self *testTeamPageRead) backCredential() *LocalState {
	self.t.Helper()
	store := newLocalState(self.t.Context(), self.t.TempDir())
	self.t.Cleanup(store.Close)
	if err := store.SetByJwt(self.jwt); err != nil {
		self.t.Fatal(err)
	}
	self.api.SetNetworkCredentialStore(store)
	return store
}

// Parses the public page shape and ensures that it has no credential text.
func (self *testTeamPageRead) answer(data string, err error) sidecarTeamMembersAnswer {
	self.t.Helper()
	if err != nil || strings.Contains(data, self.jwt) {
		self.t.Fatal("unsafe or failed team read")
	}
	var answer sidecarTeamMembersAnswer
	if err := json.Unmarshal([]byte(data), &answer); err != nil {
		self.t.Fatal(err)
	}
	return answer
}

// One blocked SDK read, delivered once the test releases its transport.
type testTeamPageReply struct {
	data string
	err  error
}

func runTestTeamPageRead(read *sidecarTeamMemberRead, ctx context.Context) <-chan testTeamPageReply {
	result := make(chan testTeamPageReply, 1)
	go func() {
		data, err := read.page(ctx, "")
		result <- testTeamPageReply{data: data, err: err}
	}()
	return result
}

// Waits on an observed call frame at a deliberately held fixture mutex.
func awaitTestTeamPageLock(t *testing.T, frame string, finished <-chan testTeamPageReply) {
	t.Helper()
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		for stack := range captureGoroutineStacks() {
			if strings.Contains(stack, frame) && strings.Contains(stack, "(*Mutex).lockSlow") &&
				strings.Contains(stack, t.Name()+".func") {
				return
			}
		}
		select {
		case <-finished:
			t.Fatal("the scoped read bypassed the held lock")
		case <-wait.Done():
			t.Fatalf("the read did not wait at %s", frame)
		case <-tick.C:
		}
	}
}

// A busy credential refuses capture immediately. Once free, the read must reject the missing network.
func TestSidecarTeamMemberReadRequiresVerifiedLocalOwner(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	select {
	case <-fixture.api.tokenManager.done:
	default:
		t.Fatal("the credential worker can still contend with member capture")
	}
	var sends atomic.Int32
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		sends.Add(1)
		return []byte("{}"), nil
	})
	fixture.api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		sends.Add(1)
		return nil, errors.New("unexpected write")
	})
	team := fixture.owner.Team()
	target := fixture.api.captureNetworkTarget()
	requireRefusal := func(answer sidecarTeamMembersAnswer, wantCode string) {
		t.Helper()
		installed := team.currentApi() != nil
		intact := fixture.api.captureNetworkTarget() == target && fixture.api.GetByJwt() == fixture.jwt
		if answer.Ok || answer.Code != wantCode || installed || !intact || sends.Load() != 0 {
			t.Fatalf("want %q, got ok=%t code=%q installed=%t credential intact=%t sends=%d",
				wantCode, answer.Ok, answer.Code, installed, intact, sends.Load())
		}
	}
	// Release before joining even if capture regresses to a blocking lock.
	busy := func() testTeamPageReply {
		t.Helper()
		done := make(chan struct{})
		var reply testTeamPageReply
		fixture.api.mutex.Lock()
		defer func() {
			fixture.api.mutex.Unlock()
			testingAwaitAuthBoundary(t, done)
		}()
		go func() {
			defer close(done)
			reply.data, reply.err = team.MembersForMemberWithApi(fixture.api, teamTestMemberId, "")
		}()
		select {
		case <-done:
			return reply
		case <-time.After(testSidecarTimeout):
			t.Fatal("the member read waited for a busy credential")
			return testTeamPageReply{}
		}
	}()
	requireRefusal(fixture.answer(busy.data, busy.err), sidecarTeamCodeSessionChanged)
	answer := fixture.answer(team.MembersForMemberWithApi(fixture.api, teamTestMemberId, ""))
	requireRefusal(answer, sidecarTeamCodeWrongNetwork)
}

// Closing the original store cancels the request context used for native capture.
func TestSidecarTeamMemberReadCancelsCaptureOnStoreClose(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	store := fixture.backCredential()
	read := fixture.capture()
	ctx, cancel := read.team.memberReadContext(fixture.api)
	defer cancel()
	deadline, bounded := ctx.Deadline()
	if !bounded || deadline.IsZero() || read.session.target.store != store {
		t.Fatal("the capture did not retain its original store and request deadline")
	}
	stop := read.cancelOnStoreClose(cancel)
	if stop == nil {
		t.Fatal("the request did not observe its captured store")
	}
	defer stop()
	store.Close()
	select {
	case <-ctx.Done():
	case <-t.Context().Done():
		t.Fatal("closing the captured store left the request running")
	}
	if !errors.Is(ctx.Err(), context.Canceled) || fixture.api.ctx.Err() != nil || read.team.ctx.Err() != nil {
		t.Fatal("the read survived the store's lifetime or canceled an unrelated owner")
	}
	lateCtx, lateCancel := read.team.memberReadContext(fixture.api)
	defer lateCancel()
	lateStop := read.cancelOnStoreClose(lateCancel)
	if lateStop == nil {
		t.Fatal("the request lost its captured store")
	}
	defer lateStop()
	if !errors.Is(lateCtx.Err(), context.Canceled) {
		t.Fatal("a store closed before registration did not cancel the request immediately")
	}
}

// The scoped GET keeps server ordering and projects only the exact signed row as the viewer.
func TestSidecarTeamMemberReadKeepsThePageScoped(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	calls := 0
	fixture.api.setHttpGetRaw(func(_ context.Context, requestUrl string, credential string) ([]byte, error) {
		calls++
		if requestUrl != teamMemberTestApiUrl+"/network/members?after="+teamTestOtherMemberId || credential != fixture.jwt {
			t.Error("the page changed route or captured credential")
		}
		return []byte(`{"members":[{"member_id":"` + teamTestOtherMemberId + `","role":"admin","me":true},` +
			`{"member_id":"` + teamTestMemberId + `","role":"member"}],"more":true}`), nil
	})
	read := fixture.capture()
	fixture.api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		t.Error("the scoped read reached POST")
		return nil, errors.New("unexpected POST")
	})
	ctx, cancel := read.team.memberReadContext(fixture.api)
	defer cancel()
	before, err := read.team.State()
	if err != nil {
		t.Fatal(err)
	}
	answer := fixture.answer(read.page(ctx, teamTestOtherMemberId))
	if !answer.Ok || !answer.More || len(answer.Members) != 2 || calls != 1 {
		t.Fatal("the reader did not return exactly one scoped page")
	}
	neighbor, viewer := answer.Members[0], answer.Members[1]
	if neighbor.Me || neighbor.RoleSigned || !viewer.Me || !viewer.RoleSigned || viewer.Role != "owner" || viewer.ServerRole != "member" {
		t.Fatal("the page used an incorrect viewer or signed role")
	}
	after, err := read.team.State()
	if err != nil || after != before || read.team.currentApi() != nil {
		t.Fatal("the per-call read changed the shared Team state")
	}
}

// A GET install retires the old page without changing the existing device-auth or network epochs.
func TestSidecarTeamMemberReadFencesSameByteReplacements(t *testing.T) {
	for _, test := range []struct {
		name         string
		replace      func(*testTeamPageRead, connect.HttpGetRawFunction)
		getOnly      bool
		unauthorized bool
	}{
		{name: "same-byte re-login", replace: func(f *testTeamPageRead, _ connect.HttpGetRawFunction) {
			f.api.SetByJwt(teamTestNetworkJwt(f.t, credentialTestNetworkId, teamTestOtherMemberId))
			f.api.SetByJwt(f.jwt)
		}},
		{name: "same GET reinstall", getOnly: true, replace: func(f *testTeamPageRead, get connect.HttpGetRawFunction) {
			f.api.setHttpGetRaw(get)
		}},
		{name: "GET default ABA", getOnly: true, replace: func(f *testTeamPageRead, get connect.HttpGetRawFunction) {
			f.api.setHttpGetRaw(nil)
			f.api.setHttpGetRaw(get)
		}},
		{name: "401 from replaced GET", getOnly: true, unauthorized: true, replace: func(f *testTeamPageRead, get connect.HttpGetRawFunction) {
			f.api.setHttpGetRaw(get)
		}},
	} {
		func() {
			fixture := newTestTeamPageRead(t)
			sent, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			logouts := 0
			fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts++ }))
			get := func(context.Context, string, string) ([]byte, error) {
				close(sent)
				<-resume
				if test.unauthorized {
					return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
				}
				return []byte(`{"members":[]}`), nil
			}
			fixture.api.setHttpGetRaw(get)
			read := fixture.capture()
			finished := runTestTeamPageRead(read, t.Context())
			awaitTestSidecarCloseValue(t, sent)
			test.replace(fixture, get)
			if test.getOnly {
				_, deviceEpoch := fixture.api.authCredentialSnapshot()
				if deviceEpoch != read.deviceEpoch || fixture.api.sessionCredentialGeneration() != read.session.target.generation {
					t.Fatalf("%s changed a credential epoch", test.name)
				}
			}
			release()
			reply := awaitTestSidecarCloseValue(t, finished)
			if answer := fixture.answer(reply.data, reply.err); answer.Ok || answer.Code != sidecarTeamCodeSessionChanged ||
				logouts != 0 || fixture.api.GetByJwt() != fixture.jwt {
				t.Fatalf("%s published a stale page or altered a successor credential", test.name)
			}
		}()
	}
}

// Closing the API returns independently of the captured GET and cancels its context.
func TestSidecarTeamMemberReadCancelsCapturedGetWithApi(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	started, canceled, resume := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	fixture.api.setHttpGetRaw(func(ctx context.Context, _ string, _ string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-resume
		return []byte(`{"members":[]}`), nil
	})
	read := fixture.capture()
	ctx, cancel := read.team.memberReadContext(fixture.api)
	defer cancel()
	finished := runTestTeamPageRead(read, ctx)
	awaitTestSidecarCloseValue(t, started)
	closeReturned := make(chan struct{})
	go func() {
		fixture.api.Close()
		close(closeReturned)
	}()
	awaitTestSidecarCloseValue(t, closeReturned)
	awaitTestSidecarCloseValue(t, canceled)
	release()
	reply := awaitTestSidecarCloseValue(t, finished)
	if answer := fixture.answer(reply.data, reply.err); answer.Ok || answer.Code != sidecarTeamCodeClosed {
		t.Fatal("a closed API published the held page")
	}
}

// The final dispatch check runs after the existing client-info lookup has waited for its API lock.
func TestSidecarTeamMemberReadFencesTheClientInfoWait(t *testing.T) {
	for _, change := range []string{"close API", "replace backing login", ""} {
		func() {
			fixture := newTestTeamPageRead(t)
			store := fixture.backCredential()
			calls := 0
			fixture.api.SetClientInfo(NewClientInfoWithDistribution("android", "1.2.3", ClientDistributionPlay))
			info := fixture.api.connectClientInfo()
			fixture.api.setHttpGetRaw(func(ctx context.Context, requestUrl string, credential string) ([]byte, error) {
				calls++
				if requestUrl != teamMemberTestApiUrl+"/network/members" || credential != fixture.jwt || connect.ClientInfoFromContext(ctx) != info {
					t.Error("the guarded GET changed the normal request")
				}
				return []byte(`{"members":[]}`), nil
			})
			read := fixture.capture()
			ctx, cancel := read.team.memberReadContext(fixture.api)
			defer cancel()
			if refusal := read.refusal(ctx, nil); refusal != nil {
				t.Fatal("the original read did not pass preflight")
			}
			fixture.api.mutex.Lock()
			unlock := sync.OnceFunc(fixture.api.mutex.Unlock)
			defer unlock()
			finished := make(chan testTeamPageReply, 1)
			go func() {
				data, err := fixture.api.teamMembersFor(ctx, "", read.guardedSession())
				finished <- testTeamPageReply{data: string(data), err: err}
			}()
			awaitTestTeamPageLock(t, "(*Api).GetClientInfo", finished)
			var want string
			switch change {
			case "close API":
				fixture.api.Close()
				want = sidecarTeamCodeClosed
			case "replace backing login":
				if err := store.SetByJwt(fixture.jwt); err != nil {
					t.Fatal(err)
				}
				want = sidecarTeamCodeSessionChanged
			}
			unlock()
			reply := awaitTestSidecarCloseValue(t, finished)
			var refused *teamMemberDispatchRefusal
			if want != "" {
				if !errors.As(reply.err, &refused) || refused.refusal.Code != want || calls != 0 {
					t.Fatal("a scope retired in the metadata wait reached the GET")
				}
			} else if reply.err != nil || calls != 1 {
				t.Fatal("an unchanged scope failed to dispatch through the original GET")
			}
		}()
	}
}

// A real SDK Close retires a reply before Team or Core cancellation has run.
func TestSidecarTeamMemberReadFencesEarlyOwnerClose(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		close(started)
		<-resume
		return []byte(`{"members":[]}`), nil
	})
	read := fixture.capture()
	finished := runTestTeamPageRead(read, t.Context())
	awaitTestSidecarCloseValue(t, started)
	finishClose := holdTestSidecarConnectionsClose(t, fixture.owner)
	defer finishClose()
	if read.team.ctx.Err() != nil {
		t.Fatal("the fixture did not retain the Team lifetime")
	}
	release()
	reply := awaitTestSidecarCloseValue(t, finished)
	if answer := fixture.answer(reply.data, reply.err); answer.Ok || answer.Code != sidecarTeamCodeClosed {
		t.Fatal("a publicly closed Sidecar published the held page")
	}
}

// Only the stock typed unauthorized verdict ends the current credential.
func TestSidecarTeamMemberReadKeepsConfirmedRejectionSemantics(t *testing.T) {
	unauthorized := &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	for _, test := range []struct {
		name      string
		err       error
		confirmed bool
	}{
		{name: "typed empty body", err: unauthorized, confirmed: true},
		{name: "all typed 401 leaves", err: errors.Join(unauthorized, unauthorized), confirmed: true},
		{name: "mixed leaves", err: errors.Join(unauthorized, context.DeadlineExceeded)},
		{name: "untyped text", err: errors.New("401 Unauthorized")},
	} {
		fixture := newTestTeamPageRead(t)
		store := fixture.backCredential()
		logouts := 0
		fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts++ }))
		fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return nil, test.err })
		read := fixture.capture()
		answer := fixture.answer(read.page(t.Context(), ""))
		if test.confirmed {
			if answer.Ok || answer.Code != sidecarTeamCodeSignedOut || logouts != 1 || fixture.api.GetByJwt() != "" || store.GetByJwt() != "" {
				t.Fatalf("%s did not preserve the confirmed rejection", test.name)
			}
		} else if answer.Ok || answer.Code != sidecarTeamCodeError || logouts != 0 || fixture.api.GetByJwt() != fixture.jwt || store.GetByJwt() != fixture.jwt {
			t.Fatalf("%s ended the credential", test.name)
		}
	}
}

// A closed scope waiting on LocalState never reaches its mutating loader.
func TestSidecarTeamMemberReadChecksBeforeTheAuthStoreLoader(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	store := fixture.backCredential()
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	logouts := 0
	fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts++ }))
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		close(started)
		<-resume
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	read := fixture.capture()
	path := store.authStatePath()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	finished := make(chan testTeamPageReply, 1)
	go func() {
		data, err := read.page(t.Context(), "")
		finished <- testTeamPageReply{data: data, err: err}
	}()
	awaitTestSidecarCloseValue(t, started)
	store.authStateLock.Lock()
	unlock := sync.OnceFunc(store.authStateLock.Unlock)
	defer unlock()
	release()
	awaitTestTeamPageLock(t, "(*Api).endNetworkCredentialWithCheck", finished)
	fixture.api.Close()
	unlock()
	reply := awaitTestSidecarCloseValue(t, finished)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("an already retired rejection entered the auth store's loader")
	}
	if answer := fixture.answer(reply.data, reply.err); answer.Ok || answer.Code != sidecarTeamCodeClosed ||
		logouts != 0 || fixture.api.GetByJwt() != fixture.jwt || store.GetByJwt() != fixture.jwt {
		t.Fatal("the closed scope changed the original credential")
	}
}

// A memory-only sealer can pause the already admitted loader while it opens the real envelope.
type testTeamPageSealer struct {
	*testLocalStateSealer
	armed   atomic.Bool
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (self *testTeamPageSealer) GetSealKey(name string) *LocalStateSealKey {
	if self.armed.Load() {
		self.once.Do(func() {
			close(self.entered)
			<-self.resume
		})
	}
	return self.testLocalStateSealer.GetSealKey(name)
}

// Closing during the admitted auth loader prevents the subsequent credential removal.
func TestSidecarTeamMemberReadChecksAgainAfterTheAuthStoreLoader(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	sealer := &testTeamPageSealer{testLocalStateSealer: newTestLocalStateSealer(), entered: make(chan struct{}), resume: make(chan struct{})}
	store := newLocalStateWithAuthSettings(t.Context(), t.TempDir(), newLocalAuthSettings(false, sealer))
	t.Cleanup(store.Close)
	if err := store.SetByJwt(fixture.jwt); err != nil {
		t.Fatal(err)
	}
	fixture.api.SetNetworkCredentialStore(store)
	logouts := 0
	fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts++ }))
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	read := fixture.capture()
	release := sync.OnceFunc(func() { close(sealer.resume) })
	defer release()
	sealer.armed.Store(true)
	finished := runTestTeamPageRead(read, t.Context())
	awaitTestSidecarCloseValue(t, sealer.entered)
	fixture.api.Close()
	release()
	reply := awaitTestSidecarCloseValue(t, finished)
	if answer := fixture.answer(reply.data, reply.err); answer.Ok || answer.Code != sidecarTeamCodeClosed ||
		logouts != 0 || fixture.api.GetByJwt() != fixture.jwt || store.GetByJwt() != fixture.jwt {
		t.Fatal("the scope retired during loading still rejected the credential")
	}
}

// An already accepted rejection cannot publish its acknowledgement over a callback's replacement.
func TestSidecarTeamMemberReadChecksThePostRejectionEpochs(t *testing.T) {
	for _, replaceCredential := range []bool{true, false} {
		fixture := newTestTeamPageRead(t)
		// Keep the live core, but give this read a separate controller without the refresh
		// goroutine. Contention on its owner's lock is a refusal before any logout.
		owner := &Sidecar{ctx: t.Context(), local: fixture.owner.Core()}
		owner.stateLock.Lock()
		owner.team = newSidecarTeamWith(owner.ctx, sidecarTeamCoreOfWithLock(owner), nil, defaultSidecarTeamSettings(), time.After, time.Now)
		owner.team.owner = owner
		owner.stateLock.Unlock()
		t.Cleanup(owner.team.close)
		fixture.owner = owner
		calls := 0
		fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			calls++
			return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
		})
		logouts := 0
		fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() {
			logouts++
			if replaceCredential {
				fixture.api.SetByJwt(fixture.jwt)
			} else {
				fixture.api.setHttpGetRaw(nil)
			}
		}))
		read := fixture.capture()
		// An occupied owner cannot admit even the GET. A refusal here must leave the
		// original credential, transport and rejection callback available for the real read.
		busy := func() sidecarTeamMembersAnswer {
			owner.stateLock.Lock()
			defer owner.stateLock.Unlock()
			return fixture.answer(read.page(t.Context(), ""))
		}()
		if busy.Ok || busy.Code != sidecarTeamCodeSessionChanged || calls != 0 || logouts != 0 || fixture.api.GetByJwt() != fixture.jwt {
			t.Fatal("a busy owner admitted the request or retired the credential")
		}
		answer := fixture.answer(read.page(t.Context(), ""))
		if answer.Ok || answer.Code != sidecarTeamCodeSessionChanged || calls != 1 || logouts != 1 {
			t.Fatalf("replacement credential %t returned ok=%t code=%q after %d GETs and %d logouts", replaceCredential, answer.Ok, answer.Code, calls, logouts)
		}
		if !replaceCredential && fixture.api.GetByJwt() != "" {
			t.Fatal("a replacement GET restored the rejected credential")
		}
		if replaceCredential && fixture.api.GetByJwt() != fixture.jwt {
			t.Fatal("an earlier rejection cleared the replacement")
		}
	}
}

// A backing login can retire the request while the API and GET installation remain unchanged.
func TestSidecarTeamMemberReadChecksTheBackingCredentialBeforeDispatch(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	store := fixture.backCredential()
	calls := 0
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		calls++
		return []byte(`{"members":[]}`), nil
	})
	original := fixture.capture()
	if err := store.SetByJwt(fixture.jwt); err != nil {
		t.Fatal(err)
	}
	path := store.authStatePath()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if answer := fixture.answer(original.page(t.Context(), "")); answer.Ok || answer.Code != sidecarTeamCodeSessionChanged || calls != 0 {
		t.Fatal("an explicit LocalState login left the old read able to dispatch")
	}
	current := fixture.capture()
	if answer := fixture.answer(current.page(t.Context(), "")); !answer.Ok || calls != 1 {
		t.Fatal("the current backing credential did not admit the fresh read")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("a Team read entered the auth store loader")
	}
	other := teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestMemberId)
	if err := store.SetByJwt(other); err != nil {
		t.Fatal(err)
	}
	fresh := &sidecarTeamMemberRead{}
	if fresh.captureApi(fixture.api) {
		t.Fatal("a fresh read captured an API credential the backing store had already replaced")
	}
}

// A held reply cannot outlive public LocalState-only logout, relogin or credential replacement.
func TestSidecarTeamMemberReadFencesLocalStateOnlyReplacement(t *testing.T) {
	for _, test := range []struct {
		name      string
		reject    bool
		logout    bool
		reinstall bool
		close     bool
	}{
		{name: "logout before page", logout: true},
		{name: "logout and same token login before typed rejection", reject: true, logout: true, reinstall: true},
		{name: "other token and back before typed rejection", reject: true, reinstall: true},
		{name: "closed store before typed rejection", reject: true, close: true},
	} {
		func() {
			fixture := newTestTeamPageRead(t)
			store := fixture.backCredential()
			started, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
				close(started)
				<-resume
				if test.reject {
					return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
				}
				return []byte(`{"members":[{"member_id":"` + teamTestOtherMemberId + `","email":"previous@example.test","role":"member"}]}`), nil
			})
			logouts := 0
			fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts++ }))
			read := fixture.capture()
			finished := runTestTeamPageRead(read, t.Context())
			awaitTestSidecarCloseValue(t, started)
			wantStored := fixture.jwt
			switch {
			case test.close:
				store.Close()
			case test.logout:
				if err := store.Logout(); err != nil {
					t.Fatal(err)
				}
				wantStored = ""
			default:
				other := teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestMemberId)
				if err := store.SetByJwt(other); err != nil {
					t.Fatal(err)
				}
			}
			if test.reinstall {
				if err := store.SetByJwt(fixture.jwt); err != nil {
					t.Fatal(err)
				}
				wantStored = fixture.jwt
			}
			storePath := store.authStatePath()
			if test.reject {
				if err := os.Chmod(storePath, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			release()
			reply := awaitTestSidecarCloseValue(t, finished)
			if test.reject {
				if info, err := os.Stat(storePath); err != nil || info.Mode().Perm() != 0o700 {
					t.Fatalf("%s entered the mutable auth loader", test.name)
				}
			}
			if answer := fixture.answer(reply.data, reply.err); answer.Ok || answer.Code != sidecarTeamCodeSessionChanged ||
				len(answer.Members) != 0 || logouts != 0 || fixture.api.GetByJwt() != fixture.jwt || store.GetByJwt() != wantStored {
				t.Fatalf("%s published or changed a retired sign-in", test.name)
			}
		}()
	}
}

// A LocalState login from the logout callback supersedes even an admitted rejection's receipt.
func TestSidecarTeamMemberReadPinsThePostRejectionStore(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	store := fixture.backCredential()
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	logouts := 0
	var restored error
	fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() {
		logouts++
		restored = store.SetByJwt(fixture.jwt)
	}))
	read := fixture.capture()
	answer := fixture.answer(read.page(t.Context(), ""))
	if answer.Ok || answer.Code != sidecarTeamCodeSessionChanged || logouts != 1 || restored != nil ||
		store.GetByJwt() != fixture.jwt || fixture.api.GetByJwt() != "" {
		t.Fatal("a store-only callback login did not supersede the old rejection receipt")
	}
}

// A failed stock load retires an observation even when the same backing token later reopens.
func TestSidecarTeamMemberReadRefusesAnUnknownCredentialObservation(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	sealer := newTestLocalStateSealer()
	store := newTestSealedLocalState(t, t.TempDir(), sealer, false)
	if err := store.SetByJwt(fixture.jwt); err != nil {
		t.Fatal(err)
	}
	fixture.api.SetNetworkCredentialStore(store)
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return []byte(`{"members":[]}`), nil
	})
	original := fixture.capture()
	sealer.setLocked(true)
	if _, err := store.GetAuthStateSnapshot(); !errors.Is(err, ErrLocalStateSealerLocked) {
		t.Fatal("the existing loader did not detect the locked test sealer")
	}
	fresh := &sidecarTeamMemberRead{}
	if fresh.captureApi(fixture.api) {
		t.Fatal("an unreadable backing credential admitted a fresh Team read")
	}
	sealer.setLocked(false)
	if _, err := store.GetAuthStateSnapshot(); err != nil {
		t.Fatal(err)
	}
	if answer := fixture.answer(original.page(t.Context(), "")); answer.Ok || answer.Code != sidecarTeamCodeSessionChanged {
		t.Fatal("reopening the same token restored a retired Team read")
	}
	current := fixture.capture()
	if answer := fixture.answer(current.page(t.Context(), "")); !answer.Ok {
		t.Fatal("the reopened credential did not admit a new Team read")
	}
}

// The stock device cleanup and separate-session account notice remain tied to an admitted rejection.
func TestSidecarTeamMemberReadKeepsDeviceRejectionEffects(t *testing.T) {
	for _, shared := range []bool{true, false} {
		fixture := newTestTeamPageRead(t)
		session := "team-member-session"
		fixture.jwt = credentialTestJwt(t, gojwt.MapClaims{
			"network_id": credentialTestNetworkId,
			"user_id":    credentialTestUserId,
			"member_id":  teamTestMemberId,
			"session_id": session,
		})
		fixture.api.SetByJwt(fixture.jwt)
		store := fixture.backCredential()
		if !shared {
			session = "other-device-session"
		}
		client := taggedSessionTestJwt(t, session, credentialTestClientId)
		instance := NewId()
		owner := installTestDeviceByJwt(t, fixture.api, store, client, instance)
		fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
		})
		var cleaned bool
		var cleanupErr error
		var logoutGeneration int64
		accountNotices := 0
		fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() {
			rejected, _, generation, current := fixture.api.deviceRejectedJwt(owner)
			if !current {
				t.Error("the device did not own the admitted rejection")
				return
			}
			cleaned, cleanupErr = fixture.api.logoutRejectedDeviceClient(store, rejected, generation, client, instance, owner)
		}))
		fixture.api.AddAuthLogoutEventListener(testingAuthLogoutEventListener(func(generation int64, _ string) {
			logoutGeneration = generation
		}))
		fixture.api.AddAccountSignInRequiredListener(accountSignInRequiredFunc(func() { accountNotices++ }))
		read := fixture.capture()
		if read.session.target.store != store {
			t.Fatal("the test device did not bind the durable network credential")
		}
		answer := fixture.answer(read.page(t.Context(), ""))
		if answer.Ok || fixture.api.HasNetworkCredential() || store.GetByJwt() != "" || cleanupErr != nil {
			t.Fatal("the confirmed rejection did not end the network sign-in")
		}
		if shared {
			if answer.Code != sidecarTeamCodeSessionChanged || !cleaned || !fixture.api.IsAuthLogoutCurrent(logoutGeneration) ||
				accountNotices != 0 || fixture.api.GetByJwt() != "" || store.GetByClientJwt() != "" {
				t.Fatal("the device's authorized cleanup did not advance the receipt while keeping its logout event")
			}
		} else if answer.Code != sidecarTeamCodeSignedOut || cleaned || logoutGeneration != 0 ||
			accountNotices != 1 || !fixture.api.HasAccountSignInNotice() || fixture.api.GetByJwt() != client || store.GetByClientJwt() != client {
			t.Fatal("the account notice did not keep the device's separate sign-in")
		}
	}
}

// A session-only network credential uses the existing API owner and leaves the device's store alone.
func TestSidecarTeamMemberReadKeepsTheSessionOnlyCredentialInMemory(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	store := newTestSealedLocalState(t, t.TempDir(), nil, true)
	if err := store.SetByJwt(fixture.jwt); err != nil {
		t.Fatal(err)
	}
	client := taggedSessionTestJwt(t, "device-session", credentialTestClientId)
	installTestDeviceByJwt(t, fixture.api, store, client, NewId())
	if store.GetByJwt() != "" || store.GetByClientJwt() != client {
		t.Fatal("the fixture did not retain only the device credential")
	}
	path := store.authStatePath()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	read := fixture.capture()
	if read.session.target.store != nil || !fixture.api.networkByJwtSessionOnly {
		t.Fatal("the network credential was not kept in memory")
	}
	answer := fixture.answer(read.page(t.Context(), ""))
	after, err := os.ReadFile(path)
	info, statErr := os.Stat(path)
	if answer.Ok || answer.Code != sidecarTeamCodeSignedOut || fixture.api.GetByJwt() != client ||
		fixture.api.HasNetworkCredential() || err != nil || statErr != nil || info.Mode().Perm() != 0o700 || string(before) != string(after) {
		t.Fatal("the session-only rejection changed the device store or sign-in")
	}
}
