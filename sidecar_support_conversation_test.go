//go:build !ios_extension && !js

package sdk

// The apps' support conversation (sidecar_support_conversation.go; DESIGN-COMPUTE §15.3, §28.4): on the remote backend
// every call is one of ur daemon's support methods, the person's acts (send, delete, set) its Confirm methods sent
// confirmed and the reads unconfirmed, each naming the paired network; the listener long-polls support.watch on a
// session of its own until its Sub closes; the method names and params are cli's, read from its source; and a Sidecar
// with no core answers an error from every call. Synthetic values only.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A Sidecar with neither a local core nor a remote backend, a closed one, answers an error from every support call,
// never an empty conversation or a success.
func TestSidecarSupportOnNoCoreAnswersAnError(t *testing.T) {
	support := (&Sidecar{}).Support()
	if _, err := support.State(); !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("State: %v", err)
	}
	if _, err := support.Conversation(""); !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("Conversation: %v", err)
	}
	if _, err := support.Send(`{"text":"hello"}`); !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("Send: %v", err)
	}
	if err := support.Delete("100171"); !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := support.Settings(); !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("Settings: %v", err)
	}
	if _, err := support.Logs(""); !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("Logs: %v", err)
	}
}

// A local Sidecar with the release's support switch at enabled.
func newTestSupportSwitchedSidecar(t *testing.T, enabled bool) *Sidecar {
	t.Helper()
	return newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Support.ServiceEnabled = enabled
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
}

// With the release's switch off the person's message is refused release_off, State's reason, its detail the words that
// say support is reached through the app's form (§28.21); the app's support log still renders whole.
func TestSidecarSupportSendAnswersUnavailableWhileTheSwitchIsOff(t *testing.T) {
	support := newTestSupportSwitchedSidecar(t, false).Support()
	answer, err := support.Send(`{"text":"the app's VPN drops"}`)
	want := `{"refusal":"release_off","detail":` + strconv.Quote(sidecar.ErrSupportUnavailable.Error()) +
		`,"refused":{"code":"release_off","reason":"release_off"}}`
	if err != nil || answer != want {
		t.Fatalf("Send: %s, %v", answer, err)
	}
	logs, err := support.Logs("")
	if err != nil || logs == "" {
		t.Fatalf("Logs: %q, %v", logs, err)
	}
}

// Projects the real local client's release gate through the SDK.
func TestSidecarSupportLocalStateReadsTheReleaseGate(t *testing.T) {
	support := newTestSupportSwitchedSidecar(t, false).Support()
	got, err := support.State()
	if err != nil || got != `{"v":1,"open":false,"reason":"release_off","reached":false,"reached_at_ms":0}` {
		t.Fatalf("State: %q, %v", got, err)
	}
}

// The installed network policy for a local settings fixture.
type testSidecarSupportNetwork sidecar.SupportNetworkSettings

// Reads the fixture's policy.
func (self *testSidecarSupportNetwork) SupportNetwork() (*sidecar.SupportNetworkSettings, error) {
	return (*sidecar.SupportNetworkSettings)(self), nil
}

// The in-process enrollment API for a Sidecar whose client stays offline.
type testSupportEnrollmentPlatform struct {
	api http.Handler
}

// Keeps the enrolled client offline.
func (self testSupportEnrollmentPlatform) OpenClient(context.Context, *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	return nil, errors.New("the test platform has no live client")
}

// Supplies the transport to the Core's API client.
func (self testSupportEnrollmentPlatform) ApiTransport() http.RoundTripper {
	return self
}

// Serves the request directly through the fixture's handler.
func (self testSupportEnrollmentPlatform) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		defer request.Body.Close()
	}
	reply := httptest.NewRecorder()
	self.api.ServeHTTP(reply, request)
	return reply.Result(), nil
}

// Enrolls a local Sidecar through its signed identity binding so settings use the network's sealed keychain.
func newTestSupportEnrolledSidecar(t *testing.T) *Sidecar {
	t.Helper()
	return newTestSupportEnrolledSidecarWith(t, nil)
}

