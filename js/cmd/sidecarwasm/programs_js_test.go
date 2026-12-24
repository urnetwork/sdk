//go:build js && wasm && sidecar_page

// ur.io's programs in the page Worker on the sidecar_page leg (PROG-M13-19), in Node under test/sidecarwasm_harness.mjs:
// the page's program_* requests reach the root's programs page host through the Worker's routing, a program's run
// starts in the page's own Harness (harness_js_test.go's scripted one) and its agent's events reach the page. The page's
// live status (program-progress-page-leg): program_status as the root's object, program_subscribe's posts through the
// Worker's event function, retired once the page's authorization fails, and the opened network's own check refusing an
// unenrolled page and a page opened without member operations. The real reader's in-memory staging, the leg's runner refusal, the absent share server and the status's
// coalescing in full are the root's tests (sidecar's program_page_leg_test.go). test/sidecarwasm_go_tests.ts and
// `go test -c` with the harness script run them.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The member's programs, as their vault's newest verified definitions.
type pageProgramsTestStore struct {
	stateLock sync.Mutex
	versions  map[sidecar.Id]*sidecar.ProgramVersion
}

// A store holding programs.
func newPageProgramsTestStore(programs ...*sidecar.Program) *pageProgramsTestStore {
	store := &pageProgramsTestStore{versions: map[sidecar.Id]*sidecar.ProgramVersion{}}
	for _, program := range programs {
		store.versions[program.Id] = &sidecar.ProgramVersion{Program: program, EntryId: sidecar.NewId()}
	}
	return store
}

// Every newest version.
func (self *pageProgramsTestStore) definitions(ctx context.Context) ([]*sidecar.ProgramVersion, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	versions := []*sidecar.ProgramVersion{}
	for _, version := range self.versions {
		versions = append(versions, version)
	}
	return versions, nil
}

// The newest version of id.
func (self *pageProgramsTestStore) get(ctx context.Context, id sidecar.Id) (*sidecar.ProgramVersion, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	version, ok := self.versions[id]
	if !ok {
		return nil, sidecar.ErrProgramNotFound
	}
	return version, nil
}

// A program of one local agent on the scripted model, trusted or not.
func pageProgramsTestProgram(name string, trusted bool) *sidecar.Program {
	return &sidecar.Program{
		Id: sidecar.NewId(), Kind: sidecar.ProgramKindPrompt, Name: name, Entry: "lead", Trusted: trusted,
		Agents: []sidecar.ProgramAgent{{Spec: sidecar.HarnessAgentSpec{Name: "lead", Model: pageHarnessTestModel,
			Profile: sidecar.HarnessProfileLocal, Instructions: "Summarize the week."}, Role: "Writes the summary"}},
	}
}

// The registrations' entries with each given part started under its name, as an opened network holds them.
func pageProgramsTestEntries(parts map[string]pageComponent) []*pageComponentEntry {
	entries := []*pageComponentEntry{}
	for _, registration := range pageComponentRegistrations {
		entry := &pageComponentEntry{name: registration.name, started: true}
		if part, ok := parts[registration.name]; ok {
			entry.component = part
			entry.started = part != nil
		}
		entries = append(entries, entry)
	}
	return entries
}

// The page's request through the Worker's routing to the started part, its reply's programs member decoded into view.
func pageProgramsTestCall(t *testing.T, entries []*pageComponentEntry, request string, view any) map[string]any {
	t.Helper()
	encoded, ok := handlePageComponentRequest(context.Background(), entries, pageComponentRegistrations, []byte(request))
	if !ok {
		t.Fatalf("%s did not reach a part", request)
	}
	return pageProgramsTestDecode(t, encoded, view)
}

// A reply's JSON, its programs member decoded into view where both are there.
func pageProgramsTestDecode(t *testing.T, encoded []byte, view any) map[string]any {
	t.Helper()
	reply := map[string]any{}
	if err := json.Unmarshal(encoded, &reply); err != nil {
		t.Fatalf("the reply %s: %v", encoded, err)
	}
	if view != nil && reply["programs"] != nil {
		programs, err := json.Marshal(reply["programs"])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(programs, view); err != nil {
			t.Fatal(err)
		}
	}
	return reply
}

// A page Worker whose opened network holds entries, as open leaves it.
func pageProgramsTestWorker(entries []*pageComponentEntry) *pageWorker {
	return &pageWorker{ctx: context.Background(), databaseNamePrefix: indexedDbNamePrefix, opened: &pageNetwork{components: entries}}
}

