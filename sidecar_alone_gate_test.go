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
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/storageengines"
)

// How long a phone may take to act on its person's answer, over the app's end too, in real time.
var testAloneAnswerTimeout = testSidecarTimeout * 2 / 3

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
	broker  *testAloneBroker
	zone    *testAloneZone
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
	mailOn  bool

	local *Sidecar
}

// A phone whose network stands, its approval key registered.
func newTestAlonePhone(t *testing.T) *testAlonePhone {
	t.Helper()
	phone := newTestAlonePhoneWithoutKey(t)
	phone.registerKey()
	return phone
}

// A phone whose network stands, and whose person made no approval key.
func newTestAlonePhoneWithoutKey(t *testing.T) *testAlonePhone {
	t.Helper()
	phone := &testAlonePhone{
		t: t, world: newTestSidecarWorld(t), clock: &testAloneClock{}, chip: newTestPresenceKeyHost(), broker: newTestAloneBroker(t), zone: newTestAloneZone(t),
		childId: sidecar.NewId(),
		routes:  map[string]func(request testSessionRequest) (int, any){}, unknown: map[string]int{},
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
	return phone
}

// What api says of a network on Community, enforced (§20.4, §20.5): its store is on its own devices.
func testAloneLimits() *sidecar.QuotaLimits {
	hosted := false
	return &sidecar.QuotaLimits{Tier: "free", Enforced: true, StorageHosted: &hosted, Limits: map[string]int64{
		"acl_rules": 50, "acl_requests": 1, "config_admissions": 50, "config_statements_per_day": 2000,
		"mail_burners_active": 10, "mail_burner_creates_per_day": 3,
	}}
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
	case "/oauth/token":
		return http.StatusOK, map[string]any{
			"access_token": "a-service-token-of-the-test", "issued_token_type": "urn:ietf:params:oauth:token-type:access_token", "token_type": "DPoP", "expires_in": 300,
		}
	case "/sidecar/label":
		return http.StatusOK, map[string]any{"network_id": credentialTestNetworkId, "label": "k7mq2x9d"}
	case "/mail/status":
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return http.StatusOK, map[string]any{"enabled": self.mailOn, "storage_full": false, "spent": false, "direct_mx": false, "strict_domains": []string{}}
	case "/mail/enable":
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.mailOn = true
		return http.StatusOK, map[string]any{"enabled_time": int64(1_790_000_000_000)}
	case "/sidecar/push-token", "/network/remove-client":
		return http.StatusOK, map[string]any{}
	case "/sidecar/limits":
		return http.StatusOK, testAloneLimits()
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
				// where the app's host names a service, the test's own server stands there instead, and nowhere else
				for service, at := range map[*string]string{
					&settings.ApiUrl: self.coreUrl,
					// what the broker and the zone service take a token of
					&settings.AuthUrl:                 self.coreUrl,
					&settings.PlatformUrl:             "wss://127.0.0.1:1",
					&settings.DnsUrl:                  self.zone.server.URL,
					&settings.Infer.ComputeServiceUrl: self.broker.server.URL,
				} {
					if *service == "" {
						self.t.Errorf("the app's host names no service where %s stands in the test", at)
						continue
					}
					*service = at
				}
				settings.Connect.Platform = &testAlonePlatform{broker: self.broker}
				settings.Clock = self.clock
			},
			// an app's build links them by itself (sidecar_storage_engines_app.go), and this test's build is no app's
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
	local.SetGivenFolderHost(&testGivenFolderApp{root: self.t.TempDir()})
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
			self.t.Fatalf("%s didn't come: asked in vain %v, %+v, storage %+v", what, self.unknown, core.Status(), core.StorageStatus())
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

// Settings > Privacy, this device's approval key: made, and good from that moment on. The person has no other device and no
// recovery code, so the page asks for a code first (DESIGN.md §16.6), and they go on without one.
func (self *testAlonePhone) registerKey() {
	self.t.Helper()
	keys := self.local.OpenPresenceKeyViewController(self.deviceApi)
	defer keys.Close()
	keys.Start()
	self.await("the page's offer of an approval key", func() bool {
		snapshot := keys.GetSnapshot()
		return snapshot.CanAdd && snapshot.AsksRecoveryCode
	})
	keys.AddWithoutRecoveryCode()
	self.await("the approval key", func() bool {
		return keys.GetSnapshot().OutcomeId != SidecarPresenceKeyOutcomeNone
	})
	if snapshot := keys.GetSnapshot(); snapshot.OutcomeId != SidecarPresenceKeyOutcomeAdded {
		self.t.Fatalf("the approval key: %+v", snapshot)
	}
	// the first read after it, with nothing in between
	self.await("the page's own read", func() bool { return keys.GetSnapshot().StateId != "" })
	if snapshot := keys.GetSnapshot(); snapshot.StateId != SidecarPresenceKeyOk {
		self.t.Fatalf("the page right after the key was added: %+v", snapshot)
	}
}

// Settings > Approvals: the request, and the person's answer to it on this phone.
func (self *testAlonePhone) decide(approvalId string, decision string) *SidecarResult {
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
	callback, results := testSidecarResultCallback()
	self.local.GetApprovals().DecideRequest(shown.ApprovalId, shown.RequestSha256, decision, nil, callback)
	return <-results
}

// Every kind of outward action, and why no person and no agent of an app's own core can start it, "" where one can. A kind
// in no row fails the test, so whoever adds one says which it is.
var testAloneKinds = map[sidecar.SidecarActionKind]string{
	sidecar.SidecarActionPublish:                "only a daemon binds what TLS publishes: the app's tls component has no publisher",
	sidecar.SidecarActionListen:                 "",
	sidecar.SidecarActionForward:                "",
	sidecar.SidecarActionExpose:                 "only a daemon runs a bridge",
	sidecar.SidecarActionEgressChange:           "",
	sidecar.SidecarActionInvite:                 "no call files it",
	sidecar.SidecarActionShare:                  "no call files it",
	sidecar.SidecarActionAliasCreate:            "",
	sidecar.SidecarActionAliasDelete:            "",
	sidecar.SidecarActionAgentConfigWrite:       "",
	sidecar.SidecarActionAgentConfigDelete:      "",
	sidecar.SidecarActionDnsSet:                 "only the daemon's MCP server has the tool; the gate lets it pass (TestAPhoneAloneWritesItsZone)",
	sidecar.SidecarActionDnsDelete:              "only the daemon's MCP server has the tool; the gate lets it pass (TestAPhoneAloneWritesItsZone)",
	sidecar.SidecarActionMail:                   "",
	sidecar.SidecarActionAccessRequest:          "",
	sidecar.SidecarActionPayment:                "no call files it",
	sidecar.SidecarActionRestore:                "only the daemon's MCP server has the tool",
	sidecar.SidecarActionMailTlsUnauthenticated: "",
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
	sidecar.SidecarActionAssistantUse:           "only a daemon serves an outside assistant",
	sidecar.SidecarActionGivenFolderChange:      "",
}

// The page a kind is asked from, whose first read brings the kind's part of the core, before anything can be asked there.
var testAloneFirstUse = map[sidecar.SidecarActionKind]func(phone *testAlonePhone){
	sidecar.SidecarActionAliasCreate:         testAloneMailPage,
	sidecar.SidecarActionAliasDelete:         testAloneMailPage,
	sidecar.SidecarActionEnclaveDelete:       testAloneCloudPage,
	sidecar.SidecarActionEgressChange:        testAloneCloudPage,
	sidecar.SidecarActionEnclaveEgressDirect: testAloneCloudPage,
}

func testAloneMailPage(phone *testAlonePhone) {
	_ = testAloneMailDo(phone, func(mail sidecarMailBackend) error {
		_, err := mail.burners(context.Background())
		return err
	})
}

// The machines themselves aren't sold in the test; the page asks for them all the same.
func testAloneCloudPage(phone *testAlonePhone) {
	_, _ = phone.local.Enclaves().Machines()
}

// No kind that the app can reach meets the closed gate, or a gate that can't let it pass whatever the person says: before
// the network stands none passes, and from then on each does, after a restart too, and none once the app closed it.
func TestAPhoneAloneCanAskForEveryKind(t *testing.T) {
	phone := newTestAlonePhone(t)
	phone.turnMailOn()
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
				if open := testAloneFirstUse[kind]; errors.Is(err, sidecar.ErrApprovalNoLookup) && open != nil {
					open(phone)
					err = phone.local.Core().OutwardActionReady(kind)
				}
				if err == nil {
					break
				}
				if errors.Is(err, sidecar.ErrApprovalNoLookup) && kind == sidecar.SidecarActionMailUnsubscribe {
					// the act brings its own look-up right before it asks (TestMailUnsubscribeSpendsAPersonsApproval)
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

// The network's compute broker, over TLS, reached as an app reaches it: a raise is kept by its key, as the broker keeps
// it, whatever the answer comes to.
type testAloneBroker struct {
	server *httptest.Server

	stateLock sync.Mutex
	// what each key raised, in the order the keys came
	keys    []string
	answers map[string]*protocol.ComputeBudgetRaiseAnswer
	// takes no request in: the outage of a broker whose answer nobody has
	away bool
	// keeps the raise, and its answer is lost
	loses bool
}

func newTestAloneBroker(t *testing.T) *testAloneBroker {
	broker := &testAloneBroker{answers: map[string]*protocol.ComputeBudgetRaiseAnswer{}}
	broker.server = httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		raise := &protocol.ComputeBudgetRaiseRequest{}
		if request.URL.Path != "/v1/budget/raise" || proto.Unmarshal(body, raise) != nil {
			http.Error(writer, `{"code":"invalid"}`, http.StatusBadRequest)
			return
		}
		answer, loses := broker.raise(request.Header.Get("Idempotency-Key"), raise)
		switch {
		case answer == nil:
			http.Error(writer, `{"code":"unavailable"}`, http.StatusServiceUnavailable)
		case loses:
			if connection, _, err := http.NewResponseController(writer).Hijack(); err == nil {
				connection.Close()
			}
		default:
			encoded, _ := proto.Marshal(answer)
			writer.Header().Set("Content-Type", "application/x-protobuf")
			writer.Write(encoded)
		}
	}))
	t.Cleanup(broker.server.Close)
	return broker
}

