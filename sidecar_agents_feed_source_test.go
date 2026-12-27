//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func TestSidecarFeedAgentsOfRefusesWhatItCannotPlace(t *testing.T) {
	now := time.UnixMilli(100_000)
	agents, err := sidecarFeedAgentsOf([]*sidecar.AgentListEntry{
		{Name: "me", Person: true}, {Name: "gone", Retired: "2026-12-22T00:00:00Z"},
		{Name: "fix", Host: "build1\nx", State: "working", Updated: "1970-01-01T00:01:00Z", Activity: "a\u202eb", Task: "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", Summary: "one\ntwo", SummaryAge: 40, Parent: "lead", Trusted: true},
		{Name: "odd", State: "dancing"},
		{Name: "halted", State: "idle", Stopped: true},
	}, 3, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents.agents) != 3 || agents.personName != "me" || agents.unlistedCount != 3 {
		t.Fatalf("the agents: %+v", agents)
	}
	fix := agents.agents[0]
	if fix.hostName != "build1 x" || fix.activity != `a\u{202E}b` || fix.task != "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645" || fix.summary != "one\ntwo" || fix.updatedMillis != 60_000 || fix.summaryAtMillis != 60_000 || !fix.trusted {
		t.Errorf("one of them: %+v", fix)
	}
	if agents.agents[1].state != SidecarAgentStateUnknown {
		t.Errorf("a state this build does not know is %q", agents.agents[1].state)
	}
	// one that was stopped is shown as such, since a message starts no turn of it
	if halted := sidecarFeedAgentOf(&agents.agents[2]); !halted.Stopped || halted.State != SidecarAgentStateIdle || sidecarFeedAgentOf(&fix).Stopped {
		t.Errorf("a stopped agent: %+v", halted)
	}
	for what, entries := range map[string][]*sidecar.AgentListEntry{
		"no list": nil, "a blank name": {{}}, "a name twice": {{Name: "a"}, {Name: "a"}}, "two persons": {{Name: "a", Person: true}, {Name: "b", Person: true}}, "nothing": {nil},
	} {
		if _, err := sidecarFeedAgentsOf(entries, 0, now); err == nil {
			t.Errorf("%s is an answer", what)
		}
	}
	if _, err := sidecarFeedAgentsOf([]*sidecar.AgentListEntry{}, -1, now); err == nil {
		t.Error("a negative count is an answer")
	}
}

// End agent is offered on the agents that the core says work here, and never on the person's own or on one that ended, whatever
// the list says of them.
func TestSidecarFeedAgentsOfferTheEndOfThisDevicesAlone(t *testing.T) {
	entries := []*sidecar.AgentListEntry{
		{Name: "me", Person: true, Here: true}, {Name: "gone", Retired: "2026-12-22T00:00:00Z", Here: true}, {Name: "fix", Here: true}, {Name: "docs", Host: "build1"},
	}
	agents, err := sidecarFeedAgentsOf(entries, 0, time.UnixMilli(0))
	if err != nil {
		t.Fatal(err)
	}
	offered := []string{}
	for _, agent := range agents.agents {
		if row := sidecarFeedAgentOf(&agent); row.CanEnd {
			offered = append(offered, row.Key)
		}
	}
	if len(offered) != 1 || offered[0] != "fix" {
		t.Errorf("the end of %q is offered", offered)
	}
	graph := &sidecar.AgentsGraph{}
	for _, entry := range entries {
		graph.Nodes = append(graph.Nodes, &sidecar.AgentsGraphNode{AgentListEntry: entry})
	}
	for name, here := range map[string]bool{"fix": true, "docs": false, "gone": false} {
		graph.Agent = &sidecar.AgentsGraphAgent{Name: name}
		if card, err := sidecarAgentCardOf(graph, name, time.UnixMilli(0)); err != nil || card.here != here {
			t.Errorf("%s's page: %+v, %v", name, card, err)
		}
	}
}

func TestSidecarFeedThreadsOfKeepWhoWroteWhat(t *testing.T) {
	inbox := &sidecar.AgentPersonInbox{Threads: []*sidecar.AgentPersonThread{{Thread: "t", Latest: "1970-01-01T00:00:09Z", Messages: []*sidecar.AgentInboxMessage{
		{Id: "1", Seq: 1, Kind: "message", From: "person", Trust: "person", FromVerified: true, To: "*", Subject: "pay\u200cpal", Body: "hello\u200b\n\tyou"},
		{Id: "2", Seq: 2, Kind: "ack", From: "fix", Trust: "member_run", FromVerified: true, To: "me"},
		{Id: "3", Seq: 3, Kind: "message", From: "0f", Trust: "untrusted", SenderUnread: true, To: "me", Withheld: true, Body: "never shown"},
		{Id: "4", Seq: 4, Kind: "message", From: "x", Trust: "refused", To: "me"},
		{Id: "5", Seq: 5, Kind: "message", From: "fix", Trust: "a later one", FromVerified: true, To: "me", Created: "1970-01-01T00:00:05Z"},
	}}}}
	threads, err := sidecarFeedThreadsOf(inbox)
	if err != nil || len(threads) != 1 || len(threads[0].messages) != 3 {
		t.Fatalf("the threads: %+v, %v", threads, err)
	}
	first, second, third := threads[0].messages[0], threads[0].messages[1], threads[0].messages[2]
	if first.subject != `pay\u{200C}pal` || first.body != "hello\\u{200B}\n\tyou" {
		t.Errorf("its words are %q, %q", first.subject, first.body)
	}
	if !first.person || first.fromName != "" || first.toName != "" || first.createdMillis != 9000 {
		t.Errorf("the person's: %+v", first)
	}
	if second.body != "" || !second.withheld || second.verified || second.trust != SidecarAgentTrustUntrusted {
		t.Errorf("a withheld one: %+v", second)
	}
	if first.senderUnread || !second.senderUnread || strings.Join(threads[0].refusedIds, " ") != "4" {
		t.Errorf("whose sender is known: %+v", threads[0])
	}
	if third.trust != SidecarAgentTrustUntrusted || third.createdMillis != 5000 {
		t.Errorf("one of a trust this build does not know: %+v", third)
	}
	if _, err := sidecarFeedThreadsOf(&sidecar.AgentPersonInbox{}); err == nil {
		t.Error("no list is an answer")
	}
}

