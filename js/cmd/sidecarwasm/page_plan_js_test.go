//go:build sidecar_testhooks && js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"testing"
	"time"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk"
)

// The snapshot of a plan's controller once isDone holds for it.
func testPagePlanUntil(t *testing.T, calls *pageControllerCalls, what string, isDone func(snapshot *sdk.SidecarPlanSnapshot) bool) *sdk.SidecarPlanSnapshot {
	t.Helper()
	deadline := time.After(time.Minute)
	for {
		value, _ := calls.since(0)
		snapshot := value.(*sdk.SidecarPlanSnapshot)
		if isDone(snapshot) {
			return snapshot
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatalf("%s: the read is %+v, the status %+v", what, *snapshot.Read, *snapshot.Status)
		}
	}
}

// ur.io's page draws the plan of a run from the Harness of its own Worker (DESIGN-UI.md's T25 to T27; CO-48): the bar's
// numbers and the steps as the agent reports them, a step's items, and the end of the run as its agent closes. A run
// that this Harness doesn't have is unavailable, and says why.
func TestPageControllersPlanReadsTheWorkersHarness(t *testing.T) {
	installTestPageWebSocket(t)
	worker := testPageWorker(t)
	testEnrollNetwork(t, worker, sidecar.NewId())
	local := worker.current().local
	// its state follows the enrollment, and a view is a member's from the start
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		status := local.Status()
		if status.State == sidecar.SidecarStateOnline || status.State == sidecar.SidecarStateOffline {
			break
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("the enrolled network is %+v", status)
		}
	}
	owner := sdk.NewSidecarOfPage(t.Context(), local)
	defer owner.Close()
	open := func(agentId sidecar.Id, runId sidecar.Id) *pageControllerCalls {
		calls := pageControllerOpeners["runPlan"].open(t.Context(), owner, pageControllerArgs{"agent_id": agentId.String(), "run_id": runId.String()})
		t.Cleanup(calls.lifecycle.Close)
		calls.lifecycle.Start()
		return calls
	}
	isNotHere := func(snapshot *sdk.SidecarPlanSnapshot) bool {
		return snapshot.Read.State == sdk.SidecarReadUnavailable && snapshot.Read.ErrorId == sdk.SidecarPlanRunNotHere &&
			snapshot.Status.State == sdk.SidecarWorkUnavailable && !snapshot.HasPlan
	}
	testPagePlanUntil(t, open(sidecar.NewId(), sidecar.NewId()), "a run that the core's own Harness doesn't have", isNotHere)

	settings := sidecar.DefaultHarnessSettings()
	settings.Work = sidecar.DefaultAgentWorkSettings()
	harness, err := sidecar.NewHarness(&sidecar.HarnessArgs{
		Settings: settings,
		Router: &pageHarnessTestRouter{catalog: pageHarnessTestCatalog(t), answer: "Reported.", turns: []*sidecar.InferToolCall{
			{Id: "plan-1", Name: sidecar.AgentToolWorkPlan, Arguments: `{"goal":"Check the links","done":"Each link answers","first_pass":["check"],"deadline":"in an hour","steps":[
				{"id":"read","title":"Read the pages","state":"done"},{"id":"check","title":"Check each link","state":"doing"}]}`},
			{Id: "items-1", Name: sidecar.AgentToolWorkItems, Arguments: `{"step":"check","total":3,"items":[
				{"id":"one","name":"One","state":"done"},{"id":"two","name":"Two","state":"failed"},{"id":"three","name":"Three","state":"todo"}]}`},
		}},
		Journal:   &pageHarnessTestJournal{systems: map[sidecar.Id]*sidecar.HarnessPiMessage{}},
		Skill:     &pageHarnessTestSkill{},
		Runs:      &pageHarnessTestRuns{runs: map[sidecar.Id]*sidecar.RunFile{}, taints: map[sidecar.Id][]sidecar.RunTaintReason{}},
		TurnHooks: map[string]sidecar.HarnessTurnHook{},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer harness.Close()
	agent, err := harness.NewAgent(t.Context(), &sidecar.HarnessAgentSpec{
		Name: "planner", Model: pageHarnessTestModel, Tools: []string{sidecar.AgentToolWorkPlan, sidecar.AgentToolWorkItems},
	})
	if err != nil {
		t.Fatal(err)
	}
	owner.SetHarnessForTest(t, harness)

	plan := open(agent.Id(), agent.Run().Id())
	testPagePlanUntil(t, plan, "a run with no goal yet", func(snapshot *sdk.SidecarPlanSnapshot) bool {
		return snapshot.Read.State == sdk.SidecarReadEmpty && !snapshot.HasPlan
	})
	if err := agent.Prompt(t.Context(), "Check the links.", nil); err != nil {
		t.Fatal(err)
	}
	snapshot := testPagePlanUntil(t, plan, "the plan with its items", func(snapshot *sdk.SidecarPlanSnapshot) bool {
		return snapshot.HasPlan && snapshot.Steps.Len() == 2 && snapshot.Steps.Get(1).HasItems
	})
	if snapshot.Status.State != sdk.SidecarWorkRun || snapshot.Status.Goal != "Check the links" || snapshot.Status.Finished != 1 || snapshot.Status.Total != 2 {
		t.Fatalf("the status is %+v", *snapshot.Status)
	}
	if _, err := plan.act("openStep", pageControllerArgs{"key": snapshot.Steps.Get(1).Key}); err != nil {
		t.Fatal(err)
	}
	testPagePlanUntil(t, plan, "the step's items", func(snapshot *sdk.SidecarPlanSnapshot) bool {
		return snapshot.Items != nil && snapshot.Items.Read.State == sdk.SidecarReadContent && snapshot.Items.Rows.Len() == 3
	})

	testPagePlanUntil(t, open(agent.Id(), sidecar.NewId()), "another run of the agent", isNotHere)
	agent.Close()
	testPagePlanUntil(t, plan, "the end of the run", func(snapshot *sdk.SidecarPlanSnapshot) bool {
		return snapshot.Closed && snapshot.HasPlan
	})
	testPagePlanUntil(t, open(agent.Id(), agent.Run().Id()), "a run that is over", isNotHere)
}
