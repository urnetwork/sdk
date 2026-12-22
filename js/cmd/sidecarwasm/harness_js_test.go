//go:build js && wasm && sidecar_page

// ur.io's Harness in the page Worker on the sidecar_page leg (HARN-M13-04), in Node under test/sidecarwasm_harness.mjs:
// the page's harness_* requests reach the root's page host through the Worker's routing, an agent of the local profile
// runs on a scripted model, its file tools write and read the browser's in-memory workspace, and every event reaches
// the page through the event function worker.js sets, as JSON. The Harness is the root's, built as the page leg's
// size spike builds it (sidecar's check/testdata/page_leg_spike/turn): a scripted router, a journal and run store in
// memory and a fixed skill, since an unenrolled network's Sidecar starts no agent. test/sidecarwasm_boot.test.ts and
// `go test -c` with the harness script run them.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The model the page's agent runs on.
const pageHarnessTestModel = "engy-glm-5.2-high"

// The scripted model: each call takes the next scripted turn, a tool call or a text.
type pageHarnessTestRouter struct {
	catalog *sidecar.InferCatalog

	stateLock sync.Mutex
	turns     []*sidecar.InferToolCall
	answer    string
	calls     int
}

func (self *pageHarnessTestRouter) Catalog(ctx context.Context) (*sidecar.InferCatalog, error) {
	return self.catalog, nil
}

func (self *pageHarnessTestRouter) Check(ctx context.Context, request *sidecar.InferRequest) error {
	return nil
}

func (self *pageHarnessTestRouter) Infer(ctx context.Context, request *sidecar.InferRequest) (<-chan *sidecar.InferEvent, error) {
	toolCall := func() *sidecar.InferToolCall {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls += 1
		if len(self.turns) == 0 {
			return nil
		}
		call := self.turns[0]
		self.turns = self.turns[1:]
		return call
	}()
	events := []*sidecar.InferEvent{{Kind: sidecar.InferEventStart}}
	if toolCall != nil {
		events = append(events,
			&sidecar.InferEvent{Kind: sidecar.InferEventToolCallStart, ToolCall: &sidecar.InferToolCall{Id: toolCall.Id, Name: toolCall.Name}},
			&sidecar.InferEvent{Kind: sidecar.InferEventToolCallArgs, ToolCall: &sidecar.InferToolCall{Id: toolCall.Id, Arguments: toolCall.Arguments}},
			&sidecar.InferEvent{Kind: sidecar.InferEventToolCallEnd, ToolCall: toolCall})
	} else {
		events = append(events, &sidecar.InferEvent{Kind: sidecar.InferEventText, Text: self.answer})
	}
	events = append(events,
		&sidecar.InferEvent{Kind: sidecar.InferEventUsage, Usage: &sidecar.InferUsage{InputTokens: 20, OutputTokens: 5}},
		&sidecar.InferEvent{Kind: sidecar.InferEventEnd})
	out := make(chan *sidecar.InferEvent, len(events))
	for _, event := range events {
		out <- event
	}
	close(out)
	return out, nil
}

// The journal: each run's newest system message in memory, and a request naming the model and the tools that message
// offers, which the Harness admits calls against; the scripted model reads nothing else.
type pageHarnessTestJournal struct {
	stateLock sync.Mutex
	systems   map[sidecar.Id]*sidecar.HarnessPiMessage
}

func (self *pageHarnessTestJournal) Journal(ctx context.Context, node *sidecar.HarnessJournalNode) error {
	if node.Entry.Type() != sidecar.HarnessPiEntryMessage || node.Entry.Message().Role() != sidecar.HarnessPiRoleSystem {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.systems[node.RunId] = node.Entry.Message()
	return nil
}

func (self *pageHarnessTestJournal) Render(ctx context.Context, args *sidecar.HarnessRenderArgs) (*sidecar.InferRequest, error) {
	request := &sidecar.InferRequest{Model: args.Model, MaxOutput: args.MaxOutput}
	self.stateLock.Lock()
	system := self.systems[args.RunId]
	self.stateLock.Unlock()
	if system == nil {
		return request, nil
	}
	tools := []*sidecar.HarnessPiTool{}
	if added := system.Field("toolsAdded"); added != nil {
		if err := json.Unmarshal(added, &tools); err != nil {
			return nil, err
		}
	}
	for _, tool := range tools {
		request.Tools = append(request.Tools, &sidecar.InferTool{Name: tool.Name, Description: tool.Description, Schema: tool.Parameters})
	}
	return request, nil
}

func (self *pageHarnessTestJournal) TurnEnd(ctx context.Context, runId sidecar.Id) error {
	return nil
}

// The skill: a fixed text, and the name asked.
type pageHarnessTestSkill struct{}

func (self *pageHarnessTestSkill) Text(profile sidecar.HarnessProfile) (string, error) {
	return "You are an agent of the person's network.", nil
}

func (self *pageHarnessTestSkill) Register(ctx context.Context, registration *sidecar.HarnessAgentRegistration) (string, error) {
	if registration.Name == "" {
		return "web", nil
	}
	return registration.Name, nil
}

// The run store: a map.
type pageHarnessTestRuns struct {
	stateLock sync.Mutex
	runs      map[sidecar.Id]*sidecar.RunFile
	taints    map[sidecar.Id][]sidecar.RunTaintReason
}

func (self *pageHarnessTestRuns) Create(ctx context.Context, run *sidecar.RunFile) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.runs[run.RunId] = run
	return nil
}