// newTestSupportEnrolledSidecar's Sidecar, its release's support switch off and its core's support settings adjusted
// first where adjust is given.
func newTestSupportEnrolledSidecarWith(t *testing.T, adjust func(settings *sidecar.SupportSettings)) *Sidecar {
	t.Helper()
	networkId, parentId, childId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	childToken := testSidecarChildToken(t, networkId.String(), childId.String(), 0)
	api := http.NewServeMux()
	api.Handle("POST /sidecar/bind", newTestSessionServer(func(request testSessionRequest) (int, any) {
		if request.authorization != "Bearer "+childToken {
			return http.StatusUnauthorized, nil
		}
		var args struct {
			Binding []byte `json:"binding"`
		}
		if err := json.Unmarshal(request.body, &args); err != nil {
			return http.StatusBadRequest, nil
		}
		binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding)
		if err != nil || binding == nil || binding.NetworkId != networkId || binding.ClientId != childId {
			return http.StatusBadRequest, nil
		}
		return http.StatusOK, map[string]int64{"generation": binding.Generation}
	}))
	local := newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Connect.Platform = testSupportEnrollmentPlatform{api: api}
			settings.Support.ServiceEnabled = false
			if adjust != nil {
				adjust(settings.Support)
			}
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	if err := local.Core().Enroll(t.Context(), &sidecar.SidecarEnrollCredential{
		ParentClientId: parentId,
		MintChild: func(context.Context, []byte) (*sidecar.SidecarAuthClientResult, error) {
			return &sidecar.SidecarAuthClientResult{
				ByClientJwt: childToken, ClientId: childId, AdminRefused: true, StrictExp: true,
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	requireTestSidecarEnrollment(t, local, sidecar.SidecarEnrollment{Enrolled: true, MemberId: credentialTestUserId, ParentClientId: parentId.String(), Generation: 1})
	// the core adopts the identity a moment after Enroll answers, and Send's secret scan reads it
	awaitTestSidecarStateMoved(t, local, sidecar.SidecarStateUnenrolled)
	return local
}

// The local SDK reports network restrictions alongside the person's own switches.
func TestSidecarSupportLocalSettingsIncludeNetworkRestrictions(t *testing.T) {
	local := newTestSupportEnrolledSidecar(t)
	client, err := local.Core().Support()
	if err != nil {
		t.Fatal(err)
	}
	client.SetSources(&sidecar.SupportSources{
		Network: &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true},
	})
	support := local.Support()
	if err := support.SetSettings(`{"agents":false,"agent_logs":true}`); err != nil {
		t.Fatal(err)
	}
	const want = `{"agents":false,"agent_logs":true,"network_agents":true,"network_logs":false}`
	if got, err := support.Settings(); err != nil || got != want {
		t.Fatalf("Settings = %q, %v, want %s", got, err, want)
	}
}

// One call the daemon took.
type testSupportDaemonCall struct {
	method    string
	confirmed bool
	params    json.RawMessage
}

// A daemon answering ur's support methods with replies, recording each call; its own sessions answer support.watch
// from updates, one reply a call, until the call's context ends.
type testSupportDaemon struct {
	stateLock sync.Mutex
	calls     []testSupportDaemonCall
	replies   map[string]any
	refusal   error
	sessions  int
	// support.watch's replies, each one call's
	updates chan []*sidecar.SupportUpdate
	// the revision its last support.watch reply named
	revision uint64
	// told once each of its own sessions closes
	sessionClosed chan struct{}
	// methods answered from a core, as ur daemon's handlers answer them (testSupportLiveMethods), on the call session
	// and on the daemon's own sessions alike
	live map[string]testSupportLiveMethod
}

// A method answered from a core: the call's context and params, and the reply.
type testSupportLiveMethod func(ctx context.Context, params *sidecarControlSupportParams) (any, error)

// Answers a live method's call into result, its params decoded as the daemon decodes them.
func testSupportLiveAnswer(ctx context.Context, method testSupportLiveMethod, params any, result any) error {
	paramsJson, err := json.Marshal(params)
	if err != nil {
		return err
	}
	decoded := &sidecarControlSupportParams{}
	if err := json.Unmarshal(paramsJson, decoded); err != nil {
		return err
	}
	reply, err := method(ctx, decoded)
	if err != nil {
		return &sidecarControlError{Code: -32000, Message: err.Error()}
	}
	if result == nil {
		return nil
	}
	replyJson, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(replyJson, result)
}

// The daemon's support methods over client, each as the core's support_daemon.go handler answers it from the same
// core calls: the person's send, set, resend and discard, the reads, the person's list with the outbox whole, the
// passive wake and the state watch's long poll.
func testSupportLiveMethods(client *sidecar.SupportClient) map[string]testSupportLiveMethod {
	return map[string]testSupportLiveMethod{
		sidecarControlMethodSupportState: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			return client.State()
		},
		sidecarControlMethodSupportList: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			items, err := client.List(&sidecar.SupportListArgs{Status: params.Status})
			if err != nil {
				return nil, err
			}
			reply := &sidecarControlSupportListReply{Items: items}
			if outbox, err := client.Outbox(ctx); err == nil {
				reply.Outbox = outbox
			}
			return reply, nil
		},
		sidecarControlMethodSupportResend: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			result, err := client.Resend(ctx, params.ClientRef)
			return client.SendAnswer(sidecar.SupportSurfacePerson, result, err)
		},
		sidecarControlMethodSupportDiscard: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			return nil, client.Discard(ctx, params.ClientRef)
		},
		sidecarControlMethodSupportWake: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			return client.PassiveWakeView(), nil
		},
		sidecarControlMethodSupportSettings: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			return client.PersonSettings()
		},
		sidecarControlMethodSupportSet: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			key, err := client.PersonKey()
			if err != nil {
				return nil, err
			}
			if params.Agents != "" {
				key.Agents = params.Agents == "on"
			}
			if params.AgentLogs != "" {
				key.AgentLogs = params.AgentLogs == "on"
			}
			return key, client.SetPersonKey(key)
		},
		sidecarControlMethodSupportStateWatch: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			return client.AwaitStateChange(ctx, params.Revision)
		},
		sidecarControlMethodSupportSend: func(ctx context.Context, params *sidecarControlSupportParams) (any, error) {
			args := &sidecar.SupportSendArgs{
				Surface: sidecar.SupportSurfacePerson, Text: params.Text, Entry: params.Entry, Kind: params.Kind, Logs: params.Logs,
				SecretConfirmed: params.SecretConfirmed,
			}
			for _, file := range params.Files {
				args.Files = append(args.Files, &sidecar.SupportFile{Name: file.Name, Data: file.Data})
			}
			result, err := client.Send(ctx, args)
			return client.SendAnswer(sidecar.SupportSurfacePerson, result, err)
		},
	}
}

