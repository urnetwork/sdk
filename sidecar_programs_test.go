//go:build !ios_extension && !js

package sdk

// Programs() for the apps (sidecar_programs.go; PROG-M13-06; DESIGN-COMPUTE §29.6, §15.3): the accessor is made once
// and never answers nil; on the local backend List, Show, Stop and Favorite answer the root's ProgramList over fake
// sources, a program's page carrying its graph with each agent's live state and no instruction text; Run reaches the
// Harness and a refusal keeps its code; on the remote backend the person's acts go confirmed and a refusal keeps its code;
// a listener hears the list as it stands and then each change, never a read that failed; the later tasks' pairs stay
// listed unbuilt in §15.3's table; and every exported signature is one gomobile binds.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A program list over fake sources, the root's ProgramList as the local backend reads it.
type testProgramsWorld struct {
	stateLock sync.Mutex
	now       time.Time
	self      sidecar.Id
	versions  []*sidecar.ProgramVersion
	agents    []*sidecar.ProgramListAgent
	local     []*sidecar.ProgramLocalAgent
	puts      []*sidecar.ProgramPutArgs
	aborted   []string
	agentsErr error
}

func newTestProgramsWorld() *testProgramsWorld {
	return &testProgramsWorld{now: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC), self: sidecar.NewId()}
}

// The list over the world's sources as they stand at each read.
func (self *testProgramsWorld) list() (*sidecar.ProgramList, error) {
	return sidecar.NewProgramList(&sidecar.ProgramListSources{
		Definitions: func(ctx context.Context) ([]*sidecar.ProgramVersion, error) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return slices.Clone(self.versions), nil
		},
		Agents: func(ctx context.Context) ([]*sidecar.ProgramListAgent, error) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.agentsErr != nil {
				return nil, self.agentsErr
			}
			return slices.Clone(self.agents), nil
		},
		LocalAgents: func() ([]*sidecar.ProgramLocalAgent, error) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return slices.Clone(self.local), nil
		},
		Spend: func(ctx context.Context) (map[sidecar.Id]sidecar.ProgramAgentSpend, error) {
			return map[sidecar.Id]sidecar.ProgramAgentSpend{}, nil
		},
		// every daemon has them, and none is set here
		Schedules: func(ctx context.Context) ([]*sidecar.ProgramListSchedule, error) {
			return []*sidecar.ProgramListSchedule{}, nil
		},
		Put: func(ctx context.Context, args *sidecar.ProgramPutArgs) (*sidecar.RecordEntryRef, error) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.puts = append(self.puts, args)
			entryId := sidecar.NewId()
			for i, version := range self.versions {
				if version.Program.Id == args.Program.Id {
					self.versions[i] = &sidecar.ProgramVersion{Program: args.Program, EntryId: entryId}
				}
			}
			return &sidecar.RecordEntryRef{EntryId: entryId}, nil
		},
		Tagged:    func() bool { return false },
		SidecarId: self.self,
		Now:       func() time.Time { return self.now },
	}, nil)
}

// Adds a program whose manifest names agents, the first its entry, each with a role and instructions.
func (self *testProgramsWorld) program(name string, agents ...string) *sidecar.Program {
	program := &sidecar.Program{Id: sidecar.NewId(), Kind: sidecar.ProgramKindPrompt, Name: name, Trusted: true,
		Description: "Reviews the day's changes."}
	for _, agent := range agents {
		program.Agents = append(program.Agents, sidecar.ProgramAgent{
			Spec: sidecar.HarnessAgentSpec{Name: agent, Model: "example-model", Profile: sidecar.HarnessProfileLocal,
				Instructions: "SECRET-INSTRUCTIONS of " + agent},
			Role: agent + " role",
		})
	}
	if 0 < len(agents) {
		program.Entry = agents[0]
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.versions = append(self.versions, &sidecar.ProgramVersion{Program: program, EntryId: sidecar.NewId()})
	return program
}

// Adds a card of program's on sidecarId with a fresh status of state.
func (self *testProgramsWorld) card(name string, program sidecar.Id, sidecarId sidecar.Id, host string, state sidecar.AgentState,
	parent string) *sidecar.ProgramListAgent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	agent := &sidecar.ProgramListAgent{
		Name: name, AgentId: sidecar.NewId(), SidecarId: sidecarId, Host: host, Model: "example-model", Program: program,
		Parent: parent, Started: self.now.Add(-time.Hour), State: state, StatusTime: self.now.Add(-time.Minute),
		RunId: sidecar.NewId(),
	}
	self.agents = append(self.agents, agent)
	return agent
}

