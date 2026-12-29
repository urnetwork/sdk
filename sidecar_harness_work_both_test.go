//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The bot tab's agents, a run's work and a compaction read through both backends over one Harness: an app attached to
// ur daemon gets the values an app with its own core gets.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// One Harness through its own view and through a remote-mode view on a daemon that serves it.
type testHarnessBothWorld struct {
	router *sidecarHarnessTestRouter
	local  *SidecarHarness
	remote *SidecarHarness
}

func newTestHarnessBothWorld(t *testing.T) *testHarnessBothWorld {
	t.Helper()
	router := newSidecarHarnessTestRouter(t)
	local, _ := newSidecarHarnessWorkTest(t, router, 0)
	harnessOf := func(call *sidecar.DaemonCall) (*sidecar.Harness, error) {
		return local.harness, nil
	}
	methods := sidecar.HarnessWorkDaemonMethods(&sidecar.HarnessWorkDaemonArgs{
		Harness: harnessOf,
		Person: func(ctx context.Context, call *sidecar.DaemonCall) bool {
			return call.Confirmed
		},
	})
	methods = append(methods, &sidecar.DaemonMethod{Name: sidecar.HarnessDaemonMethodWorkEarlier, Network: true,
		Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			params := &sidecar.HarnessWorkEarlierParams{}
			if err := json.Unmarshal(call.Params, params); err != nil {
				return nil, err
			}
			goals, err := local.harness.EarlierWorkGoals(params.Agent, params.Run, params.Before)
			return &sidecar.HarnessWorkEarlierReply{Goals: goals}, err
		}})
	remote, _ := newTestDaemonPair(t, newTestEnrolledSidecar(t).Core(), methods)
	view, err := remote.NewHarness("{}")
	if err != nil {
		t.Fatal(err)
	}
	return &testHarnessBothWorld{router: router, local: local, remote: view}
}

// The views by the backend each reads.
func (self *testHarnessBothWorld) views() map[string]*SidecarHarness {
	return map[string]*SidecarHarness{"local": self.local, "daemon": self.remote}
}