func newTestSupportDaemon(replies map[string]any) *testSupportDaemon {
	return &testSupportDaemon{replies: replies, updates: make(chan []*sidecar.SupportUpdate), sessionClosed: make(chan struct{}, 8)}
}

func (self *testSupportDaemon) sidecarId() *Id {
	return nil
}

func (self *testSupportDaemon) state() (string, string) {
	return "online", ""
}

func (self *testSupportDaemon) generation() int64 {
	return 1
}

func (self *testSupportDaemon) refresh(ctx context.Context) error {
	return nil
}

func (self *testSupportDaemon) pair(ctx context.Context, childJwt string) (*sidecarControlPairReply, error) {
	return nil, errors.New("this daemon pairs nothing")
}

func (self *testSupportDaemon) network() string {
	return "the paired network"
}

// Records one call, answering the daemon's refusal where one is set.
func (self *testSupportDaemon) record(method string, params any, confirmed bool) error {
	paramsJson, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, testSupportDaemonCall{method: method, confirmed: confirmed, params: paramsJson})
	return self.refusal
}

func (self *testSupportDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if err := self.record(method, params, confirmed); err != nil {
		return err
	}
	self.stateLock.Lock()
	reply, ok := self.replies[method]
	live := self.live[method]
	self.stateLock.Unlock()
	if live != nil {
		return testSupportLiveAnswer(ctx, live, params, result)
	}
	if !ok {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	}
	if result == nil {
		return nil
	}
	replyJson, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(replyJson, result)
}