// Adds an agent of program's this device's Harness runs now.
func (self *testProgramsWorld) localAgent(name string, program sidecar.Id) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.local = append(self.local, &sidecar.ProgramLocalAgent{
		AgentId: sidecar.NewId(), Name: name, Program: program, Model: "example-model", Running: true,
		Abort: func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.aborted = append(self.aborted, name)
		},
	})
}

// A Programs wrapper over the world on the local backend.
func (self *testProgramsWorld) wrapper() *SidecarPrograms {
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background()})
	programs.localList = self.list
	return programs
}

// The accessor answers one wrapper at every call, open, bare or closed, and concurrent first calls held at a barrier
// get the one the first to take stateLock made.
func TestProgramsAccessorMadeOnce(t *testing.T) {
	bare := &Sidecar{}
	first := bare.Programs()
	if first == nil || bare.Programs() != first {
		t.Fatalf("Programs answered %p, then %p", first, bare.Programs())
	}
	if !slices.ContainsFunc(bare.computeWrappersWithLock(), func(wrapper any) bool { return wrapper == any(first) }) {
		t.Error("the programs wrapper is not among the compute wrappers Close ends")
	}
	// a bare Sidecar has no core: its calls answer an error, never an empty list
	if listJson, err := first.List(""); listJson != "" || !errors.Is(err, errSidecarProgramsNoCore) {
		t.Errorf("a bare Sidecar's List: %q, %v", listJson, err)
	}

	held := &Sidecar{}
	const callerCount = 8
	started := sync.WaitGroup{}
	started.Add(callerCount)
	release := make(chan struct{})
	constructionsLock := sync.Mutex{}
	constructions := 0
	construct := func(args *sidecarComputeArgs) *SidecarPrograms {
		constructionsLock.Lock()
		constructions += 1
		constructionsLock.Unlock()
		// every caller has started before the first construction finishes
		started.Wait()
		<-release
		return newSidecarPrograms(args)
	}
	answers := make(chan *SidecarPrograms, callerCount)
	for range callerCount {
		go func() {
			started.Done()
			answers <- sidecarComputeWrapperOf(held, &held.programs, construct)
		}()
	}
	started.Wait()
	close(release)
	made := <-answers
	for range callerCount - 1 {
		if answer := <-answers; answer != made {
			t.Errorf("a concurrent first call got %p, another %p", answer, made)
		}
	}
	constructionsLock.Lock()
	constructionCount := constructions
	constructionsLock.Unlock()
	if made == nil || held.Programs() != made || constructionCount != 1 {
		t.Errorf("%d constructions, wrapper %p, then %p", constructionCount, made, held.Programs())
	}

	// after Close the same wrapper answers, and a listener added then is inert
	held.Close()
	if held.Programs() != made {
		t.Error("a closed Sidecar answered another wrapper")
	}
	listener := newTestProgramsListener()
	made.AddListener(listener).Close()
	select {
	case heard := <-listener.heard:
		t.Errorf("a listener added after Close heard %s", heard)
	default:
	}
}