func (self *testAloneBroker) raise(key string, raise *protocol.ComputeBudgetRaiseRequest) (*protocol.ComputeBudgetRaiseAnswer, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.away {
		return nil, false
	}
	answer, ok := self.answers[key]
	if !ok {
		action, err := sidecar.ParseStoredCanonicalAction(raise.GetAction())
		if err != nil || len(raise.GetDecisions()) == 0 {
			return nil, false
		}
		decision, err := sidecar.ParseStoredApprovalDecision(raise.GetDecisions()[0])
		if err != nil {
			return nil, false
		}
		budget := action.Action.GetBudget()
		answer = &protocol.ComputeBudgetRaiseAnswer{
			ApprovalId: decision.Decision.GetApprovalId(), SubjectId: budget.GetAgentId(), Period: budget.GetPeriod(),
			Amount: budget.GetAmount(), ExpireMs: time.Now().Add(24 * time.Hour).UnixMilli(),
		}
		self.answers[key] = answer
		self.keys = append(self.keys, key)
	}
	return answer, self.loses
}

func (self *testAloneBroker) set(away bool, loses bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.away, self.loses = away, loses
}

// How many raises stand.
func (self *testAloneBroker) count() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.keys)
}

// A client that reaches nobody, as this phone has no other device to reach, and a way to the broker.
type testAlonePlatform struct {
	broker *testAloneBroker
}

