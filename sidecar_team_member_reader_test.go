//go:build !ios_extension && !sidecar_http && !js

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

func newTestTeamPageRead(t *testing.T) *testTeamPageRead {
	t.Helper()
	settings := DefaultSidecarSettings()
	settings.Instance, settings.HostClass = "team-page", SidecarHostClassIos
	owner := newTestSidecarWorld(t).openWith(t, settings, &sidecarLocalOptions{
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	// Some fixtures attach LocalState to exercise durable rejection. Only the
	// GET and the rejection transaction participate in these tests.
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

// The public entry rejects an unenrolled native owner before sending anything.
func TestSidecarTeamMemberReadRequiresVerifiedLocalOwner(t *testing.T) {
	fixture := newTestTeamPageRead(t)
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		t.Error("the unenrolled owner reached its transport")
		return []byte("{}"), nil
	})
	team := fixture.owner.Team()
	answer := fixture.answer(team.MembersForMemberWithApi(fixture.api, teamTestMemberId, ""))
	if answer.Ok || answer.Code != sidecarTeamCodeWrongNetwork || team.currentApi() != nil {
		t.Fatal("the public path did not refuse a missing local network")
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
	for _, closeAPI := range []bool{true, false} {
		func() {
			fixture := newTestTeamPageRead(t)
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
			if closeAPI {
				fixture.api.Close()
			}
			unlock()
			reply := awaitTestSidecarCloseValue(t, finished)
			var refused *teamMemberDispatchRefusal
			if closeAPI {
				if !errors.As(reply.err, &refused) || refused.refusal.Code != sidecarTeamCodeClosed || calls != 0 {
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
	logouts := 0
	fixture.api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts++ }))
	fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized}
	})
	read := fixture.capture()
	path := store.authStatePath()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	store.authStateLock.Lock()
	unlock := sync.OnceFunc(store.authStateLock.Unlock)
	defer unlock()
	finished := make(chan testTeamPageReply, 1)
	go func() {
		data, err := read.page(t.Context(), "")
		finished <- testTeamPageReply{data: data, err: err}
	}()
	awaitTestTeamPageLock(t, "(*LocalState).rejectNetworkCredential", finished)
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
		fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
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
		answer := fixture.answer(read.page(t.Context(), ""))
		if answer.Ok || answer.Code != sidecarTeamCodeSessionChanged || logouts != 1 {
			t.Fatalf("replacement credential %t published an obsolete rejection acknowledgement", replaceCredential)
		}
		if replaceCredential && fixture.api.GetByJwt() != fixture.jwt {
			t.Fatal("an earlier rejection cleared the replacement")
		}
	}
}