func (self *testSupportDaemon) close() {
}

// A session of the listener's own, answering support.watch alone.
func (self *testSupportDaemon) dialOwn(ctx context.Context) (sidecarControlChannel, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sessions += 1
	return &testSupportDaemonSession{daemon: self}, nil
}

// The calls taken so far.
func (self *testSupportDaemon) taken() []testSupportDaemonCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.calls)
}

// One of the daemon's sessions dialed for a long poll.
type testSupportDaemonSession struct {
	daemon *testSupportDaemon
}

func (self *testSupportDaemonSession) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if err := self.daemon.record(method, params, confirmed); err != nil {
		return err
	}
	self.daemon.stateLock.Lock()
	live := self.daemon.live[method]
	self.daemon.stateLock.Unlock()
	if live != nil {
		return testSupportLiveAnswer(ctx, live, params, result)
	}
	if method != sidecarControlMethodSupportWatch {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case updates := <-self.daemon.updates:
		lines := []*sidecarControlSupportWatchLine{}
		for _, update := range updates {
			lines = append(lines, &sidecarControlSupportWatchLine{Update: update})
		}
		self.daemon.stateLock.Lock()
		self.daemon.revision += uint64(len(updates))
		revision := self.daemon.revision
		self.daemon.stateLock.Unlock()
		replyJson, err := json.Marshal(&sidecarControlSupportWatchReply{Updates: lines, Revision: revision})
		if err != nil {
			return err
		}
		return json.Unmarshal(replyJson, result)
	}
}

func (self *testSupportDaemonSession) close() {
	self.daemon.sessionClosed <- struct{}{}
}

// The params a call sent, decoded.
func testSupportParamsOf(t *testing.T, call testSupportDaemonCall) *sidecarControlSupportParams {
	t.Helper()
	params := &sidecarControlSupportParams{}
	if err := json.Unmarshal(call.params, params); err != nil {
		t.Fatal(err)
	}
	return params
}

// The newest call taken.
func (self *testSupportDaemon) last(t *testing.T) testSupportDaemonCall {
	t.Helper()
	calls := self.taken()
	if len(calls) == 0 {
		t.Fatal("no call taken")
	}
	return calls[len(calls)-1]
}

// Reads support state unconfirmed from the daemon for the paired network.
func TestSidecarSupportRemoteStateReadsThePairedNetwork(t *testing.T) {
	daemon := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportState: &sidecar.SupportStateView{Version: 1, Open: true},
	})
	support := (&Sidecar{remote: daemon}).Support()
	got, err := support.State()
	if err != nil || got != `{"v":1,"open":true,"reason":"","reached":false,"reached_at_ms":0}` {
		t.Fatalf("State: %q, %v", got, err)
	}
	call := daemon.last(t)
	if call.method != sidecarControlMethodSupportState || call.confirmed || testSupportParamsOf(t, call).Network != daemon.network() {
		t.Fatalf("support.state call: %+v", call)
	}
}