func (self *testAlonePlatform) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	client := connect.NewClient(ctx, args.ClientId, connect.NewNoContractClientOob(), args.ClientSettings)
	args.ApplyProvide(client)
	never := make(chan struct{})
	return &sidecar.SidecarPlatformClient{
		Client:       client,
		SetAuth:      func(auth *connect.ClientAuth) {},
		Connected:    func() (bool, <-chan struct{}) { return false, never },
		CloseAndWait: client.CloseAndWait,
	}, nil
}

func (self *testAlonePlatform) ComputeTransport() http.RoundTripper {
	return self.broker.server.Client().Transport
}

// Settings > Bot > Budget: asks a raise of an agent's budget to amount, answered with the outcome and the request.
func (self *testAlonePhone) raise(amount int64) (string, string, error) {
	self.t.Helper()
	request, err := json.Marshal(map[string]any{
		"agent_id": sidecar.Id{7}, "period": "day", "amount_nano_usd": amount, "current_nano_usd": 1_000_000_000,
	})
	if err != nil {
		self.t.Fatal(err)
	}
	encoded, err := self.local.Compute().RaiseBudget(string(request))
	if err != nil {
		return "", "", err
	}
	answer := &sidecar.ComputeBudgetRaiseResult{}
	if err := json.Unmarshal([]byte(encoded), answer); err != nil {
		self.t.Fatal(err)
	}
	if answer.ApprovalId == nil {
		return answer.Outcome, "", nil
	}
	return answer.Outcome, answer.ApprovalId.String(), nil
}

func (self *testAlonePhone) mustWait(amount int64) string {
	self.t.Helper()
	outcome, approvalId, err := self.raise(amount)
	if err != nil || outcome != sidecar.ComputeBudgetRaisePending || approvalId == "" {
		self.t.Fatalf("a raise waits for the person: %q %q %v", outcome, approvalId, err)
	}
	return approvalId
}

// Asks for a raise that its person has answered, again while the answer isn't read back from this phone's record yet, as
// the page does on each change. What waits then is the same request, and no longer than a person looks at a page: well
// under the half minute from one poll of the record to the next.
func (self *testAlonePhone) raiseAnswered(amount int64, approvalId string) (string, error) {
	self.t.Helper()
	for end := time.Now().Add(testAloneAnswerTimeout); ; time.Sleep(50 * time.Millisecond) {
		outcome, waits, err := self.raise(amount)
		if err != nil || outcome != sidecar.ComputeBudgetRaisePending || time.Now().After(end) {
			return outcome, err
		}
		if waits != approvalId {
			self.t.Fatalf("asked again it filed another request: %s, %s", approvalId, waits)
		}
	}
}

// One act on a phone that is all its network has, on Community: asked, it waits; approved on this phone, it is done once;
// denied, never; and neither the app's end in between nor the phone's sleep changes that.
func TestAPhoneAloneApprovesWhatItAsks(t *testing.T) {
	phone := newTestAlonePhone(t)
	broker := phone.broker

	first := phone.mustWait(2_000_000_000)
	if again := phone.mustWait(2_000_000_000); again != first || broker.count() != 0 {
		t.Fatalf("asked again it filed another request, or was done: %s, %s, %d", first, again, broker.count())
	}
	// without the person's finger nothing is approved
	phone.chip.set(func() { phone.chip.signId = SidecarPresenceKeyRefused })
	if result := phone.decide(first, SidecarDecisionApprove); result.Ok || result.Code != SidecarCodeRevokeCancelled {
		t.Fatalf("approved without the person, or refused for another reason: %+v", result)
	}
	phone.chip.set(func() { phone.chip.signId = SidecarPresenceKeyOk })
	if _, _, err := phone.raise(2_000_000_000); err != nil || broker.count() != 0 {
		t.Fatalf("done without the person: %v, %d", err, broker.count())
	}
	// the app ends and the phone sleeps between the request and the answer
	phone.restart()
	phone.clock.pass(2 * time.Minute)
	if result := phone.decide(first, SidecarDecisionApprove); !result.Ok {
		t.Fatalf("the approval: %+v", result)
	}
	// and the app ends right after the answer, which it finds in its first seconds when it is opened again
	phone.restart()
	if outcome, err := phone.raiseAnswered(2_000_000_000, first); err != nil || outcome != sidecar.ComputeBudgetRaiseDone || broker.count() != 1 {
		t.Fatalf("the approved raise: %q %v, %d", outcome, err, broker.count())
	}
	// it holds: pressed again it is done already, and files nothing
	if outcome, waits, err := phone.raise(2_000_000_000); err != nil || outcome != sidecar.ComputeBudgetRaiseDone || waits != "" || broker.count() != 1 {
		t.Fatalf("one approval did it twice: %q %q %v, %d", outcome, waits, err, broker.count())
	}

	denied := phone.mustWait(3_000_000_000)
	phone.restart()
	if result := phone.decide(denied, SidecarDecisionDeny); !result.Ok {
		t.Fatalf("the refusal: %+v", result)
	}
	for _, restarted := range []bool{false, true} {
		if restarted {
			phone.restart()
		}
		if _, err := phone.raiseAnswered(3_000_000_000, denied); !errors.Is(err, sidecar.ErrApprovalDenied) || broker.count() != 1 {
			t.Fatalf("after the refusal, restarted %t: %v, %d", restarted, err, broker.count())
		}
	}
	// the refusal ended that request alone: the person's next press asks anew
	if next := phone.mustWait(3_000_000_000); next == denied || broker.count() != 1 {
		t.Fatalf("pressed again after the refusal: %s, %s, %d", denied, next, broker.count())
	}
}

