//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agents_feed_source.go -- the member's agents, the threads the person sees and the person's messages, from the
// core's answers. sidecar_agents_feed_source_opened.go and sidecar_agents_feed_source_page.go ask for them.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// What answers for the member's agents. An error of a read says where the reads stand.
type sidecarAgentsCalls interface {
	list(ctx context.Context) (*sidecar.AgentList, error)
	// agent "" for them all
	graph(ctx context.Context, agent string, retired bool) (*sidecar.AgentsGraph, error)
	// threadId "" for all that the person sees
	inbox(ctx context.Context, threadId string) (*sidecar.AgentPersonInbox, error)
	// tells of each message and each change until ctx ends or the Sub is closed
	watch(ctx context.Context, heard func(message *sidecar.AgentThreadMessage), changed func()) (Sub, error)
	// as the person: they confirmed it on the screen. toName "" for every agent
	send(ctx context.Context, toName string, body string) error
	// as the person too. sidecar.ErrAgentNotHere for an agent that isn't on this device
	end(ctx context.Context, name string) (*sidecar.AgentEnd, error)
}

// See sidecarAgentsFeedSource.
type sidecarAgentsFeedCoreSource struct {
	calls sidecarAgentsCalls
	// the agents open here, nil for none
	states func(ctx context.Context) []*sidecar.HarnessAgentState
}

// The feed of the member's agents. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentsFeedViewController(api *Api) *SidecarAgentsFeedViewController {
	source := &sidecarAgentsFeedCoreSource{calls: newSidecarAgentsCalls(self), states: func(ctx context.Context) []*sidecar.HarnessAgentState {
		return sidecarOpenAgentStates(ctx, self)
	}}
	return newSidecarAgentsFeedViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarAgentsFeedSettings())
}

// The agents answered something this build cannot place, so none of it is shown.
var errSidecarAgentsAnswer = errors.New("the agents' answer cannot be read")

// See sidecarAgentsFeedSource.
func (self *sidecarAgentsFeedCoreSource) follow(ctx context.Context, began func(), heard func(message sidecarFeedMessage), changed func()) error {
	sub, err := self.calls.watch(ctx, func(message *sidecar.AgentThreadMessage) {
		if shown, ok := sidecarFeedHeardMessageOf(message); ok {
			heard(shown)
		}
	}, changed)
	if err != nil {
		return err
	}
	defer sub.Close()
	began()
	<-ctx.Done()
	return ctx.Err()
}

// See sidecarAgentsFeedSource.
func (self *sidecarAgentsFeedCoreSource) agents(ctx context.Context) (*sidecarFeedAgents, error) {
	answer, err := self.calls.list(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := sidecarFeedAgentsOf(answer.Agents, answer.More, time.Now())
	if err != nil || self.states == nil {
		return agents, err
	}
	elsewhere := sidecarSubagentNamesOf(self.states(ctx))
	for i, session := range agents.sessions() {
		agents.agents[i].subagent = elsewhere[session]
	}
	return agents, nil
}

// The session of each of the agents, by the name of the one that leads it. The person who started that one is none of them.
func (self *sidecarFeedAgents) sessions() []string {
	return sidecar.HarnessSessionLeads(self.agents, func(agent *sidecarFeedAgent) (string, string) {
		if agent.parentName == self.personName {
			return agent.name, ""
		}
		return agent.name, agent.parentName
	})
}

// The agents a list names, the person's own name apart. One without a name, or two with the same, fails the whole of it.
func sidecarFeedAgentsOf(entries []*sidecar.AgentListEntry, unlistedCount int, now time.Time) (*sidecarFeedAgents, error) {
	if entries == nil || unlistedCount < 0 {
		return nil, errSidecarAgentsAnswer
	}
	agents := &sidecarFeedAgents{personName: string(sidecar.AgentNameMe), unlistedCount: unlistedCount}
	names := map[string]bool{}
	hasPerson := false
	for _, entry := range entries {
		if entry == nil || entry.Name == "" || names[entry.Name] || entry.Person && hasPerson {
			return nil, errSidecarAgentsAnswer
		}
		names[entry.Name] = true
		switch {
		case entry.Person:
			agents.personName, hasPerson = entry.Name, true
		case entry.Retired == "":
			agents.agents = append(agents.agents, sidecarFeedAgentEntryOf(entry, now))
		}
	}
	return agents, nil
}

func sidecarFeedAgentEntryOf(entry *sidecar.AgentListEntry, now time.Time) sidecarFeedAgent {
	agent := sidecarFeedAgent{
		name:          sidecarSessionLine(entry.Name),
		runId:         sidecarSessionLine(entry.Run),
		hostName:      sidecarSessionLine(entry.Host),
		harness:       sidecarSessionLine(entry.Harness),
		model:         sidecarSessionLine(entry.Model),
		parentName:    sidecarSessionLine(entry.Parent),
		state:         SidecarAgentStateUnknown,
		activity:      sidecarAskedLine(entry.Activity),
		task:          sidecarAskedLine(entry.Task),
		summary:       sidecarAskedText(entry.Summary),
		startedMillis: sidecarFeedMillisOf(entry.Started),
		updatedMillis: sidecarFeedMillisOf(entry.Updated),
		retired:       entry.Retired != "",
		stopped:       entry.Stopped && entry.Retired == "",
		trusted:       entry.Trusted,
		here:          entry.Here && !entry.Person && entry.Retired == "",
	}
	switch entry.State {
	case SidecarAgentStateWorking, SidecarAgentStateWaiting, SidecarAgentStateIdle, SidecarAgentStateBlocked, SidecarAgentStateOffline:
		agent.state = entry.State
	}
	if agent.summary != "" {
		agent.summaryAtMillis = now.Add(-time.Duration(max(0, entry.SummaryAge)) * time.Second).UnixMilli()
	}
	return agent
}

// The core's time as unix milliseconds, 0 for none.
func sidecarFeedMillisOf(text string) int64 {
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return 0
	}
	return at.UnixMilli()
}