// The paired daemon supplies the same settings as the local core. An older daemon's reply retains its original fields.
func TestSidecarSupportRemoteSettingsPreserveDaemonFields(t *testing.T) {
	person := sidecar.SupportPersonKey{AgentLogs: true}
	for _, test := range []struct {
		name  string
		reply any
		want  string
	}{
		{
			name:  "current daemon",
			reply: &sidecar.SupportSettingsView{SupportPersonKey: person, NetworkAgents: true},
			want:  `{"agents":false,"agent_logs":true,"network_agents":true,"network_logs":false}`,
		},
		{
			name:  "older daemon",
			reply: &person,
			want:  `{"agents":false,"agent_logs":true}`,
		},
	} {
		daemon := newTestSupportDaemon(map[string]any{sidecarControlMethodSupportSettings: test.reply})
		support := (&Sidecar{remote: daemon}).Support()
		if got, err := support.Settings(); err != nil || got != test.want {
			t.Errorf("%s: Settings = %q, %v, want %s", test.name, got, err, test.want)
		}
		calls := daemon.taken()
		if len(calls) != 1 || calls[0].method != sidecarControlMethodSupportSettings || calls[0].confirmed ||
			testSupportParamsOf(t, calls[0]).Network != daemon.network() {
			t.Errorf("%s: support.settings calls = %+v", test.name, calls)
		}
	}
}