// An act whose end the phone never saw stays spent, over a restart that can't find it out either: the same act goes on
// under its one key, another needs its own approval, and once the broker answers, it was done once.
func TestAPhoneAloneSpendsAnUnseenEndOnce(t *testing.T) {
	phone := newTestAlonePhone(t)
	broker := phone.broker
	first := phone.mustWait(2_000_000_000)
	if result := phone.decide(first, SidecarDecisionApprove); !result.Ok {
		t.Fatalf("the approval: %+v", result)
	}
	broker.set(false, true)
	if outcome, err := phone.raiseAnswered(2_000_000_000, first); err != nil || outcome != sidecar.ComputeBudgetRaiseUncertain {
		t.Fatalf("a lost answer reads %q, %v", outcome, err)
	}
	broker.set(true, false)
	phone.restart()
	// not this one, nor the like under the same approval
	if outcome, err := phone.raiseAnswered(2_000_000_000, first); err != nil || outcome != sidecar.ComputeBudgetRaiseUncertain {
		t.Fatalf("an unseen end reads %q, %v", outcome, err)
	}
	if other := phone.mustWait(2_500_000_000); other == first {
		t.Fatal("another act took the approval")
	}
	broker.set(false, false)
	if outcome, err := phone.raiseAnswered(2_000_000_000, first); err != nil || outcome != sidecar.ComputeBudgetRaiseDone {
		t.Fatalf("gone on with once the broker answered: %q %v", outcome, err)
	}
	if outcome, waits, err := phone.raise(2_000_000_000); err != nil || outcome != sidecar.ComputeBudgetRaiseDone || waits != "" || broker.count() != 1 {
		t.Fatalf("the approval was used again: %q %q %v, %d raises", outcome, waits, err, broker.count())
	}
}

// An act of the person's in the app: asked, it is done or says what it waits for.
type testAloneAct struct {
	name string
	// ends the names it asks for
	word string
	ask  func(ctx context.Context, phone *testAlonePhone, name string) error
	// what stands of it in the network
	made func(phone *testAlonePhone) []string
}

func testAloneMail(phone *testAlonePhone) sidecarMailBackend {
	phone.t.Helper()
	phone.await("mail", func() bool { return phone.local.GetMail() != nil })
	return phone.local.GetMail().backend
}

// Does what a mail page does, once mail has the network's log to work on: right after the app's start it hasn't yet, and
// looks again within half a minute of the phone's clock, which moves on here with each try.
func testAloneMailDo(phone *testAlonePhone, do func(mail sidecarMailBackend) error) error {
	phone.t.Helper()
	mail := testAloneMail(phone)
	for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(50 * time.Millisecond) {
		if err := do(mail); !errors.Is(err, sidecar.ErrMailUnbound) || time.Now().After(end) {
			return err
		}
		phone.clock.pass(time.Second)
	}
}

// Mail > Turn on, once mail has the network's log to work on.
func (self *testAlonePhone) turnMailOn() {
	self.t.Helper()
	testAloneMail(self)
	last := ""
	for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(50 * time.Millisecond) {
		enabled := make(chan *SidecarResult, 1)
		self.local.GetMail().EnableNetworkMail(connect.NewApiCallback(func(result *SidecarResult, err error) {
			enabled <- result
		}))
		result := <-enabled
		if result.Ok {
			return
		}
		if last = result.Code + " " + result.Message; result.Code != sidecarMailCodeUnavailable || time.Now().After(end) {
			self.t.Fatalf("mail turned on: %s, asked %v", last, self.unknown)
		}
		self.clock.pass(time.Second)
	}
}