// A program's page: the manifest's agents with their roles and models, then the ones its runs launched, each with its
// newest state and where it runs; the launch edges its cards show; its runs; and no agent's instructions.
func TestProgramsShowGraph(t *testing.T) {
	world := newTestProgramsWorld()
	program := world.program("Nightly review", "entry", "tester")
	desk2 := sidecar.NewId()
	world.card("entry", program.Id, world.self, "", sidecar.AgentStateWorking, "")
	world.card("tester", program.Id, desk2, "desk2", sidecar.AgentStateWaiting, "entry")
	world.card("helper", program.Id, desk2, "desk2", sidecar.AgentStateIdle, "tester")
	programs := world.wrapper()

	pageJson, err := programs.Show(program.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pageJson, "SECRET-INSTRUCTIONS") {
		t.Fatalf("the page carries instructions: %s", pageJson)
	}
	page := &sidecar.ProgramPage{}
	if err := json.Unmarshal([]byte(pageJson), page); err != nil {
		t.Fatal(err)
	}
	if page.Program == nil || page.Program.Id != program.Id || page.Entry != "entry" || page.Description != program.Description {
		t.Fatalf("page = %+v", page)
	}
	nodes := []string{}
	for _, node := range page.Nodes {
		nodes = append(nodes, node.Name+"/"+node.Role+"/"+node.Model+"/"+node.State)
	}
	if want := []string{"entry/entry role/example-model/working", "tester/tester role/example-model/waiting",
		"helper//example-model/idle"}; !slices.Equal(nodes, want) {
		t.Fatalf("nodes = %v, want %v", nodes, want)
	}
	if tester := page.Nodes[1]; !tester.Running || tester.Place == nil || tester.Place.Kind != sidecar.ProgramPlaceDevice ||
		tester.Place.Name != "desk2" {
		t.Fatalf("tester = %+v", tester)
	}
	launches := []string{}
	for _, edge := range page.Edges {
		if edge.Kind == sidecar.ProgramEdgeLaunches {
			launches = append(launches, edge.From+">"+edge.To)
		}
	}
	if !slices.Contains(launches, "entry>tester") || !slices.Contains(launches, "tester>helper") {
		t.Fatalf("launches = %v", launches)
	}
	if len(page.Runs) != 1 || page.Runs[0].Entry != "entry" || len(page.Runs[0].Agents) != 3 || !page.Runs[0].Running {
		t.Fatalf("runs = %+v", page.Runs)
	}

	// an id the member has no definition of, and one that does not parse
	if _, err := programs.Show(sidecar.NewId().String()); !errors.Is(err, sidecar.ErrProgramNotFound) {
		t.Errorf("an unknown program: %v", err)
	}
	if _, err := programs.Show("not-an-id"); !errors.Is(err, errSidecarProgramsRequest) {
		t.Errorf("a malformed id: %v", err)
	}
	// a filter names a part, else it is refused
	if _, err := programs.List(`{"part":"elsewhere"}`); !errors.Is(err, sidecar.ErrProgramInvalid) {
		t.Errorf("an unknown part: %v", err)
	}
	if _, err := programs.List(`{"parts":"running"}`); !errors.Is(err, errSidecarProgramsRequest) {
		t.Errorf("an unknown field: %v", err)
	}
	runningJson, err := programs.List(`{"part":"running"}`)
	if err != nil {
		t.Fatal(err)
	}
	running := &sidecar.ProgramListView{}
	if err := json.Unmarshal([]byte(runningJson), running); err != nil || len(running.Running) != 1 || len(running.All) != 0 {
		t.Fatalf("running = %s, %v", runningJson, err)
	}
}

// What a programs listener heard, in order.
type testProgramsListener struct {
	heard chan string
}

func newTestProgramsListener() *testProgramsListener {
	return &testProgramsListener{heard: make(chan string, 16)}
}

func (self *testProgramsListener) OnChange(changeJson string) {
	self.heard <- changeJson
}

// The next list the listener heard, failing past a guard.
func (self *testProgramsListener) next(t *testing.T) *sidecar.ProgramListView {
	t.Helper()
	select {
	case heard := <-self.heard:
		view := &sidecar.ProgramListView{}
		if err := json.Unmarshal([]byte(heard), view); err != nil {
			t.Fatal(err)
		}
		return view
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the listener heard nothing")
		return nil
	}
}

// A listener's wait, driven by the test: each read waits for a tick, and the test hears each wait begin.
type testProgramsTicks struct {
	waiting chan struct{}
	ticks   chan time.Time
}