// The agents without the shares of a run's time so far, which moves on between two reads.
func testAgentsAtOneTime(t *testing.T, agentsJson string) string {
	t.Helper()
	agents := []map[string]any{}
	if err := json.Unmarshal([]byte(agentsJson), &agents); err != nil {
		t.Fatal(err)
	}
	for _, agent := range agents {
		activity, _ := agent["run_activity"].(map[string]any)
		if parallel, ok := activity["parallel"].(map[string]any); ok {
			for _, name := range []string{"wallMs", "parallel", "toolShare"} {
				if _, ok := parallel[name].(float64); !ok {
					t.Errorf("a run's time has no %s: %v", name, parallel)
				}
				delete(parallel, name)
			}
		}
	}
	encoded, err := json.Marshal(agents)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// Every view a person opens on a run answers the same from both backends: the agents, the state, a step's items and
// the earlier goals. An agent or a run the Harness does not have is refused alike.
func TestSidecarHarnessWorkAnswersAlikeOnBothBackends(t *testing.T) {
	world := newTestHarnessBothWorld(t)
	agent, localWork := testSidecarHarnessWorkAgent(t, world.local, "planner")
	other, _ := testSidecarHarnessWorkAgent(t, world.local, "other")
	if err := agent.Run().Taint(t.Context(), sidecar.RunTaintUntrustedData); err != nil {
		t.Fatal(err)
	}
	testSidecarHarnessWorkReport(t, world.local, world.router, agent, sidecar.AgentToolWorkPlan, `{"goal":"The first goal","steps":[]}`)
	testSidecarHarnessWorkPrompt(t, world.local, world.router, agent,
		sidecarHarnessTestToolCall("plan", sidecar.AgentToolWorkPlan, `{"goal":"Review items","done":"Review every item","first_pass":["review"],"deadline":"in an hour","steps":[{"id":"review","title":"Review","state":"doing"}]}`),
		sidecarHarnessTestToolCall("items", sidecar.AgentToolWorkItems, `{"step":"review","total":3,"items":[
			{"id":"one","name":"One","state":"done","note":"<read>"},{"id":"two","name":"Two","state":"failed"},{"id":"three","name":"Three","state":"todo"}]}`))
	remoteWork, err := world.remote.Work(agent.Id().String(), agent.Run().Id().String())
	if err != nil {
		t.Fatal(err)
	}

	for name, read := range map[string][2]func() (string, error){
		"Agents":       {world.local.Agents, world.remote.Agents},
		"Items":        {func() (string, error) { return localWork.Items(`{"step":"review"}`) }, func() (string, error) { return remoteWork.Items(`{"step":"review"}`) }},
		"Items failed": {func() (string, error) { return localWork.Items(`{"step":"review","state":"failed"}`) }, func() (string, error) { return remoteWork.Items(`{"step":"review","state":"failed"}`) }},
		"EarlierGoals": {func() (string, error) { return localWork.EarlierGoals("") }, func() (string, error) { return remoteWork.EarlierGoals("") }},
	} {
		local, localErr := read[0]()
		remote, remoteErr := read[1]()
		if name == "Agents" {
			local, remote = testAgentsAtOneTime(t, local), testAgentsAtOneTime(t, remote)
		}
		if localErr != nil || remoteErr != nil || local != remote {
			t.Errorf("%s: this process answers %s (%v), the daemon %s (%v)", name, local, localErr, remote, remoteErr)
		}
	}
	local := readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, localWork.State)
	remote := readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, remoteWork.State)
	if !local.ShowsSame(&remote) || remote.Work == nil || remote.Work.Goal != "Review items" || remote.Activity == nil {
		t.Errorf("the state: this process answers %+v, the daemon %+v", local, remote)
	}

	for name, view := range world.views() {
		for _, ids := range [][2]sidecar.Id{{agent.Id(), other.Run().Id()}, {sidecar.NewId(), agent.Run().Id()}} {
			if work, err := view.Work(ids[0].String(), ids[1].String()); work != nil || !errors.Is(err, sidecar.ErrHarnessAgentUnknown) {
				t.Errorf("%s opened another run: %v", name, err)
			}
		}
		if _, err := view.Work("not-an-id", agent.Run().Id().String()); !errors.Is(err, errSidecarHarnessRequest) {
			t.Errorf("%s took a malformed id: %v", name, err)
		}
	}
	for name, work := range map[string]*SidecarHarnessWork{"local": localWork, "daemon": remoteWork} {
		if _, err := work.Items(`{"step":"review","unknown":true}`); !errors.Is(err, errSidecarHarnessRequest) {
			t.Errorf("%s took a query it does not know: %v", name, err)
		}
	}
}

