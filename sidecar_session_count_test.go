//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A harness has sessions, and a session has one or more agents: every count and list of sessions counts the agent that
// leads, whatever helpers it has.

// The agents of the member on two devices: lead has a helper with a helper of its own, the orphans' leading agent is
// gone, and subagent is a connected harness's, open here with a helper of its own.
func testSessionAgentEntries() []*sidecar.AgentListEntry {
	entry := func(name string, parent string, state sidecar.AgentState) *sidecar.AgentListEntry {
		return &sidecar.AgentListEntry{Name: name, Parent: parent, State: string(state), Started: "2026-12-01T10:00:00Z"}
	}
	person := entry("me", "", "")
	person.Person = true
	return []*sidecar.AgentListEntry{
		person,
		entry("below", "helper", sidecar.AgentStateWaiting),
		entry("helper", "lead", sidecar.AgentStateIdle),
		entry("lead", "me", sidecar.AgentStateOffline),
		entry("orphan-1", "gone", sidecar.AgentStateWorking),
		entry("orphan-2", "gone", sidecar.AgentStateWorking),
		entry("other", "", sidecar.AgentStateIdle),
		entry("resting", "", sidecar.AgentStateOffline),
		entry("subagent", "", sidecar.AgentStateWorking),
		entry("subagent-helper", "subagent", sidecar.AgentStateWorking),
	}
}

func testSessionAgentStates() []*sidecar.HarnessAgentState {
	return []*sidecar.HarnessAgentState{{Agent: "1", Name: "other"}, {Agent: "2", Name: "subagent", SessionElsewhere: true}, nil}
}

func TestSidecarBotRunCountsSessions(t *testing.T) {
	activity := sidecarBotRunActivityOf(&sidecar.AgentList{Agents: append(testSessionAgentEntries(), nil)}, testSessionAgentStates())
	if activity.agentCount != 3 || !activity.wait {
		t.Errorf("%d sessions, one waits %t", activity.agentCount, activity.wait)
	}
	if activity = sidecarBotRunActivityOf(&sidecar.AgentList{}, nil); activity.agentCount != 0 || activity.wait {
		t.Errorf("no agents are %d sessions", activity.agentCount)
	}
}

type testSessionCountCalls struct {
	sidecarAgentsCalls
}

func (self *testSessionCountCalls) list(ctx context.Context) (*sidecar.AgentList, error) {
	return &sidecar.AgentList{Agents: testSessionAgentEntries()}, nil
}

// The feed's strip has every agent, and its count the sessions, the same as the Bot's head.
func TestSidecarFeedCountsSessions(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		core := &sidecarAgentsFeedCoreSource{calls: &testSessionCountCalls{}, states: func(context.Context) []*sidecar.HarnessAgentState {
			return testSessionAgentStates()
		}}
		agents, err := core.agents(ownerCtx)
		if err != nil {
			t.Fatal(err)
		}
		screen := openTestAgentsFeed(t, ownerCtx, &testAgentsFeedSource{answer: agents.agents})
		screen.Start()
		if snapshot := screen.settled(); snapshot.ActiveCount != 3 || len(screen.strip.rows) != 7 {
			t.Errorf("%d sessions and %d agents are active", snapshot.ActiveCount, len(screen.strip.rows))
		}
		screen.Close()
	})
}