func newTestProgramsTicks() *testProgramsTicks {
	return &testProgramsTicks{waiting: make(chan struct{}, 16), ticks: make(chan time.Time)}
}

func (self *testProgramsTicks) after(d time.Duration) <-chan time.Time {
	self.waiting <- struct{}{}
	return self.ticks
}

// Waits until the watch waits again, so its read is done.
func (self *testProgramsTicks) waited(t *testing.T) {
	t.Helper()
	select {
	case <-self.waiting:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the watch never waited")
	}
}

// A listener hears the list as it stands, then each change: the program records' feed wakes it at once, a tick reads
// the live state again, a tick with no change tells nothing, a read that fails tells nothing, and its Sub's close ends
// it. The JSON carries no instruction text.
func TestProgramsListenerOnChange(t *testing.T) {
	world := newTestProgramsWorld()
	program := world.program("Nightly review", "entry")
	programs := world.wrapper()
	ticks := newTestProgramsTicks()
	programs.after = ticks.after
	feedLock := sync.Mutex{}
	var feed func()
	feedEnded := make(chan struct{})
	programs.localWatch = func(changed func()) (func(), error) {
		feedLock.Lock()
		defer feedLock.Unlock()
		feed = changed
		return func() { close(feedEnded) }, nil
	}
	listener := newTestProgramsListener()
	sub := programs.AddListener(listener)

	// the list as it stands
	view := listener.next(t)
	if len(view.All) != 1 || view.All[0].Id != program.Id || len(view.Running) != 0 {
		t.Fatalf("first = %+v", view)
	}
	ticks.waited(t)

	// a new program wakes it through the records' feed
	second := world.program("Weekly report", "entry")
	feedLock.Lock()
	feed()
	feedLock.Unlock()
	view = listener.next(t)
	if len(view.All) != 2 {
		t.Fatalf("after a new program: %+v", view.All)
	}
	ticks.waited(t)

	// a tick with nothing changed tells nothing, though the read time moved
	world.stateLock.Lock()
	world.now = world.now.Add(time.Second)
	world.stateLock.Unlock()
	ticks.ticks <- time.Time{}
	ticks.waited(t)
	select {
	case heard := <-listener.heard:
		t.Fatalf("an unchanged list was told: %s", heard)
	default:
	}

	// an agent that starts running reaches it at the next tick
	world.card("entry", second.Id, world.self, "", sidecar.AgentStateWorking, "")
	ticks.ticks <- time.Time{}
	view = listener.next(t)
	if len(view.Running) != 1 || view.Running[0].Id != second.Id || view.Running[0].AgentsRunning != 1 {
		t.Fatalf("after a start: %+v", view.Running)
	}
	ticks.waited(t)

	// the agents' source failing is a change the list names, never an empty Running read as known
	world.stateLock.Lock()
	world.agentsErr = errors.New("the agents repo is away")
	world.stateLock.Unlock()
	ticks.ticks <- time.Time{}
	view = listener.next(t)
	if len(view.Running) != 0 || !slices.ContainsFunc(view.Unavailable, func(missing sidecar.ProgramListUnavailable) bool {
		return missing.Source == "agents" && missing.Reason == "unavailable"
	}) {
		t.Fatalf("after the agents failed: %+v", view)
	}
	ticks.waited(t)

	// the Sub's close ends the watch where it waits, with no tick, and the watch ends its feed as it returns
	sub.Close()
	select {
	case <-feedEnded:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the watch did not end at its Sub's close")
	}
	select {
	case heard := <-listener.heard:
		t.Fatalf("a closed listener heard %s", heard)
	default:
	}
}