// Run a stored program through the page host and listen on the same Harness's event port.
func pageProgramsTestRunEntries(t *testing.T, harness *sidecar.Harness, store *pageProgramsTestStore, list *sidecar.ProgramList) []*pageComponentEntry {
	t.Helper()
	harnessPart, err := newPageHarness(harness, nil, pageHarnessEventPort{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(harnessPart.Close)
	run, err := sidecar.NewProgramRun(&sidecar.ProgramRunSources{Program: store.get,
		Harness: func() (*sidecar.Harness, error) { return harness, nil }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	args := &sidecar.ProgramPageHostArgs{Run: func() (*sidecar.ProgramRun, error) { return run, nil }}
	if list != nil {
		args.List = func() (*sidecar.ProgramList, error) { return list, nil }
	}
	part, err := newPagePrograms(args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	return pageProgramsTestEntries(map[string]pageComponent{pageHarnessComponentName: harnessPart, pageProgramsComponentName: part})
}

// By default a program needs an independent reviewer. Without one, the page must see the failed check
// and the worker must receive no request.
func TestProgramsPageLegRequiresIndependentReviewer(t *testing.T) {
	messages := pageHarnessTestEvents(t)
	harness, router, _ := newPageHarnessTest(t, nil, "Should not be sent.")
	program := pageProgramsTestProgram("Weekly summary", true)
	entries := pageProgramsTestRunEntries(t, harness, newPageProgramsTestStore(program), nil)
	started := &sidecar.ProgramRunResult{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"r1","op":"program_run","program":"`+program.Id.String()+`","inputs":{}}`, started); reply["ok"] != true ||
		started.Program != program.Id || started.Model != pageHarnessTestModel {
		t.Fatalf("program_run: %v %+v", reply, started)
	}
	events := pageHarnessTestUntil(t, messages, started.Agent.String(), "agent_settled")
	if len(events) == 0 || events[len(events)-1]["stopReason"] != sidecar.HarnessStopCheckFailed || router.calls != 0 {
		t.Fatalf("a program missing its required reviewer: %v, %d model calls", events, router.calls)
	}
}

// The page's route, entry to result, on this leg: program_list answers the member's programs, program_run starts the
// program's entry agent in the page's own Harness from its manifest, untainted for a trusted program and tainted for
// an untrusted one, and the page hears the agent's events to its end through the event function as JSON; program_show
// answers its page, program_stop stops what the page's Harness runs, and the global carries the archive calls.
func TestProgramsPageLegListAndRun(t *testing.T) {
	messages := pageHarnessTestEvents(t)
	harness, router, runs := newPageHarnessTest(t, nil, "The week went well.")
	trusted := pageProgramsTestProgram("Weekly summary", true)
	untrusted := pageProgramsTestProgram("Imported digest", false)
	// The person chose a single worker for both runs. This scripted Harness has no independent reviewer.
	trusted.Agents[0].Spec.Reviewer = &sidecar.HarnessReviewer{On: false, Model: "auto"}
	untrusted.Agents[0].Spec.Reviewer = &sidecar.HarnessReviewer{On: false, Model: "auto"}
	store := newPageProgramsTestStore(trusted, untrusted)
	// the page's Harness's agents, each with the program the test started it for, as the Sidecar's list reads them
	var startedLock sync.Mutex
	startedFor := map[sidecar.Id]sidecar.Id{}
	localAgents := func() ([]*sidecar.ProgramLocalAgent, error) {
		startedLock.Lock()
		defer startedLock.Unlock()
		agents := []*sidecar.ProgramLocalAgent{}
		for _, agent := range harness.Agents() {
			agents = append(agents, &sidecar.ProgramLocalAgent{AgentId: agent.Id(), Name: agent.Name(), Program: startedFor[agent.Id()],
				Running: agent.Running(), Abort: agent.Abort, RunId: agent.Run().Id()})
		}
		return agents, nil
	}
	list, err := sidecar.NewProgramList(&sidecar.ProgramListSources{Definitions: store.definitions, LocalAgents: localAgents,
		Tagged: func() bool { return false }, SidecarId: sidecar.NewId()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries := pageProgramsTestRunEntries(t, harness, store, list)

	listed := &sidecar.ProgramListView{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"l1","op":"program_list","part":"all"}`, listed); reply["ok"] != true ||
		len(listed.All) != 2 || listed.All[0].Id != untrusted.Id || listed.All[1].Id != trusted.Id || listed.All[1].Trusted != true {
		t.Fatalf("program_list: %v %+v", reply, listed)
	}
	started := &sidecar.ProgramRunResult{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"r1","op":"program_run","program":"`+trusted.Id.String()+`","inputs":{}}`, started); reply["ok"] != true ||
		started.Program != trusted.Id || started.Name == "" || started.Model != pageHarnessTestModel || started.Tainted {
		t.Fatalf("program_run: %v %+v", reply, started)
	}
	startedLock.Lock()
	startedFor[started.Agent] = trusted.Id
	startedLock.Unlock()
	events := pageHarnessTestUntil(t, messages, started.Agent.String(), "agent_settled")
	if len(events) == 0 || events[len(events)-1]["stopReason"] != sidecar.HarnessStopEnded || router.calls != 1 || runs.Tainted(started.Run) {
		t.Fatalf("the trusted run: %v, %d model calls, tainted %v", events, router.calls, runs.Tainted(started.Run))
	}
	if agent, ok := harness.Agent(started.Agent); !ok || agent.Run().Id() != started.Run {
		t.Fatalf("the page's Harness holds no agent %s", started.Agent)
	}
	tainted := &sidecar.ProgramRunResult{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"r2","op":"program_run","program":"`+untrusted.Id.String()+`"}`, tainted); reply["ok"] != true ||
		!tainted.Tainted || !runs.Tainted(tainted.Run) {
		t.Fatalf("an untrusted program's run: %v %+v", reply, tainted)
	}
	events = pageHarnessTestUntil(t, messages, tainted.Agent.String(), "agent_settled")
	if len(events) == 0 || events[len(events)-1]["stopReason"] != sidecar.HarnessStopEnded || router.calls != 2 || !runs.Tainted(tainted.Run) {
		t.Fatalf("the untrusted run: %v, %d model calls, tainted %v", events, router.calls, runs.Tainted(tainted.Run))
	}
	page := &sidecar.ProgramPage{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"s1","op":"program_show","program":"`+trusted.Id.String()+`"}`, page); reply["ok"] != true {
		t.Fatalf("program_show: %v", reply)
	}
	// the program's agent settled above, so the page's Harness has nothing of it running to stop
	stopped := &sidecar.ProgramStopResult{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"s2","op":"program_stop","program":"`+trusted.Id.String()+`"}`, stopped); reply["ok"] != true ||
		len(stopped.Stopped) != 0 {
		t.Fatalf("program_stop: %v %+v", reply, stopped)
	}
	if reply := pageProgramsTestCall(t, entries, `{"id":"r3","op":"program_run","program":"`+sidecar.NewId().String()+`"}`, nil); reply["ok"] != false ||
		reply["code"] != "not_found" || reply["id"] != "r3" {
		t.Fatalf("an unknown program's run: %v", reply)
	}
	// a part that did not start answers its operations unavailable
	if reply := pageProgramsTestCall(t, pageProgramsTestEntries(map[string]pageComponent{pageProgramsComponentName: nil}),
		`{"id":"u1","op":"program_list"}`, nil); reply["ok"] != false || reply["code"] != "unavailable" || reply["id"] != "u1" {
		t.Fatalf("a part that did not start: %v", reply)
	}
}

// A Blob of data, as a file input hands the page one.
func pageProgramsTestBlob(data []byte) js.Value {
	return js.Global().Get("Blob").New(js.Global().Get("Array").New(bytesToJs(data)))
}

// The cards of the member's agents as the list reads them, changed by the test under its lock.
type pageProgramsTestCards struct {
	stateLock sync.Mutex
	cards     []*sidecar.ProgramListAgent
}

// A copy of every card, so the list never reads one the test is changing.
func (self *pageProgramsTestCards) agents(ctx context.Context) ([]*sidecar.ProgramListAgent, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	agents := []*sidecar.ProgramListAgent{}
	for _, card := range self.cards {
		copied := *card
		agents = append(agents, &copied)
	}
	return agents, nil
}

// Sets every card's state.
func (self *pageProgramsTestCards) setState(state sidecar.AgentState) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, card := range self.cards {
		card.State = state
	}
}

// A subscription's waits and clock, driven by the test: each wait is heard with its length and ends when fired.
type pageProgramsTestClock struct {
	waits chan pageProgramsTestWait

	stateLock sync.Mutex
	now       time.Time
}

// One wait a subscription began.
type pageProgramsTestWait struct {
	d    time.Duration
	fire chan time.Time
}

func (self *pageProgramsTestClock) Now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now
}

