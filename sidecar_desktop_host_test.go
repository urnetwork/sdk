//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

// SidecarDesktopHost over the real API on a test server, the real holds on a fake daemon's socket and the real shell: a start,
// the way back to the window, every end of a sign-in, and what this computer keeps of a deleted network.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// ur's services as this test's app has them in its own process.
type testingDesktopServices struct {
	*testingSidecarDaemonHost
	test *testingDesktop

	stateLock sync.Mutex
	inApp     bool
	starts    int
	stops     int
}

func (self *testingDesktopServices) hasInApp() bool { return true }

func (self *testingDesktopServices) isInApp() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.inApp
}

func (self *testingDesktopServices) startInApp(ctx context.Context, instance string, helperDirectory string, urPath func() string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := ctx.Err(); err != nil {
		// as the real one: who asked is gone
		return err
	}
	if !self.inApp {
		self.inApp = true
		self.starts += 1
		self.test.daemon.start()
	}
	return nil
}

func (self *testingDesktopServices) stopInApp(ctx context.Context) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.inApp {
		self.inApp = false
		self.stops += 1
		self.test.daemon.stop()
	}
	return true
}

func (self *testingDesktopServices) counts() (starts int, stops int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.starts, self.stops
}

func (self *testingDesktopServices) keepsNetwork(instance string, networkId sidecar.Id) (bool, error) {
	return self.test.keeps(networkId.String()), nil
}

// The server has the sidecar for everybody.
type testingDesktopShellSource struct {
	api *Api
}

func (self *testingDesktopShellSource) signInId() int64 {
	if self.api.GetByJwt() == "" {
		return 0
	}
	return 1
}

func (self *testingDesktopShellSource) available(ctx context.Context, signInId int64) (bool, error) {
	return true, nil
}

// Nobody was here before: only an answer opens the shell.
func (self *testingDesktopShellSource) remembered(signInId int64) bool          { return false }
func (self *testingDesktopShellSource) remember(signInId int64, available bool) {}

type testingDesktopErase struct {
	networkId string
	byJwt     string
}

// One computer, its app and its server.
type testingDesktop struct {
	t          *testing.T
	api        *Api
	localState *LocalState
	daemon     *testRemoteDaemon
	services   *testingDesktopServices
	tuning     *sidecarDesktopHostTuning
	host       *SidecarDesktopHost

	stateLock sync.Mutex
	// the person of each network that ur has here
	networks map[string]string
	// which enrollment each of them has, and the events of it that ur hasn't told yet
	generation int64
	events     []map[string]any
	eventCount int
	erases     []testingDesktopErase
	// the next refusals of an erase, in order, nil for one that works
	refusals []*sidecar.DaemonRpcError
	// what the server answers, by path
	answers map[string]func(w http.ResponseWriter)
	windows []int64
}

const (
	testingDesktopOwn    = credentialTestNetworkId
	testingDesktopTeam   = credentialTestOtherNetworkId
	testingDesktopUser   = credentialTestUserId
	testingDesktopMember = credentialTestKeyClientId
)

func testingDesktopClaims(team bool) gojwt.MapClaims {
	if team {
		return gojwt.MapClaims{"network_id": testingDesktopTeam, "network_name": "works", "user_id": testingDesktopUser, "member_id": testingDesktopMember}
	}
	return gojwt.MapClaims{"network_id": testingDesktopOwn, "network_name": "atlas", "user_id": testingDesktopUser}
}

func newTestingDesktop(t *testing.T, team bool, networks map[string]string) *testingDesktop {
	t.Helper()
	self := &testingDesktop{t: t, networks: networks, generation: 1, answers: map[string]func(w http.ResponseWriter){}}
	_, self.api = newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := func() func(w http.ResponseWriter) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.answers[r.URL.Path]
		}()
		if answer == nil {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
			return
		}
		answer(w)
	}))
	self.localState = newLocalState(t.Context(), t.TempDir())
	t.Cleanup(self.localState.Close)
	self.daemon = newTestRemoteDaemon(t, testRemoteSocketPath(t))
	self.daemon.answer = self.ur
	self.services = &testingDesktopServices{testingSidecarDaemonHost: &testingSidecarDaemonHost{}, test: self}
	self.tuning = defaultSidecarDesktopHostTuning()
	self.tuning.RetryWait, self.tuning.RetryMaxWait = 5*time.Millisecond, 100*time.Millisecond
	self.tuning.PendingLook = 5 * time.Millisecond
	self.signIn(team)
	self.open()
	return self
}

func (self *testingDesktop) open() {
	self.host = newSidecarDesktopHost(DefaultSidecarDesktopHostSettings(), self.tuning, self)
	self.host.SetForeground(true)
	self.host.setSpace(self.api, self.localState)
	host := self.host
	self.t.Cleanup(func() {
		closed := make(resultRecorder, 1)
		host.Close(closed)
		<-closed
		self.services.stopInApp(context.Background())
	})
}

type resultRecorder chan *SidecarResult

func (self resultRecorder) Result(result *SidecarResult, err error) { self <- result }

// Signs somebody in as the app does: this computer's own client of theirs is on file by then.
func (self *testingDesktop) signIn(team bool) {
	client := testingDesktopClaims(team)
	client["client_id"], client["device_id"] = credentialTestClientId, credentialTestDeviceId
	if err := self.localState.SetByClientJwt(credentialTestJwt(self.t, client)); err != nil {
		self.t.Fatal(err)
	}
	self.api.SetByJwt(credentialTestJwt(self.t, testingDesktopClaims(team)))
}

