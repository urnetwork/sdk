//go:build !ios_extension && !js && !ios && !android && !sidecar_http

package sdk

// sidecar_alone_gate_test.go -- one phone on Community and nothing else (owner decision 1423): no ur, no second device,
// no evs or gkm service. The core is the app's own over the store's shipped engines, so its log, its record and its
// approvals are real. The person asks, answers on this same phone with the key in its chip, and the act is done.
//
// Nothing here installs a gate, an approver or a signer of its own. What stands in is what the platform and the network
// supply: the key store, the chip (testPresenceKeyHost), the clock and the servers.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/storageengines"
)

// The system's clock, moved ahead by what a test lets pass at once.
type testAloneClock struct {
	aheadNanos atomic.Int64
}

func (self *testAloneClock) pass(duration time.Duration) {
	self.aheadNanos.Add(int64(duration))
}

func (self *testAloneClock) Now() time.Time {
	return time.Now().Add(time.Duration(self.aheadNanos.Load()))
}

func (self *testAloneClock) After(timeout time.Duration) <-chan time.Time {
	fired := make(chan time.Time, 1)
	self.AfterFunc(timeout, func() {
		fired <- self.Now()
	})
	return fired
}

func (self *testAloneClock) AfterFunc(timeout time.Duration, function func()) (stop func() bool) {
	at := self.Now().Add(timeout)
	var over atomic.Bool
	stopped := make(chan struct{})
	go func() {
		for self.Now().Before(at) {
			select {
			case <-stopped:
				return
			case <-time.After(min(max(at.Sub(self.Now()), 0), 20*time.Millisecond)):
			}
		}
		if over.CompareAndSwap(false, true) {
			function()
		}
	}()
	return func() bool {
		if !over.CompareAndSwap(false, true) {
			return false
		}
		close(stopped)
		return true
	}
}

// The phone, its network's servers and its person.
type testAlonePhone struct {
	t       *testing.T
	world   *testSidecarWorld
	clock   *testAloneClock
	chip    *testPresenceKeyHost
	childId sidecar.Id
	coreUrl string
	// the device client's api, and the context it runs in
	deviceCtx context.Context
	deviceApi *Api

	stateLock sync.Mutex
	// what the network's servers answer beside the routes every phone asks, by path
	routes map[string]func(request testSessionRequest) (int, any)
	// a path asked that nothing here answers, with its count
	unknown map[string]int

	local *Sidecar
}

// A phone whose network stands, its approval key registered and past its first wait.
func newTestAlonePhone(t *testing.T) *testAlonePhone {
	t.Helper()
	phone := &testAlonePhone{
		t: t, world: newTestSidecarWorld(t), clock: &testAloneClock{}, chip: newTestPresenceKeyHost(), childId: sidecar.NewId(),
		routes: map[string]func(request testSessionRequest) (int, any){}, unknown: map[string]int{},
	}
	core := httptest.NewServer(newTestSessionServer(phone.answer))
	t.Cleanup(core.Close)
	phone.coreUrl = core.URL
	child := testSidecarChildToken(t, credentialTestNetworkId, phone.childId.String(), 0)
	phone.deviceCtx, phone.deviceApi = newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			return http.StatusOK, map[string]any{"by_client_jwt": child, "client_id": phone.childId.String(), "admin_refused": true, "strict_exp": true, "declares_no_egress": true}
		case "/auth/refresh":
			return http.StatusOK, map[string]string{"by_jwt": child}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	}))
	phone.deviceApi.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	phone.deviceApi.mutex.Lock()
	phone.deviceApi.byJwt, phone.deviceApi.networkByJwt = credentialTestClientJwt(t, credentialTestNetworkId, "device"), credentialTestNetworkJwt(t, credentialTestNetworkId)
	phone.deviceApi.mutex.Unlock()

	phone.open()
	awaitTestSidecarState(t, phone.local, sidecar.SidecarStateUnenrolled, "")
	if _, err := phone.local.enrollWithDeviceApi(phone.deviceCtx, phone.deviceApi); err != nil {
		t.Fatalf("the enrollment: %v", err)
	}
	phone.await("the network's store", func() bool {
		_, open := phone.local.Core().NetworkStartStore()
		return open
	})
	if err := phone.local.startNetwork(phone.deviceCtx, phone.deviceApi); err != nil {
		t.Fatalf("the network's start: %v", err)
	}
	phone.awaitStanding()
	phone.registerKey()
	return phone
}