// A session on another device is one row, by its leading agent, which says how many agents it has and what the busiest
// of them does.
func TestSidecarHarnessRowIsASession(t *testing.T) {
	id := func(n int) sidecar.Id { return sidecar.Id{15: byte(n)} }
	agent := func(n int, parent int, status sidecar.AgentState) sidecar.HarnessManageAgent {
		row := sidecar.HarnessManageAgent{Name: fmt.Sprintf("agent-%d", n), Id: id(n), Model: "m", Run: id(100 + n), Status: status}
		if parent != 0 {
			parentId := id(parent)
			row.Parent = &parentId
		}
		return row
	}
	agents, err := json.Marshal([]sidecar.HarnessManageAgent{
		// the helpers come before the agent that leads
		agent(1, 2, sidecar.AgentStateWaiting), agent(2, 3, sidecar.AgentStateWorking), agent(3, 0, sidecar.AgentStateIdle),
		agent(4, 0, sidecar.AgentStateIdle),
		// the leading one closed: the first that is left stands for the session
		agent(5, 9, sidecar.AgentStateIdle), agent(6, 9, sidecar.AgentStateBlocked),
	})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := sidecarHarnessesAnswerOf(fmt.Sprintf(`{"harnesses":[{"id":"device:%s","name":"desk","kind":"device","state":"reachable","reach":"allowed","agents":%s}],"not_built":[]}`,
		testHarnessesDesktop, agents))
	if err != nil || len(answer.rows) != 1 {
		t.Fatalf("%+v, %v", answer, err)
	}
	if status := answer.rows[0].Status; status != SidecarHarnessWorking {
		t.Errorf("the harness is %s", status)
	}
	shown := []string{}
	for _, row := range answer.rows[0].Agents.getAll() {
		shown = append(shown, fmt.Sprintf("%s %s %d", row.Name, row.Status, row.AgentCount))
	}
	if text := fmt.Sprint(shown); text != "[agent-3 waiting 3 agent-4 idle 1 agent-5 blocked 2]" {
		t.Errorf("the sessions are %s", text)
	}
	if open := sidecarSessionsElsewhereOf(answer); len(open) != 3 || open[0].agentId != id(3).String() || open[0].runId != id(103).String() {
		t.Errorf("the sessions that can be joined: %+v", open)
	}
}

// Agents of other devices that name each other in a circle end the walk too.
func TestSidecarSessionLeadsEnd(t *testing.T) {
	leads := sidecar.HarnessSessionLeads([][2]string{{"a", "b"}, {"b", "a"}, {"c", "c"}, {"d", "c"}}, func(agent *[2]string) (string, string) {
		return agent[0], agent[1]
	})
	if len(leads) != 4 || leads[2] != "c" || leads[3] != "c" {
		t.Errorf("led by %q", leads)
	}
}

// A helper's run has no row in the list of sessions. A search finds what it said, and its own card opens it.
func TestSidecarSessionsLeaveHelpersOut(t *testing.T) {
	helper := func(run *sidecarSessionRun) { run.helper = true }
	runs := []sidecarSessionRun{
		testSessionRun("lead", 3), testSessionRun("help", 4, helper),
		// the person went on with this one, so it is a session now
		testSessionRun("on", 6, testSessionContinues("was")), testSessionRun("was", 5, helper),
	}
	scope := testSessionsScope(sidecarSessionAgent{agentId: "a1", runId: "new", helper: true}, sidecarSessionAgent{agentId: "a3", runId: "fresh"})
	sessions := testSessions(scope, runs...)
	if keys := testSessionKeys(sessions); keys != "fresh on lead" {
		t.Errorf("the sessions are %q", keys)
	}
	if keys := testSessionKeys(sessions.matching([]sidecarSessionMatch{{run: testSessionRun("help", 4)}, {run: testSessionRun("was", 5)}}, "")); keys != "on help" {
		t.Errorf("found are %q", keys)
	}
	on := newSidecarSessions(scope, newSidecarSessionRuns(runs).on(testSessionsElsewhere), testSessionsElsewhere)
	if keys := testSessionKeys(on); keys != "on lead" {
		t.Errorf("on the other device are %q", keys)
	}

	for _, test := range []struct {
		runId   string
		agentId string
		plans   string
	}{{runId: "help", plans: "help"}, {runId: "new", agentId: "a1"}} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSessionsSource(runs...)
			source.answer.agents = scope.agents[:1]
			source.planned = testSessionPlan()
			screen := openTestSessions(t, ownerCtx, source)
			defer screen.Close()
			screen.Start()
			screen.settled()
			screen.OpenRun(test.runId, "from a card")
			snapshot := screen.settled()
			planned := ""
			if switching := snapshot.Switching; switching != nil {
				planned = switching.Key + switching.ErrorId
			}
			if snapshot.OpenAgentId != test.agentId || planned != test.plans {
				t.Errorf("%s opens %q and plans %q", test.runId, snapshot.OpenAgentId, planned)
			}
		})
	}
}