// What the app does when its person is signed out.
func (self *testingDesktop) appSignsOut() {
	self.api.SetByJwt("")
	self.host.SignedOut()
}

// See sidecarDesktopPlatform.
func (self *testingDesktop) newDaemon(api *Api, localState *LocalState) *SidecarDaemon {
	tuning := defaultSidecarDaemonTuning()
	tuning.LookMinInterval, tuning.LookMaxInterval = 5*time.Millisecond, 20*time.Millisecond
	return newSidecarDaemon(api, localState, nil, &SidecarDaemonSettings{InApp: true}, tuning, self.services,
		sidecarDaemonSocketDial(self.daemon.socketPath, testRemoteDaemonVersion))
}

// See sidecarDesktopPlatform.
func (self *testingDesktop) newShell(api *Api) *SidecarShellViewController {
	return newSidecarShellViewController(api.ctx, &testingDesktopShellSource{api: api}, defaultSidecarShellSettings())
}

// See sidecarDesktopPlatform.
func (self *testingDesktop) setPromptWindow(handle int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.windows) == 0 || self.windows[len(self.windows)-1] != handle {
		self.windows = append(self.windows, handle)
	}
}

// See sidecarDesktopPlatform.
func (self *testingDesktop) now() time.Time { return time.Now() }

// The device's own client enrolls it once more, as at the end of a first set-up.
func (self *testingDesktop) enrollsAgain(networkId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.generation += 1
	self.eventCount += 1
	self.events = append(self.events, map[string]any{
		"cursor": strconv.Itoa(1 + self.eventCount), "kind": "state", "network_id": networkId, "origin_sidecar_id": self.daemon.sidecarId,
		"state": "online", "generation": self.generation,
	})
}

func (self *testingDesktop) keeps(networkId string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	_, ok := self.networks[networkId]
	return ok
}

func (self *testingDesktop) erased() []testingDesktopErase {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.erases)
}

func (self *testingDesktop) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// ur's daemon with several networks.
func (self *testingDesktop) ur(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	params := struct {
		Network          string `json:"network"`
		DeletedNetworkId string `json:"deleted_network_id"`
		ByJwt            string `json:"by_jwt"`
	}{}
	if len(request.Params) != 0 {
		_ = json.Unmarshal(request.Params, &params)
	}
	switch request.Method {
	case sidecarControlMethodStatus:
		networks := []map[string]any{}
		for networkId := range self.networks {
			networks = append(networks, map[string]any{"network_id": networkId, "sidecar_id": self.daemon.sidecarId, "state": "online", "generation": self.generation})
		}
		return map[string]any{"instance": "default", "state": "online", "generation": self.generation, "key_store": "keychain", "networks": networks}, nil, true
	case sidecarControlMethodEnrollment:
		memberId, ok := self.networks[params.Network]
		if !ok {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "the enrollment network is unknown"}, true
		}
		return &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion, Enrolled: true, Generation: self.generation, MemberId: memberId}, nil, true
	case sidecarControlMethodEvents:
		if len(self.events) == 0 {
			break
		}
		events := self.events
		self.events = nil
		return map[string]any{"cursor": strconv.Itoa(1 + self.eventCount), "events": events}, nil, true
	case sidecarControlMethodNetworkUnsaved:
		return map[string]any{"session_count": 1}, nil, true
	case sidecarControlMethodNetworkErase, sidecarControlMethodNetworkEraseUnenrolled:
		if !request.UrConfirmed {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "no"}, true
		}
		self.erases = append(self.erases, testingDesktopErase{networkId: params.DeletedNetworkId, byJwt: params.ByJwt})
		if len(self.refusals) != 0 {
			refusal := self.refusals[0]
			self.refusals = self.refusals[1:]
			if refusal != nil {
				return nil, refusal, true
			}
		}
		delete(self.networks, params.DeletedNetworkId)
		return nil, nil, true
	}
	return testingEmptyEvents(request)
}

func (self *testingDesktop) until(what string, is func(snapshot *SidecarDesktopHostSnapshot) bool) *SidecarDesktopHostSnapshot {
	self.t.Helper()
	for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(time.Millisecond) {
		snapshot := self.host.GetSnapshot()
		if is(snapshot) {
			return snapshot
		}
		if end.Before(time.Now()) {
			self.t.Fatalf("%s: %+v", what, snapshot)
		}
	}
}

func (self *testingDesktop) eventually(what string, is func() bool) {
	self.t.Helper()
	self.until(what, func(*SidecarDesktopHostSnapshot) bool { return is() })
}

func (self *testingDesktop) untilOnline() *SidecarDesktopHostSnapshot {
	self.t.Helper()
	return self.until("the Sidecar is there", func(snapshot *SidecarDesktopHostSnapshot) bool {
		return snapshot.SessionId != 0 && snapshot.StateId == SidecarAppHostOnline
	})
}

// The sign-out that the host asks for, by what it says of it.
func (self *testingDesktop) untilSignOut(noticeId string) *SidecarDesktopHostSnapshot {
	self.t.Helper()
	snapshot := self.until("the sign-out", func(snapshot *SidecarDesktopHostSnapshot) bool { return snapshot.SignOutId != 0 })
	if snapshot.SignOutNoticeId != noticeId || snapshot.Open || snapshot.SessionId != 0 || snapshot.Erasing {
		self.t.Fatalf("the sign-out says %q, not %q: %+v", snapshot.SignOutNoticeId, noticeId, snapshot)
	}
	return snapshot
}