func (self *pageProgramsTestClock) After(d time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	self.waits <- pageProgramsTestWait{d: d, fire: fire}
	return fire
}

// The next wait the subscription began, failing where it is not d long.
func (self *pageProgramsTestClock) next(t *testing.T, d time.Duration) pageProgramsTestWait {
	t.Helper()
	select {
	case wait := <-self.waits:
		if wait.d != d {
			t.Fatalf("the subscription waited %v, want %v", wait.d, d)
		}
		return wait
	case <-time.After(2 * time.Minute):
		t.Fatal("the subscription never waited")
		return pageProgramsTestWait{}
	}
}

// The next program_status message the page heard through the Worker's event function, with its status's own JSON.
func pageProgramsTestStatus(t *testing.T, messages chan string) (*sidecar.ProgramPageStatusMessage, json.RawMessage) {
	t.Helper()
	select {
	case heard := <-messages:
		message := &sidecar.ProgramPageStatusMessage{}
		raw := &struct {
			Status json.RawMessage `json:"status"`
		}{}
		if err := json.Unmarshal([]byte(heard), message); err != nil || json.Unmarshal([]byte(heard), raw) != nil ||
			message.Kind != sidecar.ProgramPageStatusMessageKind {
			t.Fatalf("the page heard %s: %v", heard, err)
		}
		return message, raw.Status
	case <-time.After(2 * time.Minute):
		t.Fatal("the page heard no status")
		return nil, nil
	}
}