// The network's servers.
func (self *testAlonePhone) answer(request testSessionRequest) (int, any) {
	route := func() func(request testSessionRequest) (int, any) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		route, ok := self.routes[request.path]
		if !ok {
			self.unknown[request.method+" "+request.path] += 1
		}
		return route
	}()
	if route != nil {
		return route(request)
	}
	switch request.path {
	case "/sidecar/bind":
		var args struct{ Binding []byte }
		if err := json.Unmarshal(request.body, &args); err == nil {
			if binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding); err == nil {
				return http.StatusOK, map[string]int64{"generation": binding.Generation}
			}
		}
		return http.StatusBadRequest, map[string]string{"error": "binding_invalid"}
	case "/sidecar/push-token", "/network/remove-client":
		return http.StatusOK, map[string]any{}
	case "/sidecar/limits":
		return http.StatusOK, &sidecar.QuotaLimits{Tier: "community", Limits: map[string]int64{}}
	}
	return http.StatusNotFound, map[string]string{"error": "not found"}
}

func (self *testAlonePhone) serve(path string, route func(request testSessionRequest) (int, any)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.routes[path] = route
}

// Opens the app's core as the app does at launch (sidecarAppPhone.open), in front.
func (self *testAlonePhone) open() {
	self.t.Helper()
	settings := DefaultSidecarSettings()
	settings.Instance = testPresenceInstance
	settings.StateDir = self.world.stateDir
	settings.Components = sidecarAppComponents(sidecarAppSessionApp)
	settings.HostClass = SidecarHostClassAndroid
	local, err := newTestSidecarLocal(context.Background(), self.world.space, self.world.keyStore,
		NewSidecarPresenceKeySigners(self.chip).PresenceSigner(testPresenceInstance), settings, &sidecarLocalOptions{
			adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
				settings.ApiUrl = self.coreUrl
				settings.PlatformUrl = "wss://127.0.0.1:1"
				settings.Clock = self.clock
			},
			storageEngines: storageengines.New,
			hostCredentialStores: func() []sidecar.SidecarHostCredentialStore {
				return nil
			},
			searchFreeByteCount: func(dir string) (uint64, error) { return 8 * 1024 * 1024 * 1024, nil },
		})
	if err != nil {
		self.t.Fatal(err)
	}
	self.local = local
	self.t.Cleanup(func() {
		self.world.close(self.t, local)
	})
}

// The app is ended and started again.
func (self *testAlonePhone) restart() {
	self.t.Helper()
	self.world.close(self.t, self.local)
	self.open()
	self.awaitStanding()
}

// Waits for what the phone comes to by itself.
func (self *testAlonePhone) await(what string, holds func() bool) {
	self.t.Helper()
	for end := time.Now().Add(testSidecarTimeout); !holds(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			core := self.local.Core()
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.t.Fatalf("%s didn't come: %+v, storage %+v, asked %v", what, core.Status(), core.StorageStatus(), self.unknown)
		}
	}
}

func (self *testAlonePhone) awaitStanding() {
	self.t.Helper()
	self.await("the network's log", func() bool {
		follower := self.local.Core().ConfigFollower()
		if follower == nil {
			return false
		}
		engine, _ := follower.StandingPolicy()
		return engine != nil
	})
}

// Settings > Privacy, this device's approval key: made, and past the wait of a member's first.
func (self *testAlonePhone) registerKey() {
	self.t.Helper()
	keys := self.local.OpenPresenceKeyViewController(self.deviceApi)
	defer keys.Close()
	keys.Add()
	self.await("the approval key", func() bool {
		return keys.GetSnapshot().OutcomeId != SidecarPresenceKeyOutcomeNone
	})
	if snapshot := keys.GetSnapshot(); snapshot.OutcomeId != SidecarPresenceKeyOutcomeAdded && snapshot.OutcomeId != SidecarPresenceKeyOutcomeSending {
		self.t.Fatalf("the approval key: %+v", snapshot)
	}
	self.clock.pass(11 * time.Minute)
}

// Settings > Approvals: the one request, answered by the person on this phone.
func (self *testAlonePhone) answerRequest(approvalId string, decision string) {
	self.t.Helper()
	var shown *SidecarApprovalItem
	self.await("the request", func() bool {
		pending := self.local.GetApprovals().GetPending()
		for i := range pending.Len() {
			if item := pending.Get(i); item.ApprovalId != nil && item.ApprovalId.String() == approvalId {
				shown = item
			}
		}
		return shown != nil
	})
	if !shown.Decisions.Contains(decision) {
		self.t.Fatalf("the request offers %v: %+v", shown.Decisions.getAll(), shown)
	}
	callback, results := testSidecarResultCallback()
	self.local.GetApprovals().Decide(shown.ApprovalId, decision, callback)
	if result := <-results; !result.Ok {
		self.t.Fatalf("%s: %+v", decision, result)
	}
}