func (self *testingDesktop) records() []sidecarDesktopDeletedNetwork {
	return self.localState.sidecarDeletedNetworks()
}

// The person deletes what they are signed in to, or their own account, and the server answers with answer.
func (self *testingDesktop) deletes(team bool, answer func(w http.ResponseWriter)) error {
	path := "/auth/network-delete"
	if team {
		path = "/network/team-delete"
	}
	self.set(func() { self.answers[path] = answer })
	return awaitApiCall(func(callback connect.ApiCallback[*NetworkDeleteResult]) {
		if team {
			self.api.TeamDelete(testingDesktopTeam, "works", testingDesktopMember, callback)
		} else {
			self.api.NetworkDelete(callback)
		}
	})
}

func testingDesktopDeleted(networkId string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		if networkId == "" {
			_, _ = w.Write([]byte("{}"))
			return
		}
		_, _ = fmt.Fprintf(w, `{"deleted_network_id":%q}`, networkId)
	}
}

// The server ends the sign-in at the app's next request.
func (self *testingDesktop) serverEnds(write func(w http.ResponseWriter)) {
	self.t.Helper()
	self.set(func() { self.answers["/network/sessions"] = write })
	if _, err := self.api.networkSessions(self.t.Context()); err == nil {
		self.t.Fatal("the server didn't refuse the sign-in")
	}
}

// Somebody who is signed in as the app starts has their Sidecar without a call of the app's, once. A sign-out by the person
// closes it before the app has done anything, and the next sign-in has another one.
func TestSidecarDesktopHostOpensForWhoIsSignedIn(t *testing.T) {
	test := newTestingDesktop(t, false, map[string]string{testingDesktopOwn: testingDesktopUser})
	test.host.SetWindow(7)
	snapshot := test.untilOnline()
	if !snapshot.SignedIn || !snapshot.Open || snapshot.NetworkId != testingDesktopOwn || snapshot.MemberId != testingDesktopUser || snapshot.Daemon == nil {
		t.Fatalf("%+v", snapshot)
	}
	owner := test.host.GetSidecar(snapshot.SessionId)
	if owner == nil || test.host.GetSidecar(snapshot.SessionId+1) != nil || test.host.GetSidecar(0) != nil {
		t.Fatal("a session's number names its Sidecar alone")
	}
	if test.host.GetDaemon() == nil || test.host.GetShell() == nil || test.host.OpenSignOutViewController() == nil {
		t.Fatal("the shell and the hold are the pages' too")
	}

	test.host.BeginSignOut()
	closed := test.until("the Sidecar closes", func(snapshot *SidecarDesktopHostSnapshot) bool {
		return snapshot.SessionId == 0 && snapshot.Daemon == nil
	})
	if closed.Open || closed.SignOutId != 0 || test.host.GetSidecar(snapshot.SessionId) != nil {
		t.Fatalf("%+v", closed)
	}
	// the app's own sign-in is still there for a moment, and opens nothing
	time.Sleep(20 * time.Millisecond)
	if now := test.host.GetSnapshot(); now.Open || now.SignedIn {
		t.Fatalf("%+v", now)
	}
	test.appSignsOut()
	test.until("nobody is here", func(snapshot *SidecarDesktopHostSnapshot) bool {
		_, stops := test.services.counts()
		return !snapshot.SignedIn && snapshot.StateId == SidecarAppHostNotSignedIn && snapshot.SignOutNoticeId == SidecarSignOutNoticeNone && stops == 1
	})

	test.signIn(false)
	if again := test.untilOnline(); again.SessionId == snapshot.SessionId {
		t.Fatal("another Sidecar has the number of the first")
	}

	test.host.SetForeground(false)
	test.host.SetForeground(true)
	test.eventually("the prompt's window", func() bool {
		test.stateLock.Lock()
		defer test.stateLock.Unlock()
		return slices.Equal(test.windows, []int64{0, 7, 0, 7})
	})
	test.host.SetNetworkSpace(nil)
	test.until("no space", func(snapshot *SidecarDesktopHostSnapshot) bool {
		return !snapshot.SignedIn && test.host.GetShell() == nil && test.host.GetDaemon() == nil
	})
}

// What was opened before the device's own client is back can't use it, for good: the same Sidecar has another number then,
// once, and not while a page still sets the network up, whose person has words to write down.
func TestSidecarDesktopHostOpensAnewUnderAnotherEnrollment(t *testing.T) {
	test := newTestingDesktop(t, false, map[string]string{testingDesktopOwn: testingDesktopUser})
	first := test.untilOnline().SessionId
	owner := test.host.GetSidecar(first)
	before := newSidecarViewMember(owner, test.api)
	if !before.current() {
		t.Fatal("the person who is signed in may not use their Sidecar")
	}
	generation := func() int64 {
		enrollment, _ := sidecarViewEnrollmentOf(owner)
		return enrollment.generation
	}

	done := owner.setUps.begin()
	test.enrollsAgain(testingDesktopOwn)
	test.eventually("the new enrollment", func() bool { return generation() == 2 })
	time.Sleep(20 * time.Millisecond)
	if now := test.host.GetSnapshot().SessionId; now != first || before.current() {
		t.Fatalf("the page that sets up is opened anew: %d, then %d", first, now)
	}
	done()
	second := test.until("its pages open anew", func(snapshot *SidecarDesktopHostSnapshot) bool { return snapshot.SessionId != first }).SessionId
	if test.host.GetSidecar(first) != nil || test.host.GetSidecar(second) != owner || !newSidecarViewMember(owner, test.api).current() {
		t.Fatalf("%d, then %d", first, second)
	}

	test.enrollsAgain(testingDesktopOwn)
	third := test.until("they open anew with no page that sets up", func(snapshot *SidecarDesktopHostSnapshot) bool { return snapshot.SessionId != second }).SessionId
	test.host.SetForeground(false)
	test.host.SetForeground(true)
	time.Sleep(20 * time.Millisecond)
	connect.AssertEqual(t, test.host.GetSnapshot().SessionId, third)
}