// The page's live status on this leg (program-progress-page-leg), entry to result: program_status through the Worker's
// routing answers the root's v1 object byte for byte as the list gives it natively; program_subscribe posts it through
// the Worker's event function, the change after a wake within the least interval coalesced into one post; and once
// the page's authorization fails the subscription is retired with a last message saying so and nothing more is heard.
func TestProgramsPageLegStatusAndSubscribe(t *testing.T) {
	messages := pageHarnessTestEvents(t)
	program := pageProgramsTestProgram("Weekly summary", true)
	store := newPageProgramsTestStore(program)
	now := time.Date(2026, time.December, 16, 9, 0, 0, 0, time.UTC)
	cards := &pageProgramsTestCards{cards: []*sidecar.ProgramListAgent{{Name: "lead", AgentId: sidecar.NewId(),
		SidecarId: sidecar.NewId(), Host: "desk2", Model: pageHarnessTestModel, Program: program.Id, Started: now.Add(-time.Hour),
		State: sidecar.AgentStateWorking, StatusTime: now.Add(-time.Minute), RunId: sidecar.NewId(), Activity: "running go test"}}}
	list, err := sidecar.NewProgramList(&sidecar.ProgramListSources{Definitions: store.definitions, Agents: cards.agents,
		Tagged: func() bool { return false }, SidecarId: sidecar.NewId(), Now: func() time.Time { return now }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var authorizedLock sync.Mutex
	var authorizedErr error
	authorized := func() error {
		authorizedLock.Lock()
		defer authorizedLock.Unlock()
		return authorizedErr
	}
	var feedLock sync.Mutex
	var feed func()
	feedEnded := make(chan struct{}, 1)
	clock := &pageProgramsTestClock{waits: make(chan pageProgramsTestWait, 16), now: now}
	settings := sidecar.DefaultProgramSettings()
	part, err := newPagePrograms(&sidecar.ProgramPageHostArgs{
		List:       func() (*sidecar.ProgramList, error) { return list, nil },
		Authorized: authorized,
		Watch: func(changed func()) (func(), error) {
			feedLock.Lock()
			defer feedLock.Unlock()
			feed = changed
			return func() { feedEnded <- struct{}{} }, nil
		},
		Port:  pageHarnessEventPort{},
		Now:   clock.Now,
		After: clock.After,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(part.Close)
	entries := pageProgramsTestEntries(map[string]pageComponent{pageProgramsComponentName: part})
	nativeJson := func() []byte {
		t.Helper()
		status, err := list.Status(context.Background(), program.Id)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(status)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	encoded, ok := handlePageComponentRequest(context.Background(), entries, pageComponentRegistrations,
		[]byte(`{"id":"p1","op":"program_status","program":"`+program.Id.String()+`"}`))
	reply := &struct {
		Id       string          `json:"id"`
		Ok       bool            `json:"ok"`
		Programs json.RawMessage `json:"programs"`
	}{}
	if !ok || json.Unmarshal(encoded, reply) != nil || !reply.Ok || reply.Id != "p1" || !bytes.Equal(reply.Programs, nativeJson()) {
		t.Fatalf("program_status on the page: %s\nwant %s", encoded, nativeJson())
	}

	subscribed := &sidecar.ProgramPageSubscribed{}
	if reply := pageProgramsTestCall(t, entries, `{"id":"s1","op":"program_subscribe","subscription":"follow-1","program":"`+
		program.Id.String()+`"}`, subscribed); reply["ok"] != true || subscribed.Subscription != "follow-1" {
		t.Fatalf("program_subscribe: %v %+v", reply, subscribed)
	}
	message, status := pageProgramsTestStatus(t, messages)
	if message.Subscription != "follow-1" || message.Status == nil || message.Status.Busy != sidecar.AgentStateWorking ||
		!bytes.Equal(status, nativeJson()) {
		t.Fatalf("the first post %+v %s", message, status)
	}
	clock.next(t, settings.PageStatusCheckInterval)

	// a change and its wake within the least interval: the read waits it out, then posts once
	cards.setState(sidecar.AgentStateWaiting)
	feedLock.Lock()
	wake := feed
	feedLock.Unlock()
	wake()
	clock.next(t, settings.PageStatusMinInterval).fire <- time.Time{}
	message, status = pageProgramsTestStatus(t, messages)
	if message.Status == nil || message.Status.Busy != sidecar.AgentStateWaiting || !bytes.Equal(status, nativeJson()) {
		t.Fatalf("after the change %+v %s", message, status)
	}
	clock.next(t, settings.PageStatusCheckInterval)

	// sign-out: the page's authorization fails, the subscription is retired and its feed ends
	authorizedLock.Lock()
	authorizedErr = sidecar.ErrSidecarClosed
	authorizedLock.Unlock()
	wake()
	clock.next(t, settings.PageStatusMinInterval).fire <- time.Time{}
	message, status = pageProgramsTestStatus(t, messages)
	if !message.Ended || message.Code != "refused" || message.Reason != sidecar.ProgramPageReasonNotAuthorized || len(status) != 0 {
		t.Fatalf("the retired subscription's last message: %+v", message)
	}
	select {
	case <-feedEnded:
	case <-time.After(2 * time.Minute):
		t.Fatal("the retired subscription's feed never ended")
	}
	if reply := pageProgramsTestCall(t, entries, `{"id":"p2","op":"program_status"}`, nil); reply["ok"] != false ||
		reply["reason"] != sidecar.ProgramPageReasonNotAuthorized {
		t.Fatalf("program_status after sign-out: %v", reply)
	}
	select {
	case heard := <-messages:
		t.Fatalf("the page heard %s after the retirement", heard)
	default:
	}
}

// The programs part of the opened network, nil without one.
func pageProgramsTestPart(worker *pageWorker) *pagePrograms {
	for _, entry := range worker.current().components {
		if programs, ok := entry.component.(*pagePrograms); ok {
			return programs
		}
	}
	return nil
}

// The network's own check: a page opened as one of the member's devices but not enrolled, and a page opened without
// member operations, read no program's status and follow none, refused not_authorized through the opened network's
// route; a quick burner has no programs part, so its route never reaches one.
func TestProgramsPageStatusRefusedUnlessAdmittedMember(t *testing.T) {
	for _, memberDevice := range []bool{true, false} {
		worker := testPageWorker(t)
		networkId := sidecar.NewId()
		if _, err := worker.open(&pageOpenConfig{NetworkId: networkId.String(), MemberId: testMemberId.String(), Urls: testPageServiceUrls(), MemberDevice: memberDevice}); err != nil {
			t.Fatal(err)
		}
		if worker.current().programsAuthorized() == nil {
			t.Fatalf("an unenrolled page (member device %v) stands authorized", memberDevice)
		}
		if pageProgramsTestPart(worker) == nil {
			t.Fatalf("the opened network (member device %v) has no programs part", memberDevice)
		}
		for _, request := range []string{`{"id":"p1","op":"program_status"}`,
			`{"id":"p1","op":"program_subscribe","subscription":"follow-1"}`} {
			reply := map[string]any{}
			if err := json.Unmarshal(worker.handle(context.Background(), []byte(request)), &reply); err != nil {
				t.Fatal(err)
			}
			if reply["ok"] != false || reply["code"] != "refused" || reply["reason"] != sidecar.ProgramPageReasonNotAuthorized ||
				reply["programs"] != nil {
				t.Fatalf("member device %v, %s: %v", memberDevice, request, reply)
			}
		}
	}
	burner := testPageWorker(t)
	if _, err := burner.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), Urls: testPageServiceUrls(), Burner: true}); err != nil {
		t.Fatal(err)
	}
	if pageProgramsTestPart(burner) != nil {
		t.Fatal("a quick burner has a programs part")
	}
	reply := map[string]any{}
	if err := json.Unmarshal(burner.handle(context.Background(), []byte(`{"id":"b1","op":"program_status"}`)), &reply); err != nil ||
		reply["ok"] != false || reply["programs"] != nil {
		t.Fatalf("a quick burner's program_status: %v, %v", reply, err)
	}
}