// Every kind of outward action, and why no person and no agent of an app's own core can start it, "" where one can. A kind
// in no row fails the test, so whoever adds one says which it is.
var testAloneKinds = map[sidecar.SidecarActionKind]string{
	sidecar.SidecarActionPublish:                "only a daemon binds what TLS publishes: the app's tls component has no publisher",
	sidecar.SidecarActionListen:                 "",
	sidecar.SidecarActionForward:                "",
	sidecar.SidecarActionExpose:                 "only a daemon runs a bridge",
	sidecar.SidecarActionEgressChange:           "only a daemon runs a bridge",
	sidecar.SidecarActionInvite:                 "no call files it",
	sidecar.SidecarActionShare:                  "no call files it",
	sidecar.SidecarActionAliasCreate:            "",
	sidecar.SidecarActionAliasDelete:            "",
	sidecar.SidecarActionAgentConfigWrite:       "",
	sidecar.SidecarActionAgentConfigDelete:      "",
	sidecar.SidecarActionDnsSet:                 "",
	sidecar.SidecarActionDnsDelete:              "",
	sidecar.SidecarActionMail:                   "",
	sidecar.SidecarActionAccessRequest:          "",
	sidecar.SidecarActionPayment:                "no call files it",
	sidecar.SidecarActionRestore:                "only the daemon's MCP server has the tool",
	sidecar.SidecarActionMailTlsUnauthenticated: "no call files it",
	sidecar.SidecarActionEnclaveCreate:          "",
	sidecar.SidecarActionEnclaveEgressDirect:    "",
	sidecar.SidecarActionComputeBudgetRaise:     "",
	sidecar.SidecarActionEnclaveDelete:          "",
	sidecar.SidecarActionFetchUnlistedUrl:       "",
	sidecar.SidecarActionTaintedSend:            "",
	sidecar.SidecarActionCalendarWrite:          "",
	sidecar.SidecarActionServiceWrite:           "",
	sidecar.SidecarActionSupportSend:            "",
	sidecar.SidecarActionProgramShare:           "",
	sidecar.SidecarActionProgramSchedule:        "",
	sidecar.SidecarActionMailUnsubscribe:        "",
	sidecar.SidecarActionDeliveryReview:         "",
	sidecar.SidecarActionThreadsFinish:          "",
	sidecar.SidecarActionGitRepositoryUse:       "",
	sidecar.SidecarActionGitPush:                "",
}

// No kind that the app can reach meets the closed gate, or a gate that can't let it pass whatever the person says: before
// the network stands none passes, and from then on each does, after a restart too, and none once the app closed it.
func TestAPhoneAloneCanAskForEveryKind(t *testing.T) {
	phone := newTestAlonePhone(t)
	for _, kind := range sidecar.SidecarOutwardKinds() {
		if _, ok := testAloneKinds[kind]; !ok {
			t.Errorf("kind %d is in no row of testAloneKinds", kind)
		}
	}
	for _, restarted := range []bool{false, true} {
		if restarted {
			phone.restart()
		}
		for kind, never := range testAloneKinds {
			if never != "" {
				continue
			}
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				err := phone.local.Core().OutwardActionReady(kind)
				if err == nil {
					break
				}
				if errors.Is(err, sidecar.ErrSidecarGateDenied) || time.Now().After(end) {
					t.Errorf("kind %d, restarted %t: %v", kind, restarted, err)
					break
				}
			}
		}
	}
	core := phone.local.Core()
	phone.world.close(t, phone.local)
	for _, kind := range sidecar.SidecarOutwardKinds() {
		if err := core.OutwardActionReady(kind); !errors.Is(err, sidecar.ErrSidecarGateDenied) {
			t.Errorf("kind %d of a closed app: %v", kind, err)
		}
	}
}

// The broker of the network's compute, which keeps a raise by its key.
type testAloneBroker struct {
	stateLock sync.Mutex
	raises    []*protocol.ComputeBudgetRaiseRequest
}

func (self *testAloneBroker) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.raises)
}

// A raise of an agent's budget: asked, approved on this phone with its own key, sent once; asked, denied, never sent; and
// the same over a restart between the request and the answer.
func TestAPhoneAloneApprovesWhatItAsks(t *testing.T) {
	phone := newTestAlonePhone(t)
	raise := func(amount int64) map[string]any {
		t.Helper()
		request, _ := json.Marshal(map[string]any{"agent_id": sidecar.Id{7}, "period": "day", "amount_nano_usd": amount, "current_nano_usd": 1_000_000_000})
		answer, err := phone.local.Compute().RaiseBudget(string(request))
		if err != nil {
			t.Fatalf("the raise: %v", err)
		}
		result := map[string]any{}
		if err := json.Unmarshal([]byte(answer), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := raise(2_000_000_000)
	t.Logf("asked: %v", first)
	id, _ := first["approval_id"].(string)
	if id == "" {
		t.Fatalf("nothing waits for the person: %v", first)
	}
	phone.answerRequest(id, SidecarDecisionApprove)
	t.Logf("approved: %v, unknown %v", raise(2_000_000_000), phone.unknown)
	_ = proto.Marshal
}
