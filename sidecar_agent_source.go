//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_source.go -- one agent's card, threads and runs, from the core's answers.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// See sidecarAgentSource.
type sidecarAgentCoreSource struct {
	sidecarAgentSkillLibrarySource
	calls sidecarAgentsCalls
	// the runs of the agent of a name, and the agents that are open in the harness here
	history func(ctx context.Context, name string) (*sidecar.SessionSizes, []*sidecar.HarnessAgentState, error)
}

// The page of the member's agent of a name. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentViewController(api *Api, name string) *SidecarAgentViewController {
	return newSidecarAgentViewController(self.ctx, &sidecarAgentCoreSource{
		sidecarAgentSkillLibrarySource: newSidecarSkillLibrarySource(self, api), calls: newSidecarAgentsCalls(self), history: sidecarAgentHistoryOf(self),
	},
		newSidecarViewMember(self, api), name, defaultSidecarAgentSettings())
}

// See sidecarAgentSource.
func (self *sidecarAgentCoreSource) follow(ctx context.Context, began func(), changed func(), heard func(threadId string)) error {
	feed := &sidecarAgentsFeedCoreSource{calls: self.calls}
	return feed.follow(ctx, began, func(message sidecarFeedMessage) { heard(message.threadId) }, changed)
}

// See sidecarAgentSource.
func (self *sidecarAgentCoreSource) card(ctx context.Context, name string) (*sidecarAgentCard, error) {
	// the retired ones too, so that a retired agent's page and those it started still show
	graph, err := self.calls.graph(ctx, name, true)
	if errors.Is(err, sidecar.ErrAgentCardAbsent) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sidecarAgentCardOf(graph, name, time.Now())
}

// The kind of an edge between two agents that wrote to each other.
const sidecarAgentEdgeConversation = "conversation"

func sidecarAgentCardOf(graph *sidecar.AgentsGraph, name string, now time.Time) (*sidecarAgentCard, error) {
	if graph.Nodes == nil {
		return nil, errSidecarAgentsAnswer
	}
	card := &sidecarAgentCard{}
	personName := string(sidecar.AgentNameMe)
	found := false
	for _, node := range graph.Nodes {
		if node == nil || node.AgentListEntry == nil || node.Name == "" {
			return nil, errSidecarAgentsAnswer
		}
		if node.Person {
			personName = node.Name
			continue
		}
		agent := sidecarFeedAgentEntryOf(node.AgentListEntry, now)
		if node.Parent == name {
			card.children = append(card.children, agent)
		}
		if node.Name != name {
			continue
		}
		if found {
			return nil, errSidecarAgentsAnswer
		}
		found = true
		card.here = agent.here
		card.facts = SidecarAgentFacts{
			Name:            agent.name,
			HostName:        agent.hostName,
			Harness:         agent.harness,
			Model:           agent.model,
			ModelName:       sidecarModelShownName(nil, agent.model),
			State:           agent.state,
			Activity:        agent.activity,
			Task:            agent.task,
			RunId:           agent.runId,
			ParentName:      agent.parentName,
			Retired:         agent.retired,
			Stopped:         agent.stopped,
			Trusted:         agent.trusted,
			StartedAtMillis: agent.startedMillis,
			UpdatedAtMillis: agent.updatedMillis,
		}
	}
	if !found {
		return nil, nil
	}
	if card.facts.ParentName == personName {
		card.facts.ParentName = ""
	}
	if graph.Agent == nil || graph.Agent.Name != name {
		return nil, errSidecarAgentsAnswer
	}
	for _, summary := range graph.Agent.Summaries {
		if summary == nil {
			return nil, errSidecarAgentsAnswer
		}
		shown := SidecarAgentSummary{AtMillis: sidecarFeedMillisOf(summary.Time), Trusted: summary.Trusted, Withheld: summary.Withheld}
		if !summary.Withheld {
			shown.Text = sidecarShownText(summary.Text)
		}
		card.summaries = append(card.summaries, shown)
	}
	for _, thread := range graph.Agent.Threads {
		if thread == nil || thread.Thread == "" {
			return nil, errSidecarAgentsAnswer
		}
		shown := sidecarAgentThread{id: thread.Thread, messageCount: int64(max(0, thread.Messages)), closed: thread.Closed}
		for _, edge := range graph.Edges {
			if edge == nil || edge.Kind != sidecarAgentEdgeConversation || edge.Thread != thread.Thread {
				continue
			}
			shown.lastMillis = max(shown.lastMillis, sidecarFeedMillisOf(edge.Latest))
			for _, other := range []string{edge.From, edge.To} {
				other = sidecarSessionLine(other)
				switch {
				case other == personName:
					shown.person = true
				case other != name && other != "" && other != sidecarFeedMessageToAll && !slices.Contains(shown.names, other):
					shown.names = append(shown.names, other)
				}
			}
		}
		card.threads = append(card.threads, shown)
	}
	return card, nil
}

// See sidecarAgentSource.
func (self *sidecarAgentCoreSource) end(ctx context.Context, name string) (*sidecar.AgentEnd, error) {
	return self.calls.end(ctx, name)
}

// See sidecarAgentSource.
func (self *sidecarAgentCoreSource) runs(ctx context.Context, name string) (*sidecarAgentRuns, error) {
	sizes, states, err := self.history(ctx, name)
	if err != nil {
		return nil, sidecarSessionErrorOf(err)
	}
	if sizes == nil {
		return nil, errSidecarAgentsAnswer
	}
	runs := &sidecarAgentRuns{}
	openId := ""
	for _, size := range sizes.Runs {
		if size == nil || size.RunId == (sidecar.Id{}) {
			continue
		}
		run := SidecarAgentRun{
			Key:         size.RunId.String(),
			Model:       sidecarSessionLine(size.Model),
			ModelName:   sidecarModelShownName(nil, sidecarSessionLine(size.Model)),
			FirstMillis: size.FirstMillis,
			LastMillis:  size.LastMillis,
			EntryCount:  int64(max(0, size.NodeCount)),
			Open:        size.Open,
		}
		if run.Open {
			openId = cmp.Or(openId, run.Key)
		}
		runs.runs = append(runs.runs, run)
	}
	for _, state := range states {
		if openId != "" && state.Run == openId {
			runs.strength = sidecarSessionLine(string(state.Strength))
			runs.openAgentId = state.Agent
		}
	}
	return runs, nil
}

// See sidecarAgentSource.
func (self *sidecarAgentCoreSource) thread(ctx context.Context, threadId string) (*sidecarFeedThread, error) {
	inbox, err := self.calls.inbox(ctx, threadId)
	if err != nil {
		return nil, err
	}
	threads, err := sidecarFeedThreadsOf(inbox)
	if err != nil {
		return nil, err
	}
	for i := range threads {
		if threads[i].id == threadId {
			return &threads[i], nil
		}
	}
	return nil, nil
}