// A plan's page reads its items from either backend, for the run's own goal alone, and shows an older daemon's refusal
// by its id.
func TestSidecarPlanPageReadsAlikeOnBothBackends(t *testing.T) {
	world := newTestHarnessBothWorld(t)
	agent, work := testSidecarHarnessWorkAgent(t, world.local, "planner")
	testSidecarHarnessWorkPrompt(t, world.local, world.router, agent,
		sidecarHarnessTestToolCall("plan", sidecar.AgentToolWorkPlan, `{"goal":"Review items","done":"Review every item","first_pass":["review"],"deadline":"in an hour","steps":[{"id":"review","title":"Review","state":"doing"}]}`),
		sidecarHarnessTestToolCall("items", sidecar.AgentToolWorkItems, `{"step":"review","total":1,"items":[{"id":"one","name":"One","state":"todo"}]}`))
	want, err := work.Items(`{"step":"review"}`)
	if err != nil {
		t.Fatal(err)
	}
	goalRevision := int64(readSidecarHarnessWorkTest[sidecarHarnessWorkState](t, work.State).Work.GoalRevision)
	sourceOf := func(view *SidecarHarness) *sidecarHarnessPlanSource {
		return &sidecarHarnessPlanSource{owner: &Sidecar{ctx: t.Context(), openedHarness: view}, agentId: agent.Id().String(), runId: agent.Run().Id().String()}
	}
	for name, view := range world.views() {
		source := sourceOf(view)
		if items, err := source.items(t.Context(), goalRevision, []byte(`{"step":"review"}`)); err != nil || string(items) != want {
			t.Errorf("%s: %s, %v, want %s", name, items, err, want)
		}
		if items, err := source.items(t.Context(), goalRevision+1, []byte(`{"step":"review"}`)); err == nil || items != nil {
			t.Errorf("%s read another goal's step: %s", name, items)
		}
	}
	// a run that another device or an enclave has with no thread open here, or that is over
	for name, view := range world.views() {
		source := sourceOf(view)
		source.runId = sidecar.NewId().String()
		failures := make(chan error, 1)
		sub, err := source.follow(func(encoded []byte, err error) {
			if encoded != nil || err == nil {
				t.Errorf("%s told of a run it doesn't have: %s", name, encoded)
			}
			failures <- err
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		followErr := <-failures
		sub.Close()
		_, itemsErr := source.items(t.Context(), goalRevision, []byte(`{"step":"review"}`))
		_, earlierErr := source.earlierGoals(t.Context(), 0)
		for _, err := range []error{followErr, itemsErr, earlierErr} {
			var unread *sidecarReadError
			if !errors.As(err, &unread) || unread.state != SidecarReadUnavailable || unread.id != SidecarPlanRunNotHere {
				t.Errorf("%s: a run it doesn't have: %v", name, err)
			}
		}
		// its thread told the plan: the names and the goals before are on its own device
		source.linked.Store(true)
		var elsewhere *sidecarReadError
		if _, err := source.items(t.Context(), goalRevision, []byte(`{"step":"review"}`)); !errors.As(err, &elsewhere) || elsewhere.id != sidecarPlanItemsElsewhere {
			t.Errorf("%s: the items of a run elsewhere: %v", name, err)
		}
		if goals, err := source.earlierGoals(t.Context(), 0); err != nil || string(goals) != `{"goals":[]}` {
			t.Errorf("%s: the goals before of a run elsewhere: %s, %v", name, goals, err)
		}
	}
	older, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: newTestComputeDaemon(nil)}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	var unread *sidecarReadError
	if _, err := sourceOf(older).items(t.Context(), goalRevision, []byte(`{"step":"review"}`)); !errors.As(err, &unread) ||
		unread.state != SidecarReadUnavailable || unread.id != SidecarErrorUnsupported {
		t.Errorf("an older daemon's items: %v", err)
	}
}

// A listener hears the state it opened on, the newest report after it, and then the agent's close, on both backends.
func TestSidecarHarnessWorkFollowsAlikeOnBothBackends(t *testing.T) {
	for name := range (&testHarnessBothWorld{}).views() {
		world := newTestHarnessBothWorld(t)
		agent, _ := testSidecarHarnessWorkAgent(t, world.local, "planner")
		testSidecarHarnessWorkReport(t, world.local, world.router, agent, sidecar.AgentToolWorkPlan, `{"goal":"The first goal","steps":[]}`)
		work, err := world.views()[name].Work(agent.Id().String(), agent.Run().Id().String())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		states := make(chan string, 64)
		detached := make(chan struct{})
		sub, err := work.Subscribe(sidecarHarnessWorkTestObserver{
			sidecarHarnessWorkTestListener: func(state string) { states <- state },
			detached:                       func() { close(detached) },
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		first := sidecarHarnessWorkState{}
		if err := json.Unmarshal([]byte(<-states), &first); err != nil || first.Revision != 1 || first.Work == nil || first.Work.Goal != "The first goal" {
			t.Fatalf("%s: the first state %+v, %v", name, first, err)
		}
		testSidecarHarnessWorkReport(t, world.local, world.router, agent, sidecar.AgentToolWorkPlan, `{"goal":"The next goal","steps":[]}`)
		testAwaitWorkRevision(t, states, 2)
		agent.Close()
		testAwaitWorkClosed(t, states, agent, 2, true)
		<-detached
		sub.Close()
	}
}

// A person's compaction runs on either backend, and an agent that is not open is refused alike.
func TestSidecarHarnessCompactsAlikeOnBothBackends(t *testing.T) {
	world := newTestHarnessBothWorld(t)
	for name, view := range world.views() {
		agent, _ := testSidecarHarnessWorkAgent(t, world.local, name)
		world.router.script(sidecarHarnessTestText("An answer."))
		if err := world.local.Prompt(agent.Id().String(), "A question."); err != nil {
			t.Fatal(err)
		}
		if err := agent.WaitForIdle(t.Context()); err != nil {
			t.Fatal(err)
		}
		world.router.script(sidecarHarnessTestText("The summary."))
		if err := view.Compact(agent.Id().String(), "Keep the question."); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		agent.Close()
		for _, agentId := range []string{agent.Id().String(), sidecar.NewId().String(), "not-an-id"} {
			if err := view.Compact(agentId, ""); !errors.Is(err, errSidecarHarnessAgent) {
				t.Errorf("%s compacted an agent that is not open: %v", name, err)
			}
		}
	}
}

// A daemon whose model still works on the summary for the first stillRuns answers.
type testCompactingDaemon struct {
	*testComputeDaemon
	compactionId sidecar.Id
	stillRuns    int
}

func (self *testCompactingDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.replies = map[string]any{sidecar.HarnessDaemonMethodCompact: &sidecar.HarnessCompactReply{Compaction: self.compactionId, Done: self.stillRuns == 0}}
		self.stillRuns -= 1
	}()
	return self.testComputeDaemon.call(ctx, method, params, confirmed, result)
}

// The app asks after a compaction until its summary is in place, however many of the daemon's waits the model takes. Only
// the first call starts one: each later one names it, and has no instructions.
func TestSidecarHarnessCompactIsAskedAfterUntilItsEnd(t *testing.T) {
	daemon := &testCompactingDaemon{testComputeDaemon: newTestComputeDaemon(nil), compactionId: sidecar.NewId(), stillRuns: 3}
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: daemon}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	agentId := sidecar.NewId()
	if err := view.Compact(agentId.String(), "Keep the totals."); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 4 {
		t.Fatalf("%d calls, want one for each answer", len(calls))
	}
	for i, call := range calls {
		params := &sidecar.HarnessCompactParams{}
		if err := json.Unmarshal(call.params, params); err != nil {
			t.Fatal(err)
		}
		if call.method != sidecar.HarnessDaemonMethodCompact || !call.confirmed || params.Agent != agentId.String() || params.WaitMs <= 0 {
			t.Errorf("call %d: %s, confirmed %t, %+v", i, call.method, call.confirmed, params)
		}
		if first := i == 0; first != (params.Compaction == nil) || first != (params.Instructions == "Keep the totals.") ||
			!first && (*params.Compaction != daemon.compactionId || params.Instructions != "") {
			t.Errorf("call %d asks %+v", i, params)
		}
	}
}

// A daemon with none of the methods answers the id a screen shows, for each call.
func TestSidecarHarnessWorkUnsupportedByAnOlderDaemon(t *testing.T) {
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: newTestComputeDaemon(nil)}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	agentId, runId := sidecar.NewId().String(), sidecar.NewId().String()
	for name, call := range map[string]func() error{
		"Agents":  func() error { _, err := view.Agents(); return err },
		"Work":    func() error { _, err := view.Work(agentId, runId); return err },
		"Compact": func() error { return view.Compact(agentId, "") },
	} {
		if err := call(); err == nil || err.Error() != SidecarErrorUnsupported {
			t.Errorf("%s: %v, want %s", name, err, SidecarErrorUnsupported)
		}
	}
}