// On the remote backend each call is the daemon's support method: the reads unconfirmed, the person's send, delete and
// settings change its Confirm methods sent confirmed, each naming the paired network; the daemon's answers reach the
// app as the local core's would, its refusal as the app's error.
func TestSidecarSupportRemoteCallsTheDaemonsSupportMethods(t *testing.T) {
	stub := &sidecar.SupportItemStub{Entry: "100171", Status: "in_progress", Senders: []string{"you", "release-bot"}, Messages: 2, Replies: 1}
	read := &sidecar.SupportReadResult{Entry: "100171", Status: "in_progress", Messages: []*sidecar.SupportReadMessage{
		{Seq: 1, From: "you", Tier: sidecar.SupportTierHuman, Text: "the VPN drops after sleep"},
		{Seq: 2, From: "support", Text: "Thanks: we are looking at it.", Reply: true},
	}}
	daemon := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportList:     &sidecarControlSupportListReply{Items: []*sidecar.SupportItemStub{stub, {Status: "sending", Waiting: []string{"0123"}}}},
		sidecarControlMethodSupportShow:     read,
		sidecarControlMethodSupportSend:     &sidecarSupportSendAnswer{Result: &sidecar.SupportSendResult{Outcome: sidecar.SupportOutcomeQueued, ClientRef: "abcd"}},
		sidecarControlMethodSupportDelete:   nil,
		sidecarControlMethodSupportSettings: &sidecar.SupportPersonKey{Agents: true, AgentLogs: false},
		sidecarControlMethodSupportSet:      &sidecar.SupportPersonKey{Agents: false, AgentLogs: true},
		sidecarControlMethodSupportLogs: &sidecarControlSupportLogsReply{Document: &sidecar.SupportLogBundleDocument{
			Format: "urnetwork-support-log-bundle-v1", Header: &sidecar.SupportLogBundleHeader{},
		}},
	})
	support := (&Sidecar{remote: daemon}).Support()

	conversationJson, err := support.Conversation(`{"status":"in_progress"}`)
	if err != nil {
		t.Fatal(err)
	}
	conversation := &sidecarSupportConversation{}
	if err := json.Unmarshal([]byte(conversationJson), conversation); err != nil {
		t.Fatal(err)
	}
	if len(conversation.Items) != 2 || len(conversation.Items[0].Messages) != 2 || !conversation.Items[0].Messages[1].Reply ||
		len(conversation.Items[1].Messages) != 0 {
		t.Fatalf("the conversation: %s", conversationJson)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].method != sidecarControlMethodSupportList || calls[0].confirmed ||
		calls[1].method != sidecarControlMethodSupportShow || calls[1].confirmed {
		t.Fatalf("it called %+v", calls)
	}
	if listed := testSupportParamsOf(t, calls[0]); listed.Network != "the paired network" || listed.Status != "in_progress" {
		t.Fatalf("support.ls took %+v", listed)
	}
	if shown := testSupportParamsOf(t, calls[1]); shown.Entry != "100171" || shown.Network != "the paired network" {
		t.Fatalf("support.show took %+v", shown)
	}

	answerJson, err := support.Send(`{"text":"it drops again","entry":"100171","kind":"bug","logs":true,"files":[{"name":"vpn.log","data":"c3RlcCAz"}],"secret_confirmed":true}`)
	if err != nil {
		t.Fatal(err)
	}
	answer := &sidecarSupportSendAnswer{}
	if err := json.Unmarshal([]byte(answerJson), answer); err != nil || answer.Result == nil || answer.Result.ClientRef != "abcd" {
		t.Fatalf("Send answered %s: %v", answerJson, err)
	}
	sent := daemon.last(t)
	sentParams := testSupportParamsOf(t, sent)
	if sent.method != sidecarControlMethodSupportSend || !sent.confirmed || sentParams.Text != "it drops again" || sentParams.Entry != "100171" ||
		sentParams.Kind != "bug" || !sentParams.Logs || !sentParams.SecretConfirmed || len(sentParams.Files) != 1 ||
		sentParams.Files[0].Name != "vpn.log" || string(sentParams.Files[0].Data) != "step 3" || sentParams.Network != "the paired network" {
		t.Fatalf("support.send took %+v confirmed %v", sentParams, sent.confirmed)
	}

	if err := support.Delete("100171"); err != nil {
		t.Fatal(err)
	}
	if deleted := daemon.last(t); deleted.method != sidecarControlMethodSupportDelete || !deleted.confirmed || testSupportParamsOf(t, deleted).Entry != "100171" {
		t.Fatalf("support.delete took %+v", deleted)
	}

	settingsJson, err := support.Settings()
	if err != nil || settingsJson != `{"agents":true,"agent_logs":false}` {
		t.Fatalf("Settings: %s, %v", settingsJson, err)
	}
	if read := daemon.last(t); read.method != sidecarControlMethodSupportSettings || read.confirmed {
		t.Fatalf("support.settings took %+v", read)
	}
	if err := support.SetSettings(`{"agents":false,"agent_logs":true}`); err != nil {
		t.Fatal(err)
	}
	set := daemon.last(t)
	if setParams := testSupportParamsOf(t, set); set.method != sidecarControlMethodSupportSet || !set.confirmed || setParams.Agents != "off" || setParams.AgentLogs != "on" {
		t.Fatalf("support.set took %+v confirmed %v", setParams, set.confirmed)
	}
	// a switch the app leaves out is not the person's to change here, so the daemon is told nothing of it
	if err := support.SetSettings(`{"agents":true}`); err != nil {
		t.Fatal(err)
	}
	if setParams := testSupportParamsOf(t, daemon.last(t)); setParams.Agents != "on" || setParams.AgentLogs != "" {
		t.Fatalf("support.set of one switch took %+v", setParams)
	}

	logsJson, err := support.Logs(`{"sent":"abcd"}`)
	if err != nil || !strings.Contains(logsJson, "urnetwork-support-log-bundle-v1") {
		t.Fatalf("Logs: %s, %v", logsJson, err)
	}
	logs := daemon.last(t)
	logsParams := &sidecarControlSupportLogsParams{}
	if err := json.Unmarshal(logs.params, logsParams); err != nil || logs.method != sidecarControlMethodSupportLogs || logs.confirmed ||
		*logsParams != (sidecarControlSupportLogsParams{Network: "the paired network", Sent: "abcd"}) {
		t.Fatalf("support.logs took %+v", logsParams)
	}

	// the daemon's refusal is the app's error, and a listener is refused where the daemon refuses support
	daemon.stateLock.Lock()
	daemon.refusal = &sidecarControlError{Code: -32000, Message: "support is not available in this release: reach support through the app's form"}
	daemon.stateLock.Unlock()
	if _, err := support.Send(`{"text":"hello"}`); err == nil || err.Error() != daemon.refusal.Error() {
		t.Fatalf("the daemon's refusal: %v", err)
	}
	if _, err := support.AddListener(&testSupportListener{}); err == nil {
		t.Fatal("a listener added where the daemon refuses support")
	}
}