var testAloneActs = []*testAloneAct{
	{
		// Mail > New category
		name: "a category", word: "site",
		ask: func(ctx context.Context, phone *testAlonePhone, name string) error {
			return testAloneMailDo(phone, func(mail sidecarMailBackend) error {
				_, err := mail.createBurner(ctx, name+".example")
				return err
			})
		},
		made: func(phone *testAlonePhone) []string {
			var burners []*sidecarMailBurnerInfo
			if err := testAloneMailDo(phone, func(mail sidecarMailBackend) (err error) {
				burners, err = mail.burners(context.Background())
				return err
			}); err != nil {
				phone.t.Fatal(err)
			}
			sites := []string{}
			for _, burner := range burners {
				sites = append(sites, burner.label)
			}
			return sites
		},
	},
	{
		// Mail > New address with "Send when approved" off, which returns while it waits
		name: "an address", word: "name",
		ask: func(ctx context.Context, phone *testAlonePhone, name string) error {
			return testAloneMailDo(phone, func(mail sidecarMailBackend) error {
				_, err := mail.createAlias(ctx, name)
				return err
			})
		},
		made: func(phone *testAlonePhone) []string {
			var aliases []*SidecarAlias
			if err := testAloneMailDo(phone, func(mail sidecarMailBackend) (err error) {
				aliases, err = mail.aliases(context.Background())
				return err
			}); err != nil {
				phone.t.Fatal(err)
			}
			names := []string{}
			for _, alias := range aliases {
				names = append(names, alias.Address)
			}
			return names
		},
	},
	{
		// Mail > Settings > Allowed domains, for a domain whose mail server can't be authenticated
		name: "mail to an unverified server", word: "server",
		ask: func(ctx context.Context, phone *testAlonePhone, name string) error {
			return testAloneMailDo(phone, func(mail sidecarMailBackend) error {
				return mail.(sidecarMailAllowedBackend).allowDomain(ctx, name+".example", testAloneAllowedEnd)
			})
		},
		made: func(phone *testAlonePhone) []string {
			var allowed []*sidecarDeskAllowedDomain
			if err := testAloneMailDo(phone, func(mail sidecarMailBackend) (err error) {
				allowed, err = mail.(sidecarMailAllowedBackend).allowedDomains(context.Background())
				return err
			}); err != nil {
				phone.t.Fatal(err)
			}
			domains := []string{}
			for _, domain := range allowed {
				domains = append(domains, domain.domain)
			}
			return domains
		},
	},
}

// Later than any time on a phone's clock here.
var testAloneAllowedEnd = time.Date(2060, 1, 1, 0, 0, 0, 0, time.UTC)

// The person's own acts in mail on a phone that is all the network has: nothing is made until the person approves it on
// this phone, it is made once, and never after a refusal, each over the app's end. A refusal ends its own request alone:
// the person's next press asks anew.
func TestAPhoneAloneMakesItsMail(t *testing.T) {
	phone := newTestAlonePhone(t)
	phone.turnMailOn()
	waits := func(act *testAloneAct, name string) string {
		t.Helper()
		var pending *sidecar.ApprovalPendingError
		if err := act.ask(sidecarMailPressed(t.Context(), ""), phone, name); !errors.As(err, &pending) {
			t.Fatalf("%s waits for the person: %v, asked %v", act.name, err, phone.unknown)
		}
		return pending.ApprovalId.String()
	}
	// asks what the person has answered, again while the answer isn't read back yet
	answered := func(act *testAloneAct, name string, approvalId string) error {
		t.Helper()
		for end := time.Now().Add(testAloneAnswerTimeout); ; time.Sleep(50 * time.Millisecond) {
			var pending *sidecar.ApprovalPendingError
			err := act.ask(sidecarMailPressed(t.Context(), approvalId), phone, name)
			if !errors.As(err, &pending) || time.Now().After(end) {
				return err
			}
			if pending.ApprovalId.String() != approvalId {
				t.Fatalf("%s, asked again, filed another request: %s, %s", act.name, approvalId, pending.ApprovalId)
			}
		}
	}
	for _, act := range testAloneActs {
		before := len(act.made(phone))
		// a category for wanted.example and the address wanted are one and the same action: each act has its own names
		wanted, unwanted := "wanted"+act.word, "unwanted"+act.word
		approved, denied := waits(act, wanted), waits(act, unwanted)
		phone.restart()
		for id, decision := range map[string]string{approved: SidecarDecisionApprove, denied: SidecarDecisionDeny} {
			if result := phone.decide(id, decision); !result.Ok {
				t.Fatalf("%s, %s: %+v", act.name, decision, result)
			}
		}
		phone.restart()
		if made := act.made(phone); len(made) != before {
			t.Fatalf("%s was made before it was asked again: %v", act.name, made)
		}
		if err := answered(act, wanted, approved); err != nil {
			t.Fatalf("%s, approved: %v", act.name, err)
		}
		if err := answered(act, unwanted, denied); !errors.Is(err, sidecar.ErrApprovalDenied) {
			t.Fatalf("%s, refused: %v", act.name, err)
		}
		if next := waits(act, unwanted); next == denied {
			t.Fatalf("%s, pressed again after the refusal, waits on the refused request", act.name)
		}
		phone.await(act.name+" in the list", func() bool { return before < len(act.made(phone)) })
		if made := act.made(phone); len(made) != before+1 {
			t.Fatalf("%s, once approved and once refused: %v, before %d", act.name, made, before)
		}
	}
}