func (self *pageHarnessTestRuns) Get(runId sidecar.Id) (*sidecar.RunFile, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	run, ok := self.runs[runId]
	if !ok {
		return nil, errors.New("no such run")
	}
	return run, nil
}

func (self *pageHarnessTestRuns) Taint(ctx context.Context, runId sidecar.Id, reason sidecar.RunTaintReason) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.taints[runId] = append(self.taints[runId], reason)
	return nil
}

func (self *pageHarnessTestRuns) Tainted(runId sidecar.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return 0 < len(self.taints[runId])
}

func (self *pageHarnessTestRuns) TaintReasons(runId sidecar.Id) []sidecar.RunTaintReason {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]sidecar.RunTaintReason{}, self.taints[runId]...)
}

func (self *pageHarnessTestRuns) FlagAuto(ctx context.Context, runId sidecar.Id) error {
	return nil
}

func (self *pageHarnessTestRuns) AutoFlagged(runId sidecar.Id) (bool, error) {
	return false, nil
}

func (self *pageHarnessTestRuns) Mark(ctx context.Context, runId sidecar.Id, mark string) error {
	return nil
}

func (self *pageHarnessTestRuns) Marks(runId sidecar.Id) ([]string, error) {
	return nil, nil
}

// The root's Harness on this leg over a scripted router that calls turns' tools in order and then answers, offering the
// local profile's file tools as the package registered them on this leg: read, write, edit, ls, grep and find, so the
// small set the whole registry would fall back to under the model's tool budget does not hide them.
func newPageHarnessTest(t *testing.T, turns []*sidecar.InferToolCall, answer string) (*sidecar.Harness, *pageHarnessTestRouter, *pageHarnessTestRuns) {
	t.Helper()
	tools := pageHarnessTestFileTools(t)
	catalog := pageHarnessTestCatalog(t)
	router := &pageHarnessTestRouter{catalog: catalog, turns: turns, answer: answer}
	runs := &pageHarnessTestRuns{runs: map[sidecar.Id]*sidecar.RunFile{}, taints: map[sidecar.Id][]sidecar.RunTaintReason{}}
	harness, err := sidecar.NewHarness(&sidecar.HarnessArgs{
		Router:    router,
		Journal:   &pageHarnessTestJournal{systems: map[sidecar.Id]*sidecar.HarnessPiMessage{}},
		Skill:     &pageHarnessTestSkill{},
		Runs:      runs,
		Tools:     tools,
		TurnHooks: map[string]sidecar.HarnessTurnHook{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(harness.Close)
	return harness, router, runs
}

// The scripted model's catalog: one remote model that takes tools.
func pageHarnessTestCatalog(t *testing.T) *sidecar.InferCatalog {
	t.Helper()
	catalog, err := sidecar.NewInferCatalog([]*sidecar.InferCatalogEntry{{
		Provider:         "engy",
		Model:            "glm-5.2",
		Kind:             sidecar.InferCatalogKindTee,
		Label:            sidecar.ComputeLabelA1,
		Efforts:          []sidecar.InferEffort{sidecar.InferEffortHigh},
		DefaultEffort:    sidecar.InferEffortHigh,
		ContextWindow:    128 * 1024,
		MaxOutput:        32 * 1024,
		Tools:            true,
		StructuredOutput: true,
		Modalities:       []sidecar.InferModality{sidecar.InferModalityText},
		License:          "Apache-2.0",
		Remote:           &sidecar.InferRemoteModel{ProviderModelId: "glm-5.2"},
	}}, sidecar.DefaultInferSettings())
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

// The local profile's file tools as the package registered them on this leg, read from a Harness built over the whole
// registry; a tool missing there fails the test.
func pageHarnessTestFileTools(t *testing.T) map[string]*sidecar.HarnessToolSpec {
	t.Helper()
	registry, err := sidecar.NewHarness(&sidecar.HarnessArgs{Router: &pageHarnessTestRouter{catalog: pageHarnessTestCatalog(t)},
		TurnHooks: map[string]sidecar.HarnessTurnHook{}})
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Close()
	tools := map[string]*sidecar.HarnessToolSpec{}
	for _, name := range []string{"read", "write", "edit", "ls", "grep", "find"} {
		_, spec, ok := registry.Tools().Tool(name, sidecar.HarnessProfileLocal)
		if !ok {
			t.Fatalf("the local profile has no %s on this leg", name)
		}
		tools[name] = spec
	}
	return tools
}

// The event function worker.js sets, as a test sets it: every message it was given, removed at the test's end. Like
// worker.js's, it is plain script that runs no Go while the Harness's Invoke waits on it: each message reaches the test
// from a microtask, once the call has returned, so a Go callback never runs nested inside the post.
func pageHarnessTestEvents(t *testing.T) chan string {
	t.Helper()
	messages := make(chan string, 4096)
	function := js.FuncOf(func(this js.Value, args []js.Value) any {
		if 0 < len(args) && args[0].Type() == js.TypeString {
			messages <- args[0].String()
		}
		return nil
	})
	deferred := js.Global().Get("Function").New("callback",
		"return (message) => { queueMicrotask(() => callback(message)); };").Invoke(function)
	js.Global().Set(pageHarnessEventFunctionName, deferred)
	t.Cleanup(func() {
		js.Global().Delete(pageHarnessEventFunctionName)
		function.Release()
	})
	return messages
}

// The page's events up to and with agentId's first of eventType, failing past a guard.
func pageHarnessTestUntil(t *testing.T, messages chan string, agentId string, eventType string) []map[string]any {
	t.Helper()
	events := []map[string]any{}
	guard := time.After(2 * time.Minute)
	for {
		select {
		case message := <-messages:
			posted := &struct {
				Kind  string         `json:"kind"`
				Event map[string]any `json:"event"`
			}{}
			if err := json.Unmarshal([]byte(message), posted); err != nil || posted.Kind != "harness_event" {
				t.Fatalf("the page heard %s: %v", message, err)
			}
			events = append(events, posted.Event)
			if posted.Event["agent"] == agentId && posted.Event["type"] == eventType {
				return events
			}
		case <-guard:
			t.Fatalf("no %s for %s reached the page", eventType, agentId)
		}
	}
}

// The page's request through the Worker's routing to the started part, its reply's harness member decoded.
func pageHarnessTestCall(t *testing.T, entries []*pageComponentEntry, request string, view any) map[string]any {
	t.Helper()
	encoded, ok := handlePageComponentRequest(context.Background(), entries, pageComponentRegistrations, []byte(request))
	if !ok {
		t.Fatalf("%s did not reach a part", request)
	}
	reply := map[string]any{}
	if err := json.Unmarshal(encoded, &reply); err != nil {
		t.Fatal(err)
	}
	if view != nil && reply["harness"] != nil {
		harness, err := json.Marshal(reply["harness"])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(harness, view); err != nil {
			t.Fatal(err)
		}
	}
	return reply
}

// The registrations' entries with part started under the harness part's name, as an opened network holds them.
func pageHarnessTestEntries(part pageComponent) []*pageComponentEntry {
	entries := []*pageComponentEntry{}
	for _, registration := range pageComponentRegistrations {
		entry := &pageComponentEntry{name: registration.name, started: true}
		if registration.name == pageHarnessComponentName {
			entry.component = part
			entry.started = part != nil
		}
		entries = append(entries, entry)
	}
	return entries
}

// The page's route, entry to result, on this leg: harness_agent and harness_prompt reach the page host through the
// Worker's routing, the agent's write and read run over the browser's in-memory workspace, and the page hears every
// event, the read's result holding what the write wrote, through the event function as JSON.
func TestPageHarnessPromptRunsLocalProfile(t *testing.T) {
	messages := pageHarnessTestEvents(t)
	harness, router, runs := newPageHarnessTest(t, []*sidecar.InferToolCall{
		{Id: "write-1", Name: "write", Arguments: `{"path":"notes/plan.md","content":"page plan"}`},
		{Id: "read-1", Name: "read", Arguments: `{"path":"notes/plan.md"}`},
	}, "The plan says page plan.")
	for _, name := range []string{"read", "write", "edit", "ls", "grep", "find"} {
		if _, _, ok := harness.Tools().Tool(name, sidecar.HarnessProfileLocal); !ok {
			t.Errorf("the local profile has no %s on this leg", name)
		}
	}
	part, err := newPageHarness(harness, nil, pageHarnessEventPort{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	entries := pageHarnessTestEntries(part)
	agent := &sidecar.HarnessPageAgentView{}
	if reply := pageHarnessTestCall(t, entries, `{"id":"a1","op":"harness_agent","model":"`+pageHarnessTestModel+`"}`, agent); reply["ok"] != true || !agent.Created {
		t.Fatalf("harness_agent: %v", reply)
	}
	if reply := pageHarnessTestCall(t, entries, `{"id":"p1","op":"harness_prompt","agent":"`+agent.Agent+`","text":"Write the plan and read it back."}`, nil); reply["ok"] != true {
		t.Fatalf("harness_prompt: %v", reply)
	}
	events := pageHarnessTestUntil(t, messages, agent.Agent, "agent_settled")
	readBack := false
	for _, event := range events {
		if event["type"] != "tool_execution_end" {
			continue
		}
		if event["isError"] == true {
			t.Fatalf("a file tool failed on the page leg: %v", event)
		}
		result, err := json.Marshal(event["result"])
		if err != nil {
			t.Fatal(err)
		}
		if event["toolName"] == "read" && strings.Contains(string(result), "page plan") {
			readBack = true
		}
	}
	if !readBack || router.calls != 3 {
		t.Fatalf("the read did not return the write's text: %d model calls, %v", router.calls, events)
	}
	runId, err := sidecar.ParseId(agent.Run)
	if err != nil || runs.Tainted(runId) {
		t.Fatalf("the page's prompt tainted its run, as an untrusted origin's would: %v", err)
	}
}

// The page host's operations reach only the harness part: one the part did not start for answers unavailable with the
// request's id, a request naming an origin is refused, and an operation no part names is left to the Worker.
func TestPageHarnessOperationsReachThePart(t *testing.T) {
	notStarted := pageHarnessTestEntries(nil)
	if reply := pageHarnessTestCall(t, notStarted, `{"id":"l1","op":"harness_agents"}`, nil); reply["ok"] != false || reply["code"] != "unavailable" || reply["id"] != "l1" {
		t.Fatalf("a part that did not start: %v", reply)
	}
	if _, ok := handlePageComponentRequest(context.Background(), notStarted, pageComponentRegistrations, []byte(`{"id":"c1","op":"config_view"}`)); ok {
		t.Fatal("config_view reached a part")
	}
	harness, _, _ := newPageHarnessTest(t, nil, "")
	part, err := newPageHarness(harness, nil, pageHarnessEventPort{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	entries := pageHarnessTestEntries(part)
	listed := []*sidecar.HarnessPageAgentView{}
	if reply := pageHarnessTestCall(t, entries, `{"id":"l2","op":"harness_agents"}`, &listed); reply["ok"] != true || len(listed) != 0 {
		t.Fatalf("harness_agents: %v", reply)
	}
	if reply := pageHarnessTestCall(t, entries, `{"id":"o1","op":"harness_prompt","agent":"x","text":"hi","origin":"unknown"}`, nil); reply["ok"] != false || reply["code"] != "invalid" {
		t.Fatalf("a request naming an origin: %v", reply)
	}
	// the picker's operations reach the part too (PICK-17), which answers them unavailable with no picker of its own
	for _, request := range []string{`{"id":"m1","op":"harness_models","task":"files"}`, `{"id":"m1","op":"harness_pick","task":"files","combination":""}`} {
		if reply := pageHarnessTestCall(t, entries, request, nil); reply["ok"] != false || reply["code"] != "unavailable" || reply["id"] != "m1" {
			t.Fatalf("%s with no picker: %v", request, reply)
		}
	}
	// harness_continue reaches the part too, which answers it unavailable with no continuer, and names no enclave
	if reply := pageHarnessTestCall(t, entries, `{"id":"k1","op":"harness_continue","run":"`+sidecar.NewId().String()+`"}`, nil); reply["ok"] != false || reply["code"] != "unavailable" || reply["id"] != "k1" {
		t.Fatalf("harness_continue with no continuer: %v", reply)
	}
	if reply := pageHarnessTestCall(t, entries, `{"id":"k2","op":"harness_continue","run":"`+sidecar.NewId().String()+`","enclave":"agents"}`, nil); reply["ok"] != false || reply["code"] != "invalid" {
		t.Fatalf("harness_continue naming an enclave: %v", reply)
	}
}