// Run starts a run through the core's ProgramRun as the person's act, its refusals kept; Stop aborts this device's
// agents of the program alone; Favorite writes the star as the person's act; and on the remote backend Run, Stop and
// Favorite go confirmed with their params, while a refusal keeps the daemon's code.
func TestProgramsRunAndStop(t *testing.T) {
	world := newTestProgramsWorld()
	program := world.program("Nightly review", "entry", "tester")
	other := world.program("Other", "entry")
	world.localAgent("entry", program.Id)
	world.localAgent("tester", program.Id)
	world.localAgent("entry", other.Id)
	programs := world.wrapper()

	// the core's run, whose Harness this test stands in for once every check before it passes
	harnessReached := errors.New("the test's Harness")
	programs.localRun = func() (*sidecar.ProgramRun, error) {
		return sidecar.NewProgramRun(&sidecar.ProgramRunSources{
			Program: func(ctx context.Context, id sidecar.Id) (*sidecar.ProgramVersion, error) {
				world.stateLock.Lock()
				defer world.stateLock.Unlock()
				for _, version := range world.versions {
					if version.Program.Id == id {
						return version, nil
					}
				}
				return nil, sidecar.ErrProgramNotFound
			},
			Harness: func() (*sidecar.Harness, error) { return nil, harnessReached },
		}, nil)
	}
	refused := &sidecar.ProgramRunRefusedError{}
	if _, err := programs.Run(program.Id.String(), `{"repo":"site"}`); !errors.As(err, &refused) ||
		refused.Code != sidecar.ProgramRunRefusedInput || refused.Input != "repo" {
		t.Errorf("Run with an input the program does not ask for: %v", err)
	}
	if _, err := programs.Run(program.Id.String(), ""); !errors.Is(err, harnessReached) {
		t.Errorf("Run past its checks: %v", err)
	}
	if _, err := programs.Run(program.Id.String(), `{"enclave":"build-box","inputs":{}}`); !errors.As(err, &refused) || refused.Code != sidecar.ProgramRunRefusedPlace {
		t.Fatal("a missing management host fell back to the local Harness", err)
	}
	if _, err := programs.Run(program.Id.String(), `["repo"]`); !errors.Is(err, errSidecarProgramsRequest) {
		t.Errorf("Run with inputs that are not an object: %v", err)
	}
	if err := programs.Stop(program.Id.String()); err != nil {
		t.Fatal(err)
	}
	world.stateLock.Lock()
	aborted := slices.Sorted(slices.Values(world.aborted))
	world.stateLock.Unlock()
	if !slices.Equal(aborted, []string{"entry", "tester"}) {
		t.Fatalf("aborted %v", aborted)
	}
	if err := programs.Favorite(program.Id.String(), true); err != nil {
		t.Fatal(err)
	}
	world.stateLock.Lock()
	puts := slices.Clone(world.puts)
	world.stateLock.Unlock()
	if len(puts) != 1 || !puts[0].Program.Favorite || puts[0].Program.Id != program.Id || !puts[0].Confirmed ||
		puts[0].Source != sidecar.RecordSourceApprover {
		t.Fatalf("puts = %+v", puts)
	}
	// the star it already has writes nothing
	if err := programs.Favorite(program.Id.String(), true); err != nil {
		t.Fatal(err)
	}
	world.stateLock.Lock()
	putCount := len(world.puts)
	world.stateLock.Unlock()
	if putCount != 1 {
		t.Fatalf("a second star wrote: %d puts", putCount)
	}

	// remote: the acts go confirmed
	started := &sidecar.ProgramRunResult{Program: program.Id, Agent: sidecar.NewId(), Name: "entry", Run: sidecar.NewId(),
		Model: "example-model", Tainted: true}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodProgramRun:      started,
		sidecarControlMethodProgramStop:     &sidecar.ProgramStopResult{Stopped: []string{"entry"}},
		sidecarControlMethodProgramFavorite: map[string]bool{"favorite": true, "changed": true},
	})
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	runJson, err := remote.Run(program.Id.String(), `{"week":"2026-12-14"}`)
	result := &sidecar.ProgramRunResult{}
	if err != nil || json.Unmarshal([]byte(runJson), result) != nil || *result != *started {
		t.Fatalf("remote Run: %s, %v", runJson, err)
	}
	if err := remote.Stop(program.Id.String()); err != nil {
		t.Fatal(err)
	}
	if err := remote.Favorite(program.Id.String(), false); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 3 || calls[0].method != sidecarControlMethodProgramRun || !calls[0].confirmed ||
		calls[1].method != sidecarControlMethodProgramStop || !calls[1].confirmed ||
		calls[2].method != sidecarControlMethodProgramFavorite || !calls[2].confirmed {
		t.Fatalf("calls = %+v", calls)
	}
	run := &sidecarControlProgramRunParams{}
	if err := json.Unmarshal(calls[0].params, run); err != nil || run.Program != program.Id.String() ||
		run.Network != "the paired network" || len(run.Inputs) != 1 || run.Inputs["week"] != "2026-12-14" {
		t.Fatalf("run's params %s: %v", calls[0].params, err)
	}
	stop := &sidecarControlProgramParams{}
	if err := json.Unmarshal(calls[1].params, stop); err != nil || stop.Program != program.Id.String() || stop.Network != "the paired network" {
		t.Fatalf("stop's params %s: %v", calls[1].params, err)
	}
	favorite := &sidecarControlProgramFavoriteParams{}
	if err := json.Unmarshal(calls[2].params, favorite); err != nil || favorite.Favorite == nil || *favorite.Favorite {
		t.Fatalf("favorite's params %s: %v", calls[2].params, err)
	}

	// so does the keeping of a text that nobody checked, with the plans that the person chose again
	version := sidecar.NewId().String()
	keeper := newTestComputeDaemon(map[string]any{sidecarControlMethodProgramKeep: map[string]any{"entry_id": sidecar.Id{}}})
	keeping := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: keeper})
	if err := keeping.Keep(program.Id.String(), version, `{"writer":"example-model"}`); err != nil {
		t.Fatal(err)
	}
	if err := keeping.Keep(program.Id.String(), version, `["writer"]`); !errors.Is(err, errSidecarProgramsRequest) {
		t.Errorf("plans that are no object: %v", err)
	}
	if err := keeping.Keep(program.Id.String(), "", ""); !errors.Is(err, errSidecarProgramsRequest) {
		t.Errorf("no text: %v", err)
	}
	kept := &sidecarControlProgramKeepParams{}
	if calls := keeper.taken(); len(calls) != 1 || !calls[0].confirmed || json.Unmarshal(calls[0].params, kept) != nil || kept.Program != program.Id.String() ||
		kept.Version != version || kept.Network != "the paired network" || kept.PlanModels["writer"] != "example-model" {
		t.Fatalf("keep's calls: %+v", calls)
	}

	// a refusal keeps its code: the daemon's error comes back as it wrote it
	refusing := &testProgramsRefusingDaemon{testComputeDaemon: newTestComputeDaemon(nil),
		refusal: &sidecarControlError{Code: -32000, Message: sidecar.ErrProgramTaggedSidecar.Error()}}
	refusedRemote := newSidecarPrograms(&sidecarComputeArgs{ctx: context.Background(), remote: refusing})
	err = refusedRemote.Favorite(program.Id.String(), true)
	var controlErr *sidecarControlError
	if !errors.As(err, &controlErr) || controlErr.Code != -32000 || !strings.HasPrefix(controlErr.Message, "tagged_sidecar:") {
		t.Fatalf("a refused star: %v", err)
	}
}