// The person's program behind a link: written once, after their yes on this phone and never after their no. A review ends
// with the app, so what it asked is asked again under its own request.
func TestAPhoneAloneSharesAProgram(t *testing.T) {
	phone := newTestAlonePhone(t)
	program := &sidecar.Program{
		Id: sidecar.NewId(), Kind: sidecar.ProgramKindPrompt, Name: "Example", Entry: "entry", Trusted: true,
		Agents: []sidecar.ProgramAgent{{Spec: sidecar.HarnessAgentSpec{
			Name: "entry", Model: "example-model", Profile: sidecar.HarnessProfileLocal, Instructions: "Review an example.\n",
		}, Role: "Reviewer"}},
	}
	var keepErr error
	phone.await("the person's vault", func() bool {
		var store *sidecar.ProgramStore
		if store, keepErr = phone.local.Core().ProgramStore(); keepErr != nil {
			return false
		}
		_, keepErr = store.Put(context.Background(), &sidecar.ProgramPutArgs{Program: program, Source: sidecar.RecordSourceApprover, Confirmed: true})
		return keepErr == nil
	})
	review := func() string {
		t.Helper()
		var encoded string
		var err error
		for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(50 * time.Millisecond) {
			// the list of programs shows it once the vault has read it back, and the link needs the network's name from api.
			// The network's rules are read anew at a start, and a vault is refused while they change under the read
			encoded, err = phone.local.Programs().ReviewShare(program.Id.String(), "{}")
			notYet := slices.ContainsFunc([]error{
				sidecar.ErrProgramNotFound, sidecar.ErrProgramShareNoLabel, sidecar.ErrComputePolicyUnread, sidecar.ErrProgramVaultUnavailable,
			}, func(waits error) bool { return errors.Is(err, waits) })
			if !notYet || time.Now().After(end) {
				break
			}
		}
		if err != nil {
			t.Fatalf("the share's sheet: %v, asked %v", err, phone.unknown)
		}
		sheet := &sidecar.ProgramShareReview{}
		if err := json.Unmarshal([]byte(encoded), sheet); err != nil {
			t.Fatal(err)
		}
		return sheet.ReviewId
	}
	share := func(reviewId string) (*sidecar.ProgramShareResult, error) {
		t.Helper()
		encoded, err := phone.local.Programs().Share(reviewId)
		if err != nil {
			return nil, err
		}
		result := &sidecar.ProgramShareResult{}
		if err := json.Unmarshal([]byte(encoded), result); err != nil {
			t.Fatal(err)
		}
		return result, nil
	}
	// asks what the person has answered, again while the answer isn't read back yet
	answered := func(reviewId string, approvalId string) (*sidecar.ProgramShareResult, error) {
		t.Helper()
		for end := time.Now().Add(testSidecarTimeout); ; time.Sleep(50 * time.Millisecond) {
			result, err := share(reviewId)
			if err != nil || result.State != sidecar.ProgramShareStatePending || time.Now().After(end) {
				return result, err
			}
			if result.ApprovalId == nil || result.ApprovalId.String() != approvalId {
				t.Fatalf("a share asked again filed another request: %+v, %s", result, approvalId)
			}
		}
	}
	waits := func(reviewId string) string {
		t.Helper()
		result, err := share(reviewId)
		if err != nil || result.State != sidecar.ProgramShareStatePending || result.ApprovalId == nil {
			t.Fatalf("a share waits for the person: %+v %v", result, err)
		}
		return result.ApprovalId.String()
	}
	shared := func() int {
		t.Helper()
		shares, err := phone.local.Core().ProgramShares()
		if err != nil {
			t.Fatal(err)
		}
		views, err := shares.Shares(context.Background(), program.Id)
		if err != nil {
			t.Fatal(err)
		}
		return len(views)
	}

	reviewId := review()
	approvalId := waits(reviewId)
	if result := phone.decide(approvalId, SidecarDecisionApprove); !result.Ok {
		t.Fatalf("the approval: %+v", result)
	}
	if shared() != 0 {
		t.Fatal("shared before it was asked again")
	}
	if result, err := answered(reviewId, approvalId); err != nil || result.State != sidecar.ProgramShareStateShared {
		t.Fatalf("the approved share: %+v %v, %d", result, err, shared())
	}
	phone.await("the share in the list", func() bool { return shared() == 1 })

	reviewId = review()
	denied := waits(reviewId)
	if denied == approvalId {
		t.Fatal("one approval answered two shares")
	}
	if result := phone.decide(denied, SidecarDecisionDeny); !result.Ok {
		t.Fatalf("the refusal: %+v", result)
	}
	if result, err := answered(reviewId, denied); !errors.Is(err, sidecar.ErrApprovalDenied) || shared() != 1 {
		t.Fatalf("the refused share: %+v %v, %d", result, err, shared())
	}

	// the app ends after the yes and before the share: nothing is shared by itself, and the next sheet asks anew
	left := waits(review())
	if result := phone.decide(left, SidecarDecisionApprove); !result.Ok {
		t.Fatalf("the approval: %+v", result)
	}
	phone.restart()
	phone.await("the person's vault", func() bool { _, err := phone.local.Core().ProgramStore(); return err == nil })
	if next := waits(review()); next == left || shared() != 1 {
		t.Fatalf("another share took the approval: %s, %d shared", next, shared())
	}
}

// Support takes no message while the signed list has no line for it (DESIGN-COMPUTE.md §28.10), from an app as from ur: that
// refuses it, not the gate, so nothing is asked. The message at the gate is TestSupportMessageWaitsAtTheApprovalGate's.
func TestAPhoneAloneHoldsNoSupportMessageBack(t *testing.T) {
	phone := newTestAlonePhone(t)
	client, err := phone.local.Core().Support()
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Send(context.Background(), &sidecar.SupportSendArgs{
		Surface: sidecar.SupportSurfaceHarness, Sender: &sidecar.SupportSender{AgentName: "Bot"}, Text: "the tunnel stops every hour",
		Run: &sidecar.SupportRun{RunId: sidecar.NewId(), ToolCallId: "1", Private: true, MarksKnown: true},
	})
	if sidecar.SupportRefusalOf(err) != sidecar.SupportRefusalNoHost || phone.local.GetApprovals().GetPending().Len() != 0 {
		t.Fatalf("a message to support: %+v, %v", result, err)
	}
	if err := phone.local.Core().OutwardActionReady(sidecar.SidecarActionSupportSend); err != nil {
		t.Fatalf("the gate, once support is open: %v", err)
	}
}