// See sidecarAgentsFeedSource.
func (self *sidecarAgentsFeedCoreSource) retired(ctx context.Context) ([]sidecarFeedAgent, error) {
	answer, err := self.calls.graph(ctx, "", true)
	if err != nil {
		return nil, err
	}
	if answer.Nodes == nil {
		return nil, errSidecarAgentsAnswer
	}
	retired := []sidecarFeedAgent{}
	for _, node := range answer.Nodes {
		if node == nil || node.AgentListEntry == nil || node.Name == "" {
			return nil, errSidecarAgentsAnswer
		}
		if node.Retired != "" && !node.Person {
			retired = append(retired, sidecarFeedAgentEntryOf(node.AgentListEntry, time.Now()))
		}
	}
	return retired, nil
}

// See sidecarAgentsFeedSource.
func (self *sidecarAgentsFeedCoreSource) threads(ctx context.Context) ([]sidecarFeedThread, error) {
	answer, err := self.calls.inbox(ctx, "")
	if err != nil {
		return nil, err
	}
	return sidecarFeedThreadsOf(answer)
}

func sidecarFeedThreadsOf(inbox *sidecar.AgentPersonInbox) ([]sidecarFeedThread, error) {
	if inbox.Threads == nil {
		return nil, errSidecarAgentsAnswer
	}
	threads := make([]sidecarFeedThread, 0, len(inbox.Threads))
	for _, read := range inbox.Threads {
		if read == nil || read.Thread == "" {
			return nil, errSidecarAgentsAnswer
		}
		thread := sidecarFeedThread{id: read.Thread, closed: read.Closed}
		for _, message := range read.Messages {
			if shown, ok := sidecarFeedInboxMessageOf(read, message); ok {
				thread.messages = append(thread.messages, shown)
			} else if message != nil && string(message.Trust) == string(sidecar.AgentMessageTrustRefused) {
				thread.refusedIds = append(thread.refusedIds, message.Id)
			}
		}
		threads = append(threads, thread)
	}
	return threads, nil
}

// The kind of a message that says another arrived, which is not shown.
const sidecarFeedMessageAck = "ack"

// Every agent, as the core names it in a message's to.
const sidecarFeedMessageToAll = "*"

// The person, as the core names them in a message's from.
const sidecarFeedMessageFromPerson = "person"

func sidecarFeedInboxMessageOf(thread *sidecar.AgentPersonThread, read *sidecar.AgentInboxMessage) (sidecarFeedMessage, bool) {
	if read == nil {
		return sidecarFeedMessage{}, false
	}
	message := sidecarFeedMessage{
		threadId:      thread.Thread,
		id:            read.Id,
		sequence:      int64(read.Seq),
		kind:          string(read.Kind),
		person:        read.From == sidecarFeedMessageFromPerson,
		trust:         string(read.Trust),
		verified:      read.FromVerified,
		senderUnread:  read.SenderUnread,
		subject:       sidecarAskedLine(read.Subject),
		withheld:      read.Withheld,
		createdMillis: sidecarFeedMillisOf(read.Created),
	}
	if !message.person {
		message.fromName = sidecarSessionLine(read.From)
	}
	if read.To != sidecarFeedMessageToAll {
		message.toName = sidecarSessionLine(read.To)
	}
	if !read.Withheld {
		message.body = sidecarMessageText(read.Body)
	}
	if message.createdMillis == 0 {
		message.createdMillis = sidecarFeedMillisOf(thread.Latest)
	}
	return message, message.known()
}

func sidecarFeedHeardMessageOf(read *sidecar.AgentThreadMessage) (sidecarFeedMessage, bool) {
	message := sidecarFeedMessage{
		threadId:      read.ThreadHex,
		id:            read.IdHex,
		sequence:      int64(read.Seq),
		kind:          string(read.Kind),
		fromName:      sidecarSessionLine(string(read.SenderName)),
		person:        read.SenderPerson,
		trust:         string(read.Trust),
		senderUnread:  read.SenderUnread,
		subject:       sidecarAskedLine(read.Subject),
		body:          sidecarMessageText(read.Body),
		createdMillis: read.Created.UnixMilli(),
	}
	if message.person {
		message.fromName = ""
	}
	if !read.ToAll {
		message.toName = sidecarSessionLine(string(read.ToName))
	}
	// a sender that did not hold has no name here
	message.verified = message.person || message.fromName != ""
	return message, message.known()
}

// Whether the message is one the feed shows. A trust this build does not know is read as the least.
func (self *sidecarFeedMessage) known() bool {
	switch self.trust {
	case SidecarAgentTrustPerson, SidecarAgentTrustMember, SidecarAgentTrustSupport:
	case string(sidecar.AgentMessageTrustRefused):
		return false
	default:
		self.trust = SidecarAgentTrustUntrusted
	}
	return self.threadId != "" && self.id != "" && self.kind != sidecarFeedMessageAck
}

// See sidecarAgentsFeedSource.
func (self *sidecarAgentsFeedCoreSource) send(ctx context.Context, toName string, body string) error {
	return self.calls.send(ctx, toName, body)
}