// A daemon refusing every call with one error.
type testProgramsRefusingDaemon struct {
	*testComputeDaemon
	refusal error
}

func (self *testProgramsRefusingDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	return self.refusal
}

// The later tasks' pairs are §15.3's rows, owned by their tasks and listed unbuilt until each lands, and Run is
// PROG-M13-05's, built; the methods this task builds are declared and not listed.
func TestProgramsPairsListedUnbuilt(t *testing.T) {
	owners := map[string]string{}
	for _, method := range sdkComputeMethodDesign {
		if method.receiver == "SidecarPrograms" || method.name == "Programs" {
			owners[method.receiver+"."+method.name] = method.owner
		}
	}
	pairs := map[string]string{
		"SidecarPrograms.ReviewEditor": "PROG-M13-08", "SidecarPrograms.ProposeExport": "PROG-M13-08",
		"SidecarPrograms.DecideExport": "PROG-M13-08", "SidecarPrograms.DecideExportWithPlans": "PROG-M13-08",
		"SidecarPrograms.ReviewExport": "PROG-M13-08", "SidecarPrograms.Export": "PROG-M13-08",
		"SidecarPrograms.ReviewImport": "PROG-M13-10", "SidecarPrograms.Import": "PROG-M13-10",
		"SidecarPrograms.Trust":       "PROG-M13-10",
		"SidecarPrograms.ReviewTrust": "PROG-M13-10", "SidecarPrograms.TrustVersion": "PROG-M13-10",
		"SidecarPrograms.ReviewSchedule": "PROG-M13-11", "SidecarPrograms.Schedule": "PROG-M13-11",
		"SidecarPrograms.Unschedule":  "PROG-M13-11",
		"SidecarPrograms.ReviewShare": "PROG-M13-15", "SidecarPrograms.Share": "PROG-M13-15",
		"SidecarPrograms.Unshare": "PROG-M13-15", "SidecarPrograms.UnshareAll": "PROG-M13-15",
		"SidecarPrograms.NarrowShare": "PROG-M13-15",
		"SidecarPrograms.Run":         "PROG-M13-05",
	}
	declared := reflect.TypeOf(&SidecarPrograms{})
	for key, owner := range pairs {
		if owners[key] != owner {
			t.Errorf("%s is owned by %q, want %s", key, owners[key], owner)
		}
		_, isDeclared := declared.MethodByName(strings.TrimPrefix(key, "SidecarPrograms."))
		if !isDeclared && !slices.Contains(sdkComputeMethodUnbuilt, key) {
			t.Errorf("%s is neither declared nor listed unbuilt", key)
		}
	}
	for _, key := range []string{"Sidecar.Programs", "SidecarPrograms.List", "SidecarPrograms.Show", "SidecarPrograms.Stop",
		"SidecarPrograms.Favorite", "SidecarPrograms.AddListener"} {
		if owners[key] != "PROG-M13-06" {
			t.Errorf("%s is owned by %q", key, owners[key])
		}
		if slices.Contains(sdkComputeMethodUnbuilt, key) {
			t.Errorf("%s is built and still listed unbuilt", key)
		}
	}
	// Run is PROG-M13-05's, built and so not listed
	if slices.Contains(sdkComputeMethodUnbuilt, "SidecarPrograms.Run") {
		t.Error("Run is built and still listed unbuilt")
	}
}