// A listener's updates, each its JSON, and a signal for each.
type testSupportListener struct {
	stateLock sync.Mutex
	updates   []string
	heard     chan struct{}
}

func (self *testSupportListener) OnUpdate(updateJson string) {
	self.stateLock.Lock()
	self.updates = append(self.updates, updateJson)
	self.stateLock.Unlock()
	if self.heard != nil {
		self.heard <- struct{}{}
	}
}

// The remote listener long-polls support.watch on a session of its own, never the backend's call session, telling
// each update's enumerated fields in order; closing its Sub ends the poll and closes the session.
func TestSidecarSupportRemoteListenerWatchesOnItsOwnSession(t *testing.T) {
	daemon := newTestSupportDaemon(map[string]any{sidecarControlMethodSupportSettings: &sidecar.SupportPersonKey{Agents: true, AgentLogs: true}})
	support := (&Sidecar{remote: daemon}).Support()
	listener := &testSupportListener{heard: make(chan struct{}, 8)}
	sub, err := support.AddListener(listener)
	if err != nil {
		t.Fatal(err)
	}
	daemon.updates <- []*sidecar.SupportUpdate{
		{Product: "urnetwork", Entry: "100171", Seq: 2, Type: "note", Status: "in_progress", Agents: []string{"release-bot"}},
		{Product: "urnetwork", Entry: "100171", Seq: 3, Type: "status", Status: "fixed", FixedIn: "2026.11.24-1234"},
	}
	// the next call's answer proves the call, which names what the one before it reached
	daemon.updates <- []*sidecar.SupportUpdate{{Product: "urnetwork", Entry: "100171", Seq: 4, Type: "note", Status: "fixed"}}
	for range 3 {
		select {
		case <-listener.heard:
		case <-time.After(30 * time.Second):
			t.Fatal("the listener heard nothing")
		}
	}
	listener.stateLock.Lock()
	heard := slices.Clone(listener.updates)
	listener.stateLock.Unlock()
	if len(heard) != 3 || !strings.Contains(heard[0], `"seq":2`) || !strings.Contains(heard[1], `"fixed_in":"2026.11.24-1234"`) || !strings.Contains(heard[2], `"seq":4`) {
		t.Fatalf("the listener heard %v", heard)
	}
	sub.Close()
	// the settings' follower polls support.state_watch on a second session of its own, which this daemon lacks, so it
	// closes its session at once; the watch's closes with the Sub
	for range 2 {
		select {
		case <-daemon.sessionClosed:
		case <-time.After(30 * time.Second):
			t.Fatal("a session stayed open after its Sub closed")
		}
	}
	calls := daemon.taken()
	watches := 0
	for _, call := range calls {
		if call.method == sidecarControlMethodSupportWatch || call.method == sidecarControlMethodSupportStateWatch {
			if call.confirmed || testSupportParamsOf(t, call).Network != "the paired network" {
				t.Fatalf("%s took %+v", call.method, call)
			}
		}
		if call.method == sidecarControlMethodSupportWatch {
			// one update between two calls would be lost to a watch that began anew at each
			if want := []uint64{0, 2, 3}; len(want) <= watches || testSupportParamsOf(t, call).Revision != want[watches] {
				t.Fatalf("watch %d named revision %d", watches+1, testSupportParamsOf(t, call).Revision)
			}
			watches += 1
		}
	}
	daemon.stateLock.Lock()
	sessions := daemon.sessions
	daemon.stateLock.Unlock()
	if watches < 2 || sessions != 2 || calls[0].method != sidecarControlMethodSupportSettings {
		t.Fatalf("%d watches on %d sessions after %+v", watches, sessions, calls)
	}
}

