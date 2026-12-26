//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A paired test channel carrying a single opaque view and an exact
// remote session. Any ordinary daemon agent fallback is a test failure.
type testManagedHarness struct {
	sidecarBackend
	lock      sync.Mutex
	row       sidecar.HarnessManageAgent
	handle    string
	launched  string
	commands  []string
	mutations int
	wrong     bool
	refuse    bool
	// what the managed agent still asks, and the answers it was sent
	questions []*sidecar.HarnessQuestionRequest
	answers   []*sidecar.HarnessQuestionResponse
	// the events the view reads next, what it is told while the host is dialed again, the answers to dialogs that reached
	// the host, and a word for each time the view asked for events, dropped where one still waits to be heard
	events  []json.RawMessage
	away    error
	dialogs []string
	polled  chan struct{}
	// the host dropped events the view was never shown, said once
	gap bool
}

// Bound by the paired daemon, not by launch input.
func (self *testManagedHarness) network() string { return "example" }

// Match the ordinary UI adapter's closed operations.
func (self *testManagedHarness) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	p, ok := params.(*sidecar.HarnessRemoteParams)
	if !ok || method != sidecar.HarnessDaemonMethodRemote || !confirmed || p.Network != "example" || p.Harness != "enclave:studio" || p.View != "" && p.View != self.handle {
		self.wrong = true
		return sidecar.ErrHarnessRpcRefused
	}
	response := result.(*sidecar.HarnessRemoteReply)
	switch p.Operation {
	case "manage", "attach":
		if self.refuse {
			return sidecar.ErrHarnessRpcRefused
		}
		if p.Operation == "attach" {
			var requested struct {
				Session string `json:"session"`
			}
			if json.Unmarshal(p.Body, &requested) != nil || requested.Session != self.row.Run.String() {
				return sidecar.ErrHarnessRpcRefused
			}
			response.Agent = self.row.Id.String()
		}
		response.View = self.handle
		response.Agents = []sidecar.HarnessManageAgent{self.row}
	case "launch":
		var spec sidecar.HarnessRemoteLaunch
		if p.View == "" || json.Unmarshal(p.Body, &spec) != nil || spec.Budget == nil || spec.Budget.RunNanoUsd != 125000000 {
			return sidecar.ErrHarnessRpcRefused
		}
		self.mutations++
		response.Agent = self.launched
	case "command":
		var command sidecar.HarnessRemoteCommand
		if p.View == "" || json.Unmarshal(p.Body, &command) != nil || command.Agent != self.row.Id.String() && command.Agent != self.launched {
			return sidecar.ErrHarnessRpcRefused
		}
		self.commands = append(self.commands, command.Mode)
		if self.refuse {
			return sidecar.ErrHarnessRpcRefused
		}
	case "models":
		var asked sidecar.HarnessRemoteModels
		if p.View == "" || json.Unmarshal(p.Body, &asked) != nil {
			return sidecar.ErrHarnessRpcRefused
		}
		response.Picker = &sidecar.InferPicker{Task: sidecar.PickerTask(asked.Task), Pick: "local-example"}
	case "questions", "answer_question":
		var question sidecar.HarnessRemoteQuestion
		if p.View == "" || json.Unmarshal(p.Body, &question) != nil || question.Agent != self.row.Id || question.Run != self.row.Run ||
			(question.Response != nil) != (p.Operation == "answer_question") {
			self.wrong = true
			return sidecar.ErrHarnessRpcRefused
		}
		if self.refuse {
			return sidecar.ErrHarnessRpcRefused
		}
		if question.Response != nil {
			self.answers = append(self.answers, question.Response)
			self.questions = slices.DeleteFunc(self.questions, func(asked *sidecar.HarnessQuestionRequest) bool { return asked.Id == question.Response.Id })
		}
		response.Questions = self.questions
	case "respond_ui":
		var answer sidecar.HarnessUiResponse
		if p.View == "" || json.Unmarshal(p.Body, &answer) != nil || answer.Value == nil {
			self.wrong = true
			return sidecar.ErrHarnessRpcRefused
		}
		if self.away != nil {
			return self.away
		}
		self.dialogs = append(self.dialogs, answer.Id+" "+*answer.Value)
	case "unmanage", "watch", "events":
		if p.View == "" {
			self.wrong = true
			return sidecar.ErrHarnessRpcRefused
		}
		if p.Operation == "events" {
			select {
			case self.polled <- struct{}{}:
			default:
			}
			if response.Reconnecting = self.away != nil; !response.Reconnecting {
				response.Events, self.events = self.events, nil
			}
			response.Gap, self.gap = self.gap, false
		}
	default:
		self.wrong = true
		return sidecar.ErrHarnessRpcRefused
	}
	return nil
}