// Every exported method of SidecarPrograms takes and answers only what gomobile binds: strings, bool, errors, the
// listener and Sub; and the listener's methods take strings alone.
func TestProgramsGomobileSignatures(t *testing.T) {
	allowed := map[reflect.Type]bool{
		reflect.TypeOf(""): true, reflect.TypeOf(true): true, reflect.TypeOf((*error)(nil)).Elem(): true,
		reflect.TypeOf((*Sub)(nil)).Elem(): true, reflect.TypeOf((*SidecarProgramsListener)(nil)).Elem(): true,
		reflect.TypeOf((*SidecarProgramStatusListener)(nil)).Elem(): true,
	}
	programsType := reflect.TypeOf(&SidecarPrograms{})
	for i := 0; i < programsType.NumMethod(); i += 1 {
		method := programsType.Method(i)
		for j := 1; j < method.Type.NumIn(); j += 1 {
			if !allowed[method.Type.In(j)] {
				t.Errorf("%s takes %s", method.Name, method.Type.In(j))
			}
		}
		for j := 0; j < method.Type.NumOut(); j += 1 {
			if !allowed[method.Type.Out(j)] {
				t.Errorf("%s answers %s", method.Name, method.Type.Out(j))
			}
		}
	}
	for _, listenerType := range []reflect.Type{reflect.TypeOf((*SidecarProgramsListener)(nil)).Elem(),
		reflect.TypeOf((*SidecarProgramStatusListener)(nil)).Elem()} {
		for i := 0; i < listenerType.NumMethod(); i += 1 {
			method := listenerType.Method(i)
			for j := 0; j < method.Type.NumIn(); j += 1 {
				if method.Type.In(j) != reflect.TypeOf("") {
					t.Errorf("the listener's %s takes %s", method.Name, method.Type.In(j))
				}
			}
		}
	}
}