func TestSidecarFeedListenerReadsWhatTheCoreTells(t *testing.T) {
	heard := []sidecarFeedMessage{}
	listener := &sidecarFeedListener{heard: func(message *sidecar.AgentThreadMessage) {
		if shown, ok := sidecarFeedHeardMessageOf(message); ok {
			heard = append(heard, shown)
		}
	}, changed: func() {}}
	tell := func(message *sidecar.AgentThreadMessage) {
		encoded, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		listener.OnThreadMessage(string(encoded))
	}
	tell(&sidecar.AgentThreadMessage{ThreadHex: "t", IdHex: "1", Seq: 4, Kind: "message", Body: "hi", SenderName: "fix", Trust: "member_run", ToName: "me", Created: time.UnixMilli(7000)})
	tell(&sidecar.AgentThreadMessage{ThreadHex: "t", IdHex: "2", Kind: "message", Trust: "untrusted", ToAll: true})
	tell(&sidecar.AgentThreadMessage{ThreadHex: "t", IdHex: "3", Kind: "ack", SenderName: "fix", Trust: "member_run"})
	listener.OnThreadMessage("not a message")
	if len(heard) != 2 {
		t.Fatalf("%d are heard", len(heard))
	}
	if first := heard[0]; first.fromName != "fix" || !first.verified || first.toName != "me" || first.createdMillis != 7000 || first.sequence != 4 {
		t.Errorf("an agent's: %+v", first)
	}
	if second := heard[1]; second.verified || second.toName != "" {
		t.Errorf("one whose sender did not hold: %+v", second)
	}
}

func TestSidecarAgentCardOfIsTheOneNamed(t *testing.T) {
	node := func(entry sidecar.AgentListEntry) *sidecar.AgentsGraphNode {
		return &sidecar.AgentsGraphNode{AgentListEntry: &entry}
	}
	graph := &sidecar.AgentsGraph{
		Nodes: []*sidecar.AgentsGraphNode{
			node(sidecar.AgentListEntry{Name: "me", Person: true}), node(sidecar.AgentListEntry{Name: "fix", Parent: "me", State: "idle"}),
			node(sidecar.AgentListEntry{Name: "docs", Parent: "fix"}),
		},
		Edges: []*sidecar.AgentsGraphEdge{
			{Kind: "launch", From: "fix", To: "docs"},
			{Kind: "conversation", From: "docs", To: "fix", Thread: "t", Latest: "1970-01-01T00:00:05Z"},
			{Kind: "conversation", From: "fix", To: "me", Thread: "t", Latest: "1970-01-01T00:00:03Z"},
		},
		Agent: &sidecar.AgentsGraphAgent{
			Name:      "fix",
			Summaries: []*sidecar.AgentsGraphSummary{{Time: "1970-01-01T00:00:01Z", Text: "never shown", Withheld: true}},
			Threads:   []*sidecar.AgentsGraphThread{{Thread: "t", Messages: 4, Closed: true}},
		},
	}
	card, err := sidecarAgentCardOf(graph, "fix", time.UnixMilli(0))
	if err != nil {
		t.Fatal(err)
	}
	if card.facts.ParentName != "" || card.facts.State != SidecarAgentStateIdle || len(card.children) != 1 || card.children[0].name != "docs" {
		t.Errorf("the card: %+v", card)
	}
	if len(card.summaries) != 1 || card.summaries[0].Text != "" || card.summaries[0].AtMillis != 1000 {
		t.Errorf("its summary: %+v", card.summaries)
	}
	if thread := card.threads[0]; thread.lastMillis != 5000 || !thread.person || len(thread.names) != 1 || thread.names[0] != "docs" || !thread.closed {
		t.Errorf("its thread: %+v", thread)
	}
	if card, err := sidecarAgentCardOf(graph, "nobody", time.UnixMilli(0)); card != nil || err != nil {
		t.Errorf("one that is not there: %+v, %v", card, err)
	}
	graph.Agent = nil
	if _, err := sidecarAgentCardOf(graph, "fix", time.UnixMilli(0)); err == nil {
		t.Error("a graph without the agent's own view is an answer")
	}
}