// One rule for every desktop: what keeps the app from ur, then the Sidecar's own state, then the network's.
func TestSidecarDesktopHostSaysWhereItStands(t *testing.T) {
	for _, c := range []struct {
		name  string
		said  SidecarDaemonSnapshot
		state string
		why   string
		want  string
		says  string
	}{
		{name: "online", state: SidecarAppHostOnline, want: SidecarAppHostOnline},
		{name: "a short gap", said: SidecarDaemonSnapshot{State: SidecarDaemonStateReconnecting}, state: SidecarAppHostOffline, want: SidecarAppHostOffline},
		{name: "ur is gone", said: SidecarDaemonSnapshot{State: SidecarDaemonStateReconnecting, Reason: SidecarDaemonReasonNoDaemon}, state: SidecarAppHostOffline,
			want: SidecarAppHostUnavailable, says: SidecarDaemonReasonNoDaemon},
		{name: "ur is gone and starts again", said: SidecarDaemonSnapshot{State: SidecarDaemonStateReconnecting, Reason: SidecarDaemonReasonNoDaemon, Busy: SidecarDaemonActionRetry},
			state: SidecarAppHostOffline, want: SidecarAppHostOffline},
		{name: "locked", said: SidecarDaemonSnapshot{Reason: SidecarDaemonReasonLocked, Action: SidecarDaemonActionUnlock}, state: SidecarAppHostOffline,
			want: SidecarAppHostLocked, says: SidecarDaemonReasonLocked},
		{name: "revoked comes before the network", said: SidecarDaemonSnapshot{NetworkStart: SidecarDaemonNetworkStartAbsent}, state: SidecarAppHostRevoked, why: "signed",
			want: SidecarAppHostRevoked, says: "signed"},
		{name: "nobody started the network", said: SidecarDaemonSnapshot{NetworkStart: SidecarDaemonNetworkStartAbsent}, state: SidecarAppHostOnline, want: SidecarAppHostSetUp},
		{name: "it is starting", said: SidecarDaemonSnapshot{NetworkStart: SidecarDaemonNetworkStartAsked}, state: SidecarAppHostOnline, want: SidecarAppHostSetUp, says: SidecarNetworkStartAsked},
		{name: "waiting", said: SidecarDaemonSnapshot{Waiting: true, WaitingBy: "device"}, state: SidecarAppHostOnline, want: SidecarAppHostWaiting, says: "device"},
		{name: "a restore stands before the set-up", said: SidecarDaemonSnapshot{NetworkStart: SidecarDaemonNetworkStartAbsent, Waiting: true, WaitingBy: SidecarWaitingRestore},
			state: SidecarAppHostOnline, want: SidecarAppHostWaiting, says: SidecarWaitingRestore},
	} {
		if state, why := sidecarDesktopStandingOf(&c.said, c.state, c.why); state != c.want || why != c.says {
			t.Errorf("%s: %s %q, not %s %q", c.name, state, why, c.want, c.says)
		}
	}
}

// A Team that wasn't paid for is tried once in a while at the person's return, and everything else that is missing at each.
func TestSidecarDesktopHostTriesAgainAtTheReturn(t *testing.T) {
	start := time.Now()
	unpaid := &SidecarDaemonSnapshot{ActionError: SidecarDaemonErrorPairTeamUnpaid}
	for _, c := range []struct {
		name    string
		said    *SidecarDaemonSnapshot
		hasOne  bool
		triedAt time.Time
		want    sidecarDesktopReturnAct
	}{
		{name: "the first return", said: unpaid, want: sidecarDesktopReturnPairs},
		{name: "a second one at once", said: unpaid, triedAt: start.Add(-59 * time.Second)},
		{name: "one a minute later", said: unpaid, triedAt: start.Add(-time.Minute), want: sidecarDesktopReturnPairs},
		{name: "while it is being tried", said: &SidecarDaemonSnapshot{ActionError: SidecarDaemonErrorPairTeamUnpaid, Busy: SidecarDaemonActionPair}},
		{name: "no Sidecar", said: &SidecarDaemonSnapshot{}, want: sidecarDesktopReturnLooks},
		{name: "all is well", said: &SidecarDaemonSnapshot{}, hasOne: true},
	} {
		if act := sidecarDesktopReturnActOf(c.said, c.hasOne, c.triedAt, start, time.Minute); act != c.want {
			t.Errorf("%s: %d, not %d", c.name, act, c.want)
		}
	}
}