// Every call that reads or changes a run carries the person's confirmation, which the daemon refuses it without.
func TestSidecarHarnessWorkCallsAreConfirmed(t *testing.T) {
	agentId, runId := sidecar.NewId(), sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{
		sidecar.HarnessDaemonMethodAgents:    &sidecar.HarnessAgentsReply{},
		sidecar.HarnessDaemonMethodWorkState: &sidecar.HarnessWorkStateReply{State: &sidecar.HarnessWorkView{Agent: agentId, Run: runId}},
		sidecar.HarnessDaemonMethodWorkItems: &sidecar.HarnessWorkItemPage{},
		sidecar.HarnessDaemonMethodCompact:   &sidecar.HarnessCompactReply{Done: true},
	})
	view, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: daemon}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if agents, err := view.Agents(); err != nil || agents != "[]" {
		t.Fatalf("no agents: %s, %v", agents, err)
	}
	work, err := view.Work(agentId.String(), runId.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := work.Items(`{"step":"review"}`); err != nil {
		t.Fatal(err)
	}
	if err := view.Compact(agentId.String(), ""); err != nil {
		t.Fatal(err)
	}
	methods := []string{}
	for _, call := range daemon.taken() {
		methods = append(methods, call.method)
		if !call.confirmed {
			t.Errorf("%s went without the person's confirmation", call.method)
		}
	}
	if want := []string{sidecar.HarnessDaemonMethodAgents, sidecar.HarnessDaemonMethodWorkState, sidecar.HarnessDaemonMethodWorkItems,
		sidecar.HarnessDaemonMethodCompact}; !slices.Equal(methods, want) {
		t.Errorf("the calls %v, want %v", methods, want)
	}
}