// A phone with no key of its person's, as one that can't make any: what it asks waits, and it approves nothing.
func TestAPhoneAloneApprovesNothingWithoutAKey(t *testing.T) {
	phone := newTestAlonePhoneWithoutKey(t)
	id := phone.mustWait(2_000_000_000)
	if result := phone.decide(id, SidecarDecisionApprove); result.Ok || result.Code == SidecarCodeApprovalChanged {
		t.Fatalf("approved with no key, or refused for another reason: %+v", result)
	}
	if id != phone.mustWait(2_000_000_000) || phone.broker.count() != 0 {
		t.Fatalf("done with no key: %d", phone.broker.count())
	}
}

// The network's zone service (§12.8): a write is kept by its use's key, as the service's row keeps it, whatever its
// answer comes to.
type testAloneZone struct {
	server *httptest.Server

	stateLock sync.Mutex
	// each key's write, in the order the keys came, and how often each key was presented
	keys      []string
	presented map[string]int
	writes    map[string]*sidecar.DnsRecordsRequest
	// keeps the write, and its answer is lost
	loses bool
	// the network whose zone it reads out, zero where the zone can't be read
	reads sidecar.Id
}

func newTestAloneZone(t *testing.T) *testAloneZone {
	zone := &testAloneZone{presented: map[string]int{}, writes: map[string]*sidecar.DnsRecordsRequest{}}
	zone.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if held := zone.read(); held != nil && request.Method == http.MethodGet && request.URL.Path == sidecar.DnsZonePath {
			writer.Header().Set("Content-Type", "application/json")
			json.NewEncoder(writer).Encode(held)
			return
		}
		body, _ := io.ReadAll(request.Body)
		write := &sidecar.DnsRecordsRequest{}
		key := request.Header.Get(sidecar.DnsIdempotencyKeyHeader)
		if request.Method != http.MethodPost || request.URL.Path != sidecar.DnsRecordsPath || json.Unmarshal(body, write) != nil ||
			key == "" || write.Approval == nil || len(write.Approval.Decisions) == 0 {
			// no write goes without a person's decision
			http.Error(writer, `{"error":{"code":"unavailable","message":"not here"}}`, http.StatusNotFound)
			return
		}
		version, loses := zone.keep(key, write)
		if loses {
			if connection, _, err := http.NewResponseController(writer).Hijack(); err == nil {
				connection.Close()
			}
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		json.NewEncoder(writer).Encode(&sidecar.DnsRecordsAnswer{Version: version})
	}))
	t.Cleanup(zone.server.Close)
	return zone
}

// Keeps write under key, once, answering the zone's version after it.
func (self *testAloneZone) keep(key string, write *sidecar.DnsRecordsRequest) (uint64, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.presented[key] += 1
	if _, kept := self.writes[key]; !kept {
		self.writes[key] = write
		self.keys = append(self.keys, key)
	}
	return uint64(slices.Index(self.keys, key) + 1), self.loses
}

// Reads the zone out from now on, as networkId's.
func (self *testAloneZone) setReads(networkId sidecar.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.reads = networkId
}

// The zone as its writes left it, nil where it can't be read.
func (self *testAloneZone) read() *sidecar.DnsZone {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.reads == (sidecar.Id{}) {
		return nil
	}
	zone := &sidecar.DnsZone{NetworkId: self.reads, Root: "ur.network.", Label: "k7mq2x9d", Version: uint64(len(self.keys)), RecordSets: []sidecar.DnsZoneRecordSet{}}
	drop := func(name string, mnemonic string) {
		zone.RecordSets = slices.DeleteFunc(zone.RecordSets, func(recordSet sidecar.DnsZoneRecordSet) bool {
			return recordSet.Name == name && recordSet.Type == mnemonic
		})
	}
	for _, key := range self.keys {
		for _, removal := range self.writes[key].Deletes {
			drop(removal.Name, removal.Type)
		}
		for _, upsert := range self.writes[key].Upserts {
			drop(upsert.Name, upsert.Type)
			zone.RecordSets = append(zone.RecordSets, sidecar.DnsZoneRecordSet{Name: upsert.Name, Type: upsert.Type, Ttl: upsert.Ttl, Values: upsert.Values})
		}
	}
	return zone
}

func (self *testAloneZone) setLoses(loses bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.loses = loses
}

// The writes that stand, and how often the last one was presented.
func (self *testAloneZone) kept() ([]*sidecar.DnsRecordsRequest, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	writes := []*sidecar.DnsRecordsRequest{}
	for _, key := range self.keys {
		writes = append(writes, self.writes[key])
	}
	if len(self.keys) == 0 {
		return writes, 0
	}
	return writes, self.presented[self.keys[len(self.keys)-1]]
}

// A write to the network's zone as the dns tools ask for it (mcpDnsWrite): one record set, value "" to delete it.
func (self *testAlonePhone) writeZone(kind sidecar.SidecarActionKind, value string) (*sidecar.SidecarOutcome, error) {
	self.t.Helper()
	stored, err := sidecar.NewCanonicalAction(&protocol.CanonicalAction{
		Kind: uint32(kind), DnsName: sidecar.CanonicalDnsRecordName("www.k7mq2x9d.ur.network"), DnsType: "A", DnsValue: value,
	})
	if err != nil {
		self.t.Fatal(err)
	}
	action, err := sidecar.NewSidecarAction(stored, sidecar.SidecarRiskNormal, sidecar.SidecarRiskNormal, nil, nil)
	if err != nil {
		self.t.Fatal(err)
	}
	zone, err := self.local.Core().Dns()
	if err != nil {
		self.t.Fatal(err)
	}
	action.Effect = zone.RecordEffect(action.Canonical, nil)
	err = self.local.Core().Authorize(self.t.Context(), action, nil)
	return action.Outcome, err
}