// The payment landed after the person had come back: the plan's page reads that the plan is on, and this computer is tried
// once more, without the minute's rest and without another return. A server that goes on saying unpaid isn't asked again.
func TestSidecarDesktopHostTriesAgainAsTheTeamsPlanIsOn(t *testing.T) {
	unpaid := &SidecarDaemonSnapshot{ActionError: SidecarDaemonErrorPairTeamUnpaid}
	for _, c := range []struct {
		name string
		plan sidecarDesktopTeamPlan
		said *SidecarDaemonSnapshot
		want bool
	}{
		{"still unpaid", sidecarDesktopTeamPlan{}, unpaid, false},
		{"paid", sidecarDesktopTeamPlan{on: true}, unpaid, true},
		{"tried since", sidecarDesktopTeamPlan{on: true, tried: true}, unpaid, false},
		{"a try from before runs", sidecarDesktopTeamPlan{on: true}, &SidecarDaemonSnapshot{ActionError: SidecarDaemonErrorPairTeamUnpaid, Busy: SidecarDaemonActionPair}, false},
		{"nothing was refused", sidecarDesktopTeamPlan{on: true}, &SidecarDaemonSnapshot{}, false},
	} {
		if pairs := c.plan.pairs(c.said); pairs != c.want {
			t.Errorf("%s: %t", c.name, pairs)
		}
	}

	test := newTestingDesktop(t, true, map[string]string{testingDesktopTeam: testingDesktopMember})
	test.untilOnline()
	plan := func() sidecarDesktopTeamPlan {
		said := make(chan sidecarDesktopTeamPlan, 1)
		test.host.do(func() { said <- test.host.teamPlan })
		return <-said
	}
	reads := func(subscriptions string) {
		t.Helper()
		test.set(func() {
			test.answers["/network/team-billing"] = func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"team":true,"subscriptions":[` + subscriptions + `],"seats":{"paid":3,"used":3,"next":3,"least":3,"most":1000}}`))
			}
		})
		if _, err := newSidecarTeamPlanApiSource(test.api).billing(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	reads("")
	connect.AssertEqual(t, plan(), sidecarDesktopTeamPlan{})
	on := `{"market":"stripe","term":"month","seats":3,"next_seats":3,"renews":true,"period_end_time":"2027-01-24T00:00:00Z"}`
	reads(on)
	connect.AssertEqual(t, plan(), sidecarDesktopTeamPlan{on: true})
	// a second read of the same plan is no second try
	test.host.do(func() { test.host.teamPlan.tried = true })
	reads(on)
	connect.AssertEqual(t, plan(), sidecarDesktopTeamPlan{on: true, tried: true})
	// another network's plan says nothing of this one
	test.api.teamPlanRead(testingDesktopOwn, false)
	connect.AssertEqual(t, plan(), sidecarDesktopTeamPlan{on: true, tried: true})
}

// The person deletes their account, or their Team, here: this computer is cleared by the sign-in that asked, and the
// sign-out follows. A member of a Team who deletes their own account is in another network than the one they are signed in
// to: that one goes, and the Team's stays.
func TestSidecarDesktopHostClearsWhatThePersonDeletedHere(t *testing.T) {
	for _, c := range []struct {
		name     string
		inTeam   bool
		ofTeam   bool
		answers  string
		networks map[string]string
		gone     string
		stays    []string
	}{
		{name: "their account", answers: testingDesktopOwn, networks: map[string]string{testingDesktopOwn: testingDesktopUser}, gone: testingDesktopOwn},
		{name: "their Team", inTeam: true, ofTeam: true, networks: map[string]string{testingDesktopTeam: testingDesktopMember}, gone: testingDesktopTeam},
		{name: "their account from a Team", inTeam: true, answers: testingDesktopOwn,
			networks: map[string]string{testingDesktopOwn: testingDesktopUser, testingDesktopTeam: testingDesktopMember}, gone: testingDesktopOwn, stays: []string{testingDesktopTeam}},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingDesktop(t, c.inTeam, c.networks)
			test.untilOnline()
			byJwt := test.api.GetByJwt()
			if err := test.deletes(c.ofTeam, testingDesktopDeleted(c.answers)); err != nil {
				t.Fatal(err)
			}
			snapshot := test.untilSignOut(SidecarSignOutNoticeNone)
			if snapshot.DeletedNetworkId != c.gone {
				t.Errorf("the app hears that %q is gone", snapshot.DeletedNetworkId)
			}
			if erased := test.erased(); len(erased) != 1 || erased[0] != (testingDesktopErase{networkId: c.gone, byJwt: byJwt}) {
				t.Errorf("%d erases, the first of %s", len(erased), erased[0].networkId)
			}
			for _, networkId := range c.stays {
				if !test.keeps(networkId) {
					t.Errorf("%s went too", networkId)
				}
			}
			if records := test.records(); len(records) != 0 {
				t.Errorf("still on file: %+v", records)
			}
			test.appSignsOut()
			test.until("signed out", func(snapshot *SidecarDesktopHostSnapshot) bool { return snapshot.SignOutId == 0 && !snapshot.SignedIn })
			// the next person hears nothing of it
			test.signIn(false)
			test.until("the next sign-in", func(snapshot *SidecarDesktopHostSnapshot) bool {
				return snapshot.SignedIn && snapshot.DeletedNetworkId == ""
			})
		})
	}
}

// A colleague's sidecar of the same Team, which this computer's ur has, stays, and nobody is told that something failed.
func TestSidecarDesktopHostLeavesAColleaguesSidecar(t *testing.T) {
	test := newTestingDesktop(t, true, map[string]string{testingDesktopTeam: testingDesktopUser})
	test.until("the shell", func(snapshot *SidecarDesktopHostSnapshot) bool { return snapshot.Open && snapshot.Daemon != nil })
	if err := test.deletes(true, testingDesktopDeleted("")); err != nil {
		t.Fatal(err)
	}
	test.untilSignOut(SidecarSignOutNoticeNone)
	if erased := test.erased(); len(erased) != 0 || !test.keeps(testingDesktopTeam) || len(test.records()) != 0 {
		t.Fatalf("%d erases, on file %+v", len(erased), test.records())
	}
}

// What the first try came to is what the sign-in page says. One that nobody could answer is tried again by itself, one that
// ur goes on with is looked at, and one that failed waits for the person. Each stands on file until nothing is left.
func TestSidecarDesktopHostSaysWhatAnEraseLeft(t *testing.T) {
	refusal := func(message string, reasonId string) *sidecar.DaemonRpcError {
		refusal := &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: message}
		if reasonId != "" {
			refusal.Data = &sidecar.DaemonRpcErrorData{Reason: reasonId}
		}
		return refusal
	}
	unheard := refusal("ask later", SidecarErrorDeletionUnheard)
	pending := refusal(sidecar.ErrSidecarErasePending.Error(), "")
	for _, c := range []struct {
		name     string
		refusals []*sidecar.DaemonRpcError
		noticeId string
		// ur ends it by itself
		urEnds bool
		stays  bool
	}{
		{name: "the server isn't heard twice", refusals: []*sidecar.DaemonRpcError{unheard, unheard}, noticeId: SidecarSignOutNoticeEraseWaits},
		{name: "ur goes on", refusals: []*sidecar.DaemonRpcError{pending}, noticeId: SidecarSignOutNoticeEraseWaits, urEnds: true},
		{name: "refused", refusals: []*sidecar.DaemonRpcError{refusal("the disk is broken", "")}, noticeId: SidecarSignOutNoticeEraseFailed, stays: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingDesktop(t, false, map[string]string{testingDesktopOwn: testingDesktopUser})
			test.untilOnline()
			test.set(func() { test.refusals = c.refusals })
			if err := test.deletes(false, testingDesktopDeleted(testingDesktopOwn)); err != nil {
				t.Fatal(err)
			}
			test.untilSignOut(c.noticeId)
			test.appSignsOut()
			if c.urEnds {
				if records := test.records(); len(records) != 1 || !records[0].Confirmed {
					t.Fatalf("on file: %+v", records)
				}
				test.set(func() { delete(test.networks, testingDesktopOwn) })
			}
			if !c.stays {
				test.eventually("nothing is left", func() bool { return len(test.records()) == 0 && !test.keeps(testingDesktopOwn) })
				return
			}
			page := test.host.OpenDeletedNetworkViewController()
			defer page.Close()
			page.Start()
			test.eventually("the page offers it again", func() bool { return page.GetSnapshot().StateId == SidecarDeletedNetworkFailed })
			if records := test.records(); len(records) != 1 || records[0].NetworkName != "atlas" || records[0].MemberId != testingDesktopUser {
				t.Fatalf("on file: %+v", records)
			}
			test.eventually("the button", func() bool { return page.GetSnapshot().CanErase })
			page.Erase(testingDesktopOwn)
			test.eventually("nothing is left", func() bool { return len(test.records()) == 0 && !test.keeps(testingDesktopOwn) })
			test.eventually("the services stop", func() bool { return !test.services.isInApp() })
		})
	}
}

// Whoever closes the host waits for its answer, also where it is closed already.
func TestSidecarDesktopHostAnswersEachClose(t *testing.T) {
	test := newTestingDesktop(t, false, map[string]string{testingDesktopOwn: testingDesktopUser})
	test.untilOnline()
	for range 2 {
		closed := make(resultRecorder, 1)
		test.host.Close(closed)
		select {
		case result := <-closed:
			if !result.Ok {
				t.Fatalf("%+v", result)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatal("a close was never answered")
		}
	}
	test.host.Close(nil)
}

// An app that ended on the way goes on at its next start, with nobody signed in and each network that was confirmed: ur asks
// the server with this computer's own sign-in then. What nobody confirmed here is only offered. The services stop after it.
func TestSidecarDesktopHostGoesOnAtTheNextStart(t *testing.T) {
	test := newTestingDesktop(t, false, map[string]string{testingDesktopOwn: testingDesktopUser, testingDesktopTeam: testingDesktopMember})
	test.untilOnline()
	test.host.BeginSignOut()
	test.appSignsOut()
	test.until("nobody is here", func(snapshot *SidecarDesktopHostSnapshot) bool { return !snapshot.SignedIn })
	closed := make(resultRecorder, 1)
	test.host.Close(closed)
	<-closed
	test.services.stopInApp(t.Context())
	third := connect.NewId().String()
	records := []sidecarDesktopDeletedNetwork{
		{NetworkId: testingDesktopOwn, MemberId: testingDesktopUser, NetworkName: "atlas", Confirmed: true},
		{NetworkId: testingDesktopTeam, MemberId: testingDesktopMember, NetworkName: "works", Team: true},
		// nothing of it is here any more
		{NetworkId: third, MemberId: testingDesktopUser, Confirmed: true},
	}
	if err := test.localState.setSidecarDeletedNetworks(records); err != nil {
		t.Fatal(err)
	}
	// a payment under way of each, and a colleague's
	kept := test.localState.keptPurchases()
	for _, owner := range []keptPurchaseOwner{
		{networkId: testingDesktopOwn, userId: testingDesktopUser}, {networkId: testingDesktopOwn, userId: testKeptUserId},
		{networkId: testingDesktopTeam, userId: testingDesktopUser}, {networkId: third, userId: testingDesktopUser},
	} {
		if ok, err := kept.swap(owner, "compute-1", "", keptPurchase{text: `{"member_id":""}`}); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}

	test.open()
	test.eventually("the confirmed one goes", func() bool { return !test.keeps(testingDesktopOwn) })
	if erased := test.erased(); len(erased) != 1 || erased[0] != (testingDesktopErase{networkId: testingDesktopOwn}) {
		t.Fatalf("%+v", erased)
	}
	test.eventually("the file has the other one alone", func() bool {
		left := test.records()
		return len(left) == 1 && left[0] == records[1]
	})
	owners := []keptPurchaseOwner{}
	if err := kept.erase(func(owner keptPurchaseOwner, _ string, _ keptPurchaseHead) bool {
		owners = append(owners, owner)
		return false
	}); err != nil {
		t.Fatal(err)
	}
	if len(owners) != 2 || slices.ContainsFunc(owners, func(owner keptPurchaseOwner) bool {
		return owner.networkId == third || owner.networkId == testingDesktopOwn && owner.userId == testingDesktopUser
	}) {
		t.Fatalf("payments are kept of %+v", owners)
	}
	test.eventually("the services stop", func() bool { return !test.services.isInApp() })
	if !test.keeps(testingDesktopTeam) || test.host.GetSnapshot().SignOutId != 0 {
		t.Fatal("nobody confirmed the Team's")
	}

	// signed in to it again, it stands
	test.signIn(true)
	test.untilOnline()
	test.eventually("the Team stands", func() bool { return len(test.records()) == 0 })
	if !test.keeps(testingDesktopTeam) {
		t.Fatal("the Team's storage went")
	}
}

// The network was deleted elsewhere: the app signs out and says so, and nothing goes without the person's yes on the
// sign-in page.
func TestSidecarDesktopHostOffersWhatWasDeletedElsewhere(t *testing.T) {
	test := newTestingDesktop(t, true, map[string]string{testingDesktopTeam: testingDesktopMember})
	test.untilOnline()
	test.serverEnds(testingWriteNetworkDeleted)
	test.untilSignOut(SidecarSignOutNoticeDeleted)
	test.appSignsOut()
	page := test.host.OpenDeletedNetworkViewController()
	defer page.Close()
	page.Start()
	test.eventually("the page offers it", func() bool {
		shown := page.GetSnapshot()
		return shown.StateId == SidecarDeletedNetworkOffer && shown.NetworkName == "works" && shown.KindId == SidecarDeletedNetworkTeam && shown.CanErase
	})
	if len(test.erased()) != 0 {
		t.Fatal("something went without a yes")
	}
	test.host.NoticeSeen()
	test.until("the notice was seen", func(snapshot *SidecarDesktopHostSnapshot) bool {
		return snapshot.SignOutNoticeId == SidecarSignOutNoticeNone
	})
	page.Erase(testingDesktopTeam)
	test.eventually("it goes", func() bool { return !test.keeps(testingDesktopTeam) && len(test.records()) == 0 })
	test.eventually("the services stop", func() bool { return !test.services.isInApp() })
}

// Another device signed this computer out. ur says no more than that it isn't paired, and nothing else asks the server for as
// long as nobody opens a page that does: the host asks, once, and again as the person comes back.
func TestSidecarDesktopHostAsksWhetherTheSignInStands(t *testing.T) {
	for _, c := range []struct {
		name  string
		write func(w http.ResponseWriter)
		ends  bool
	}{
		{"it was ended elsewhere", testingWriteSessionRevoked, true},
		{"it stands", func(w http.ResponseWriter) { testingDesktopDeleted("")(w) }, false},
		{"the server is out of order", func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			networks := map[string]string{testingDesktopTeam: testingDesktopMember}
			test := newTestingDesktop(t, true, networks)
			test.untilOnline()
			asked := 0
			test.set(func() {
				test.answers["/network/sessions"] = func(w http.ResponseWriter) {
					test.set(func() { asked += 1 })
					c.write(w)
				}
			})
			times := func() (count int) {
				test.set(func() { count = asked })
				return
			}
			test.host.Retry()
			test.untilOnline()
			connect.AssertEqual(t, times(), 0)
			test.set(func() { delete(networks, testingDesktopTeam) })
			test.host.Retry()
			if c.ends {
				test.untilSignOut(SidecarSignOutNoticeRemote)
				connect.AssertEqual(t, times(), 1)
				return
			}
			notPaired := func(snapshot *SidecarDesktopHostSnapshot) bool {
				return snapshot.ReasonId == SidecarDaemonReasonNotPaired
			}
			test.until("it isn't paired", notPaired)
			test.eventually("the server is asked", func() bool { return times() == 1 })
			// ur says the same again and again, and the server isn't asked over it
			for range 3 {
				test.host.Retry()
				test.until("it still isn't paired", notPaired)
			}
			connect.AssertEqual(t, times(), 1)
			test.host.SetForeground(false)
			test.host.SetForeground(true)
			test.eventually("the server is asked again", func() bool { return times() == 2 })
			if snapshot := test.host.GetSnapshot(); snapshot.SignOutId != 0 || !snapshot.SignedIn {
				t.Fatalf("an answer that ends nothing signed out: %+v", snapshot)
			}
		})
	}
}

// The answer to a deletion was lost, and the server then says that the network is gone: the person said yes to that here.
func TestSidecarDesktopHostTakesALostAnswerForAYes(t *testing.T) {
	test := newTestingDesktop(t, false, map[string]string{testingDesktopOwn: testingDesktopUser})
	test.untilOnline()
	if err := test.deletes(false, func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }); err == nil {
		t.Fatal("the answer wasn't lost")
	}
	if snapshot := test.host.GetSnapshot(); snapshot.SignOutId != 0 || !test.keeps(testingDesktopOwn) {
		t.Fatalf("nobody knows that it is gone: %+v", snapshot)
	}
	test.serverEnds(testingWriteNetworkDeleted)
	test.untilSignOut(SidecarSignOutNoticeNone)
	if test.keeps(testingDesktopOwn) || len(test.records()) != 0 {
		t.Fatal("something of it is still here")
	}
}

// The first try's answer was lost, and the server refused the second: the Team stood. Its end by somebody else later erases
// nothing here without the person's yes. A second try that the server took no sign-in for says nothing of the first.
func TestSidecarDesktopHostForgetsALostAnswerAfterARefusal(t *testing.T) {
	for _, c := range []struct {
		name    string
		again   func(w http.ResponseWriter)
		erases  bool
		notices string
	}{
		{"refused", func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) }, false, SidecarSignOutNoticeDeleted},
		{"not looked at", func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) }, true, SidecarSignOutNoticeNone},
	} {
		t.Run(c.name, func(t *testing.T) {
			test := newTestingDesktop(t, true, map[string]string{testingDesktopTeam: testingDesktopMember})
			test.untilOnline()
			if err := test.deletes(true, func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }); err == nil {
				t.Fatal("the answer wasn't lost")
			}
			if err := test.deletes(true, c.again); err == nil {
				t.Fatal("the second try went through")
			}
			test.serverEnds(testingWriteNetworkDeleted)
			test.untilSignOut(c.notices)
			if test.keeps(testingDesktopTeam) == c.erases {
				t.Fatalf("erased here: %t", c.erases)
			}
		})
	}
}

// A refusal deletes nothing, and the person stays signed in.
func TestSidecarDesktopHostKeepsWhatWasNotDeleted(t *testing.T) {
	test := newTestingDesktop(t, false, map[string]string{testingDesktopOwn: testingDesktopUser})
	session := test.untilOnline().SessionId
	if err := test.deletes(false, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":{"code":"last_team_owner","message":"Choose another Owner"}}`))
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if snapshot := test.host.GetSnapshot(); snapshot.SessionId != session || snapshot.SignOutId != 0 || snapshot.Erasing || len(test.erased()) != 0 || len(test.records()) != 0 {
		t.Fatalf("%+v", snapshot)
	}
}