// The app can review a model without acting. The control backend marks only the acceptance
// as confirmed and carries exactly the review returned with the preview.
func TestProgramsRefineReview(t *testing.T) {
	id := sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodProgramRefine: &sidecar.ProgramRefineView{Program: id, Model: "synthetic", Review: "reviewed"}})
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	preview, err := remote.Refine(id.String(), true, "synthetic", "")
	view := &sidecar.ProgramRefineView{}
	if err != nil || json.Unmarshal([]byte(preview), view) != nil || view.Program != id || view.Review != "reviewed" {
		t.Fatalf("preview: %s, %v", preview, err)
	}
	if _, err := remote.Refine(id.String(), true, "synthetic", view.Review); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].confirmed || !calls[1].confirmed {
		t.Fatalf("review phases: %+v", calls)
	}
	var params sidecarControlProgramRefineParams
	if json.Unmarshal(calls[1].params, &params) != nil || params.On == nil || !*params.On || params.Review != view.Review || params.Model != view.Model || params.Program != id.String() {
		t.Fatalf("review changed: %+v", params)
	}
}

// The program method sends a manual override only after parsing the
// person's timestamp. Inputs remain opaque.
func TestSidecarProgramsRunBy(t *testing.T) {
	id := sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodProgramRun: &sidecar.ProgramRunResult{Program: id, Agent: sidecar.NewId(), Run: sidecar.NewId()},
	})
	programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	for _, value := range []string{"", "in two hours", "2030-05-02T14:00:00", "0001-01-01T00:00:00Z"} {
		if _, err := programs.RunBy(id.String(), `{}`, value); !errors.Is(err, errSidecarProgramsRequest) {
			t.Fatalf("accepted %s: %v", value, err)
		}
	}
	for _, body := range []string{
		`{"enclave":"build-box","inputs":{}}`, `null`, `{"enclave":null}`, `{"inputs":"first","inputs":"second"}`,
		`{"enclave":"box","inputs":null}`, `{}{}`, `{} trailing`, `[]`, `{"inputs":3}`,
	} {
		if _, err := programs.RunBy(id.String(), body, "2030-05-02T14:00:00-05:00"); !errors.Is(err, errSidecarProgramsRequest) {
			t.Fatalf("accepted ambiguous manual start %q: %v", body, err)
		}
	}
	if _, err := programs.RunBy(id.String(), `{"note":"in 2 hours","enclave":"desk","inputs":"one"}`, "2030-05-02T14:00:00-05:00"); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	var run sidecarControlProgramRunParams
	if len(calls) != 1 || !calls[0].confirmed || calls[0].method != sidecarControlMethodProgramRun ||
		json.Unmarshal(calls[0].params, &run) != nil || run.Program != id.String() || run.Inputs["note"] != "in 2 hours" ||
		run.Inputs["enclave"] != "desk" || run.Inputs["inputs"] != "one" ||
		!run.Deadline.Equal(time.Date(2030, 5, 2, 19, 0, 0, 0, time.UTC)) {
		t.Fatalf("program call: %+v", calls)
	}
}

// Preserve the distinction between a finite run and an older daemon
// without that property. A page read never confirms a run.
func TestSidecarProgramsRunByPageScope(t *testing.T) {
	id := sidecar.NewId()
	for _, page := range []string{`{}`, `{"open_ended":false}`, `{"open_ended":true}`} {
		daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodProgramShow: json.RawMessage(page)})
		programs := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
		body, err := programs.Show(id.String())
		if err != nil || body != page {
			t.Fatalf("scope of %q changed to %q: %v", page, body, err)
		}
		calls := daemon.taken()
		if len(calls) != 1 || calls[0].confirmed || calls[0].method != sidecarControlMethodProgramShow {
			t.Fatal("unexpected control action")
		}
	}
}