// A write to the network's zone, over the gate every core hosts, `ur`'s as the app's: asked, it waits; approved, it is
// made once, and asked for again while the record stands it answers as it did (owner decision 1461); once the record was
// changed it is a new question; refused, it is never made; and one whose answer was lost is looked up under its one key
// at the next start, with nobody asking, and never made twice.
func TestAPhoneAloneWritesItsZone(t *testing.T) {
	phone := newTestAlonePhone(t)
	networkId, err := sidecar.ParseId(credentialTestNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	phone.zone.setReads(networkId)
	waits := func(kind sidecar.SidecarActionKind, value string) string {
		t.Helper()
		var pending *sidecar.ApprovalPendingError
		if _, err := phone.writeZone(kind, value); !errors.As(err, &pending) {
			t.Fatalf("kind %d waits for the person: %v", kind, err)
		}
		return pending.ApprovalId.String()
	}
	answered := func(kind sidecar.SidecarActionKind, value string, approvalId string) (*sidecar.SidecarOutcome, error) {
		t.Helper()
		for end := time.Now().Add(testAloneAnswerTimeout); ; time.Sleep(50 * time.Millisecond) {
			var pending *sidecar.ApprovalPendingError
			outcome, err := phone.writeZone(kind, value)
			if !errors.As(err, &pending) || time.Now().After(end) {
				return outcome, err
			}
			if pending.ApprovalId.String() != approvalId {
				t.Fatalf("asked again it filed another request: %s, %s", approvalId, pending.ApprovalId)
			}
		}
	}
	decide := func(approvalId string, decision string) {
		t.Helper()
		if result := phone.decide(approvalId, decision); !result.Ok {
			t.Fatalf("%s: %+v", decision, result)
		}
	}

	made := func(name string, kind sidecar.SidecarActionKind, value string, approvalId string, count int) {
		t.Helper()
		decide(approvalId, SidecarDecisionApprove)
		if outcome, err := answered(kind, value, approvalId); err != nil || outcome == nil || outcome.State != sidecar.ApprovalOutcomeDone {
			t.Fatalf("%s, approved: %+v, %v", name, outcome, err)
		}
		if outcome, err := phone.writeZone(kind, value); err != nil || outcome == nil || outcome.State != sidecar.ApprovalOutcomeDone {
			t.Fatalf("%s, asked for again while it stands: %+v, %v", name, outcome, err)
		}
		writes, presented := phone.zone.kept()
		if len(writes) != count || presented != 1 || len(writes[count-1].Upserts) != 1 || writes[count-1].Upserts[0].Values[0] != value {
			t.Fatalf("%s: %d writes, the last presented %d times", name, len(writes), presented)
		}
	}

	first := waits(sidecar.SidecarActionDnsSet, "198.51.100.1")
	if again := waits(sidecar.SidecarActionDnsSet, "198.51.100.1"); again != first {
		t.Fatalf("asked again it filed another request: %s, %s", first, again)
	}
	if writes, _ := phone.zone.kept(); len(writes) != 0 {
		t.Fatalf("written without the person: %+v", writes)
	}
	made("the first value", sidecar.SidecarActionDnsSet, "198.51.100.1", first, 1)
	made("another value", sidecar.SidecarActionDnsSet, "198.51.100.3", waits(sidecar.SidecarActionDnsSet, "198.51.100.3"), 2)
	back := waits(sidecar.SidecarActionDnsSet, "198.51.100.1")
	if back == first {
		t.Fatal("one approval wrote it twice")
	}
	made("the first value again", sidecar.SidecarActionDnsSet, "198.51.100.1", back, 3)

	refused := waits(sidecar.SidecarActionDnsSet, "198.51.100.2")
	decide(refused, SidecarDecisionDeny)
	if _, err := answered(sidecar.SidecarActionDnsSet, "198.51.100.2", refused); !errors.Is(err, sidecar.ErrApprovalDenied) {
		t.Fatalf("refused: %v", err)
	}

	lost := waits(sidecar.SidecarActionDnsDelete, "")
	decide(lost, SidecarDecisionApprove)
	phone.zone.setLoses(true)
	if outcome, err := answered(sidecar.SidecarActionDnsDelete, "", lost); err != nil || outcome == nil || outcome.State != sidecar.ApprovalOutcomeUncertain {
		t.Fatalf("a lost answer: %+v, %v", outcome, err)
	}
	_, before := phone.zone.kept()
	phone.zone.setLoses(false)
	phone.restart()
	phone.await("the look for the lost answer", func() bool {
		_, presented := phone.zone.kept()
		return before < presented
	})
	// found done, and the record is gone: asked for again it says so, with no other write
	if outcome, err := answered(sidecar.SidecarActionDnsDelete, "", lost); err != nil || outcome == nil || outcome.State != sidecar.ApprovalOutcomeDone {
		t.Fatalf("after the look: %+v, %v", outcome, err)
	}
	if writes, _ := phone.zone.kept(); len(writes) != 4 || len(writes[3].Deletes) != 1 {
		t.Fatalf("%d writes stand", len(writes))
	}
}