// Leaving a Team signs out by itself and names it. What is over of somebody who signed in meanwhile signs nobody out.
func TestSidecarDesktopHostSignsOutOfATeamThatWasLeft(t *testing.T) {
	test := newTestingDesktop(t, true, map[string]string{testingDesktopTeam: testingDesktopMember})
	test.untilOnline()
	left := test.api.GetByJwt()
	test.api.leftTeam(left, testingDesktopTeam, "works")
	if snapshot := test.untilSignOut(SidecarSignOutNoticeLeftTeam); snapshot.SignOutNoticeName != "works" || snapshot.DeletedNetworkId != "" {
		t.Fatalf("%+v", snapshot)
	}
	test.appSignsOut()
	test.signIn(false)
	signedIn := test.until("the next person", func(snapshot *SidecarDesktopHostSnapshot) bool {
		return snapshot.SignedIn && snapshot.SignOutNoticeId == ""
	})
	test.api.leftTeam(left, testingDesktopTeam, "works")
	time.Sleep(20 * time.Millisecond)
	if snapshot := test.host.GetSnapshot(); snapshot.SignOutId != 0 || snapshot.NetworkId != signedIn.NetworkId {
		t.Fatalf("somebody else was signed out: %+v", snapshot)
	}
	// the answer came after they had signed in, so the end names their own sign-in
	test.api.leftTeam(test.api.GetByJwt(), testingDesktopTeam, "works")
	time.Sleep(20 * time.Millisecond)
	if snapshot := test.host.GetSnapshot(); snapshot.SignOutId != 0 || snapshot.NetworkId != signedIn.NetworkId {
		t.Fatalf("signed out of a network that nobody left: %+v", snapshot)
	}
}

// The pages for which the account's own sign-in is asked, and no others: the network's own work never waits for it.
func TestSidecarPageAsksAccountSignIn(t *testing.T) {
	for _, pageId := range []string{SidecarPageTeam, SidecarPageDeviceApproval, SidecarPageTeamGroup, SidecarPageTeamRoleRights, SidecarPageStorageRestore, SidecarPageConnectedApps} {
		if !SidecarPageAsksAccountSignIn(pageId) {
			t.Errorf("%s asks", pageId)
		}
	}
	for _, pageId := range []string{"", "BO1", "T1", "S1"} {
		if SidecarPageAsksAccountSignIn(pageId) {
			t.Errorf("%q doesn't ask", pageId)
		}
	}
	if len(sidecarAccountSignInPages) != len(slices.Compact(slices.Sorted(slices.Values(sidecarAccountSignInPages)))) {
		t.Error("a page is in the list twice")
	}
}