// The control methods and params the remote backend sends and reads are the daemon's, read from the core's source, so a
// renamed method or field fails here rather than at the daemon, which reads params strictly.
func TestSupportControlWireMatchesUr(t *testing.T) {
	core := filepath.Join("..", "sidecar")
	daemon := testSidecarDeclarations(t, filepath.Join(core, "support_daemon.go"), filepath.Join(core, "support_daemon_logs.go"),
		filepath.Join(core, "cli", "cmd_support_conversation.go"))
	for own, name := range map[string]string{
		sidecarControlMethodSupportList:       "DaemonMethodSupportList",
		sidecarControlMethodSupportShow:       "DaemonMethodSupportShow",
		sidecarControlMethodSupportSend:       "DaemonMethodSupportSend",
		sidecarControlMethodSupportDelete:     "DaemonMethodSupportDelete",
		sidecarControlMethodSupportState:      "DaemonMethodSupportState",
		sidecarControlMethodSupportSettings:   "DaemonMethodSupportSettings",
		sidecarControlMethodSupportSet:        "DaemonMethodSupportSet",
		sidecarControlMethodSupportWatch:      "DaemonMethodSupportWatch",
		sidecarControlMethodSupportLogs:       "DaemonMethodSupportLogs",
		sidecarControlMethodSupportWake:       "DaemonMethodSupportWake",
		sidecarControlMethodSupportStateWatch: "DaemonMethodSupportStateWatch",
		sidecarControlMethodSupportResend:     "DaemonMethodSupportResend",
		sidecarControlMethodSupportDiscard:    "DaemonMethodSupportDiscard",

		sidecarControlMethodSupportAuto:        "DaemonMethodSupportAuto",
		sidecarControlMethodSupportAutoSet:     "DaemonMethodSupportAutoSet",
		sidecarControlMethodSupportAutoPreview: "DaemonMethodSupportAutoPreview",
	} {
		if !strings.Contains(daemon[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, daemon[name])
		}
	}
	for declaration, fields := range map[string][]string{
		"DaemonSupportParams": {`json:"network,omitempty"`, `json:"entry,omitempty"`, `json:"status,omitempty"`, `json:"text,omitempty"`,
			`json:"kind,omitempty"`, `json:"logs,omitempty"`, `json:"files,omitempty"`, `json:"secret_confirmed,omitempty"`,
			`json:"agents,omitempty"`, `json:"agent_logs,omitempty"`, `json:"revision,omitempty"`, `json:"client_ref,omitempty"`,
			`json:"code,omitempty"`, `json:"auto,omitempty"`, `json:"agent,omitempty"`, `json:"days,omitempty"`},
		"DaemonSupportFile":       {`json:"name"`, `json:"data"`},
		"DaemonSupportLogsParams": {`json:"network,omitempty"`, `json:"sent,omitempty"`, `json:"entry,omitempty"`},
		"DaemonSupportLogsReply":  {`json:"manifest"`, `json:"document"`},
		"DaemonSupportListReply":  {`json:"items"`, `json:"outbox,omitempty"`, `[]*SupportPageOutbox`},
		"DaemonSupportWatchReply": {`json:"updates"`, `json:"revision,omitempty"`},
		"DaemonSupportWatchLine":  {`json:"update"`},
		// the send's answer is the core's own type on both sides, which sidecarSupportSendAnswer aliases too
		"urSupportSendReply": {`= sidecar.SupportSendAnswer`},
	} {
		for _, field := range fields {
			if !strings.Contains(daemon[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}

// Every exported signature the file adds is one gomobile binds (sidecar_accessors_compute_test.go's check).
func TestSupportConversationSignaturesAreGomobileSafe(t *testing.T) {
	findings := testComputeSignatureFindings(t, []string{"sidecar_support_conversation.go", "sidecar_support_auto.go", "sidecar_approval_files.go"}, map[string]string{"Sidecar": "struct", "Sub": "interface", "Id": "struct"})
	for _, finding := range findings {
		t.Error(finding)
	}
}