// A person can open a real typed management adapter, launch and direct
// existing agents. The adapter never upgrades a failed command or
// recycles an expired id into a new local agent route.
func TestSidecarHarnessManagementLease(t *testing.T) {
	backend := &testManagedHarness{row: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}, handle: sidecar.NewId().String(), launched: sidecar.NewId().String()}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	const target = "enclave:studio"
	agent := backend.row.Id.String()
	if err := view.Manage(target); err != nil {
		t.Fatal(err)
	}
	if _, err := view.Attach(target, sidecar.NewId().String()); err == nil {
		t.Fatal("attached to unrelated session")
	}
	if err := view.Prompt(agent, "review"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"name":"x","model":"m","instructions":"x","parent":"other"}`, `{"name":"x","model":"m","instructions":"x","budget":{"run":-1}}`, `{"name":"x","model":"m","instructions":"x","budget":{"day":1e-20}}`, `{"name":"x","model":"m","instructions":"x","budget":{"run":1e40}}`} {
		if _, err := view.Launch(target, bad); !errors.Is(err, errSidecarHarnessRequest) {
			t.Fatalf("launch: %v", err)
		}
	}
	const spec = `{"name":"review","model":"local-example","instructions":"review","budget":{"run":0.125}}`
	launched, err := view.Launch(target, spec)
	if err != nil || launched != backend.launched {
		t.Fatal(err)
	}
	if err := view.Steer(launched, "more"); err != nil {
		t.Fatal(err)
	}
	if err := view.FollowUp(agent, "again"); err != nil {
		t.Fatal(err)
	}
	view.Abort(agent)
	backend.refuse = true
	if view.Manage(target) == nil || view.Prompt(agent, "once") == nil {
		t.Fatal("stale link")
	}
	backend.refuse = false
	if id, err := view.Attach(target, backend.row.Run.String()); err != nil || id != agent {
		t.Fatalf("%v %v", id, err)
	}
	if _, err := view.Launch(target, spec); !errors.Is(err, errSidecarHarnessAgent) {
		t.Fatal("launched from session")
	}
	if err := view.Watch(target, `{"agents":[]}`); !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatal("empty selection")
	}
	if err := view.Watch(target, `{"level":"status"}`); err != nil {
		t.Fatal(err)
	}
	view.Unmanage(target)
	if view.Prompt(agent, "late") == nil || view.Close(agent) == nil || view.SetModel(agent, "other") == nil || view.Steer(launched, "stale") == nil {
		t.Fatal("managed id reused")
	}
	backend.lock.Lock()
	defer backend.lock.Unlock()
	if backend.wrong || backend.mutations != 1 || !slices.Equal(backend.commands, []string{"prompt", "steer", "follow_up", "abort", "prompt"}) {
		t.Fatalf("commands=%v launched=%d fallback=%v", backend.commands, backend.mutations, backend.wrong)
	}
}

// Where a host no longer keeps all that its agents did while the link was down, the app's header event says so, and the
// view goes on.
func TestSidecarHarnessManagementSaysAGap(t *testing.T) {
	backend := &testManagedHarness{row: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}, handle: sidecar.NewId().String(), gap: true}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	statuses := make(chan *sidecar.HarnessEvent, 8)
	generation := &sidecarHarnessListening{}
	generation.batcher = sidecar.NewHarnessEventBatcher(view.settings, view.clock, func(event *sidecar.HarnessEvent) { statuses <- event })
	view.stateLock.Lock()
	view.listening = generation
	view.stateLock.Unlock()
	const target = "enclave:studio"
	if err := errors.Join(view.Manage(target), view.Watch(target, `{"level":"status"}`)); err != nil {
		t.Fatal(err)
	}
	defer view.Unmanage(target)
	for _, want := range []bool{false, true} {
		select {
		case event := <-statuses:
			state, gap := "", false
			event.Decode("state", &state)
			event.Decode("gap", &gap)
			if event.Type != sidecar.HarnessEventAttachStatus || state != sidecar.HarnessAttachAttached || gap != want {
				t.Fatalf("the app was shown %s %q with a gap %t, want attached with %t", event.Type, state, gap, want)
			}
		case <-time.After(testSidecarTimeout):
			t.Fatal("the app was never told")
		}
	}
}

// PICK-17. A managed host's picker is read by the view that manages it, for a type of work there is, and by nothing
// once that view is gone.
func TestSidecarHarnessRemoteModels(t *testing.T) {
	backend := &testManagedHarness{row: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}, handle: sidecar.NewId().String()}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	const target = "enclave:studio"
	if _, err := view.RemoteModels(target, `{"task":"files"}`); !errors.Is(err, errSidecarHarnessAgent) {
		t.Fatalf("read a host nobody manages: %v", err)
	}
	if err := view.Manage(target); err != nil {
		t.Fatal(err)
	}
	encoded, err := view.RemoteModels(target, `{"task":"files","all":true}`)
	picker := &sidecar.InferPicker{}
	if err != nil || json.Unmarshal([]byte(encoded), picker) != nil || picker.Task != sidecar.PickerFiles || picker.Pick != "local-example" {
		t.Fatalf("the host's picker: %s, %v", encoded, err)
	}
	for _, bad := range []string{`{}`, `{"task":"poetry"}`, `{"task":"files","network":"other"}`, `[]`} {
		if _, err := view.RemoteModels(target, bad); !errors.Is(err, errSidecarHarnessRequest) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	view.Unmanage(target)
	if _, err := view.RemoteModels(target, `{"task":"files"}`); !errors.Is(err, errSidecarHarnessAgent) {
		t.Fatalf("read after the view closed: %v", err)
	}
}

// The view that watches a managed agent shows what it asks and sends the person's one answer. A refusal, or a view that
// ended, never falls back to an agent of this device's own.
func TestSidecarHarnessManagementQuestions(t *testing.T) {
	backend := &testManagedHarness{row: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}, handle: sidecar.NewId().String(), launched: sidecar.NewId().String()}
	asked := &sidecar.HarnessQuestionRequest{Id: sidecar.NewId(), AgentId: backend.row.Id, RunId: backend.row.Run}
	backend.questions = []*sidecar.HarnessQuestionRequest{asked}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	const target = "enclave:studio"
	agent, run := backend.row.Id.String(), backend.row.Run.String()
	if err := view.Manage(target); err != nil {
		t.Fatal(err)
	}
	shown := func() []*sidecar.HarnessQuestionRequest {
		t.Helper()
		encoded, err := view.PendingQuestions(agent, run)
		if err != nil {
			t.Fatal(err)
		}
		questions := []*sidecar.HarnessQuestionRequest{}
		if err := json.Unmarshal([]byte(encoded), &questions); err != nil {
			t.Fatal(err)
		}
		return questions
	}
	if questions := shown(); len(questions) != 1 || questions[0].Id != asked.Id {
		t.Fatalf("the view shows %+v", questions)
	}
	encoded, err := json.Marshal(&sidecar.HarnessQuestionResponse{Id: asked.Id, Answers: []sidecar.HarnessQuestionAnswer{{Question: 0, Choices: []int{1}}}})
	if err != nil {
		t.Fatal(err)
	}
	backend.refuse = true
	if err := view.RespondQuestion(agent, run, string(encoded)); !errors.Is(err, sidecar.ErrHarnessRpcRefused) {
		t.Fatalf("a refused answer returned %v", err)
	}
	backend.refuse = false
	if err := view.RespondQuestion(agent, run, string(encoded)); err != nil {
		t.Fatal(err)
	}
	if questions := shown(); len(questions) != 0 {
		t.Fatalf("after the answer the view shows %+v", questions)
	}
	view.Unmanage(target)
	if _, err := view.PendingQuestions(agent, run); err == nil {
		t.Fatal("a view that ended still shows questions")
	}
	if err := view.RespondQuestion(agent, run, string(encoded)); err == nil {
		t.Fatal("a view that ended still answers")
	}
	backend.lock.Lock()
	defer backend.lock.Unlock()
	if backend.wrong || len(backend.answers) != 1 || backend.answers[0].Id != asked.Id || !slices.Equal(backend.answers[0].Answers[0].Choices, []int{1}) {
		t.Fatalf("the agent got %+v, fallback=%v", backend.answers, backend.wrong)
	}
}

// A dialog of a managed agent outlives the link it came over: an answer that was not sent leaves it open, and the one
// that reaches the host is the only one. It ends with its view.
func TestSidecarHarnessManagementDialogOutlivesItsLink(t *testing.T) {
	for _, away := range []error{sidecar.ErrHarnessRemoteReconnecting, &sidecarControlError{Code: 1, Message: sidecar.ErrHarnessRemoteReconnecting.Error()}} {
		backend := &testManagedHarness{row: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId()}, handle: sidecar.NewId().String(), polled: make(chan struct{}, 1)}
		view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
		view.settings.WorkEventInterval = time.Millisecond
		const target = "enclave:studio"
		// returns once the view took the events and the state it was given: it asked for them, and then for the next
		read := func(away error, dialogs ...string) {
			t.Helper()
			backend.lock.Lock()
			for i, id := range dialogs {
				event := sidecar.NewHarnessUiRequestEvent(&sidecar.HarnessUiRequest{Id: id, Method: sidecar.HarnessUiSelect, Title: "Remote model failure", Options: []string{sidecar.HarnessFailureRetry}})
				event.Agent, event.Enclave, event.Seq = backend.row.Id.String(), target, uint64(i+1)
				raw, err := event.Json()
				if err != nil {
					t.Error(err)
				}
				backend.events = append(backend.events, raw)
			}
			backend.away = away
			select {
			case <-backend.polled:
			default:
			}
			backend.lock.Unlock()
			for range 2 {
				select {
				case <-backend.polled:
				case <-time.After(time.Minute):
					t.Fatal("the view stopped reading its events")
				}
			}
		}
		retry := `{"value":"` + sidecar.HarnessFailureRetry + `"}`
		if err := errors.Join(view.Manage(target), view.Watch(target, `{}`)); err != nil {
			t.Fatal(err)
		}
		read(nil, "first", "second")
		read(away)
		if err := view.RespondUi("first", retry); !errors.Is(err, away) {
			t.Fatalf("an answer while the host is away: %v", err)
		}
		read(nil)
		if err := view.RespondUi("first", retry); err != nil {
			t.Fatalf("an answer once the host is back: %v", err)
		}
		if err := view.RespondUi("first", retry); !errors.Is(err, errSidecarHarnessRequest) {
			t.Fatalf("a second answer: %v", err)
		}
		view.Unmanage(target)
		if err := view.RespondUi("second", retry); !errors.Is(err, errSidecarHarnessRequest) {
			t.Fatalf("an answer after the view ended: %v", err)
		}
		backend.lock.Lock()
		if backend.wrong || !slices.Equal(backend.dialogs, []string{"first " + sidecar.HarnessFailureRetry}) {
			t.Fatalf("the host was answered %q, fallback=%v", backend.dialogs, backend.wrong)
		}
		backend.lock.Unlock()
	}
}

// A device-key opt-in has neither an agent target nor a view id.
type testManagedHarnessKey struct {
	sidecarBackend
	t     *testing.T
	calls int
	allow bool
}

// The selected hosted network is fixed before the action.
func (self *testManagedHarnessKey) network() string { return "example" }

// Preserve the exact reference, selected network and decision.
func (self *testManagedHarnessKey) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	p := params.(*sidecar.HarnessRemoteParams)
	if method != sidecar.HarnessDaemonMethodRemote || !confirmed || p.Network != "example" || p.Harness != "" || p.View != "" {
		self.t.Fatal("device action left the person's control")
	}
	self.calls++
	if self.calls == 1 && p.Operation == "register_key_preview" && len(p.Body) == 0 {
		result.(*sidecar.HarnessRemoteReply).Key = &sidecar.HarnessRemoteKeyPreview{Reference: "one-use", Network: "verified-network", Device: "this-device", Purpose: "ssh", Fingerprint: "SHA256:example"}
		return nil
	}
	var confirmation sidecar.HarnessRemoteKeyConfirmation
	if self.calls != 2 || p.Operation != "register_key" || json.Unmarshal(p.Body, &confirmation) != nil || confirmation.Reference != "one-use" || confirmation.Confirmed != self.allow {
		self.t.Fatal("changed or replayed confirmation")
	}
	if !self.allow {
		return sidecar.ErrHarnessRpcRefused
	}
	return nil
}

// Both decisions consume a reference. Neither path retries a failed
// request or changes the opaque identity returned by the daemon.
func TestSidecarHarnessDeviceKey(t *testing.T) {
	for _, allow := range []bool{true, false} {
		backend := &testManagedHarnessKey{t: t, allow: allow}
		view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
		raw, err := view.PreviewRemoteKey()
		var key sidecar.HarnessRemoteKeyPreview
		if err != nil || json.Unmarshal([]byte(raw), &key) != nil || key.Device != "this-device" || key.Network != "verified-network" || key.Purpose != "ssh" || key.Fingerprint != "SHA256:example" || key.Reference != "one-use" {
			t.Fatalf("preview: %q %v", raw, err)
		}
		if err := view.RegisterRemoteKey(key.Reference, allow); (err == nil) != allow || backend.calls != 2 {
			t.Fatalf("decision: %v", err)
		}
	}
}

// A request to another member names one device and an end, and nothing of a
// view or a target.
type testManagedHarnessRequest struct {
	sidecarBackend
	t     *testing.T
	asks  []sidecar.HarnessManagementAsk
	reply *sidecar.HarnessManagementRequest
}

// The selected hosted network is fixed before the action.
func (self *testManagedHarnessRequest) network() string { return "example" }

// Keep what the daemon was asked and give the prepared answer.
func (self *testManagedHarnessRequest) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	p := params.(*sidecar.HarnessRemoteParams)
	ask := sidecar.HarnessManagementAsk{}
	if method != sidecar.HarnessDaemonMethodRemote || !confirmed || p.Network != "example" || p.Harness != "" || p.View != "" ||
		p.Operation != sidecar.HarnessRemoteRequestManage || json.Unmarshal(p.Body, &ask) != nil {
		self.t.Fatal("the request left the person's control")
	}
	self.asks = append(self.asks, ask)
	result.(*sidecar.HarnessRemoteReply).Request = self.reply
	return nil
}

// The app reads the state as it stands, and a wrong device, end or answer is
// refused.
func TestSidecarHarnessRequestManagement(t *testing.T) {
	device := sidecar.NewId().String()
	backend := &testManagedHarnessRequest{t: t, reply: &sidecar.HarnessManagementRequest{Device: device, State: sidecar.HarnessManagementWaiting, ExpiresMs: 9, ApprovalId: "approval"}}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	raw, err := view.RequestManagement(device, 9)
	var request sidecar.HarnessManagementRequest
	if err != nil || json.Unmarshal([]byte(raw), &request) != nil || request != *backend.reply {
		t.Fatalf("the request reads %q, %v", raw, err)
	}
	if len(backend.asks) != 1 || backend.asks[0] != (sidecar.HarnessManagementAsk{Device: device, ExpiresMs: 9}) {
		t.Fatalf("the daemon was asked %+v", backend.asks)
	}
	for _, wrong := range []string{"", "desktop", "device:" + device, sidecar.Id{}.String()} {
		if _, err := view.RequestManagement(wrong, 9); err == nil {
			t.Fatalf("asked about %q", wrong)
		}
	}
	if _, err := view.RequestManagement(device, -1); err == nil || len(backend.asks) != 1 {
		t.Fatal("asked with an end before any time")
	}
	backend.reply = &sidecar.HarnessManagementRequest{Device: sidecar.NewId().String(), State: sidecar.HarnessManagementGranted}
	if raw, err := view.RequestManagement(device, 0); err == nil {
		t.Fatalf("another device's answer reads %q", raw)
	}
}
