//go:build !ios_extension && !js

package sdk

// sidecar_agents_feed_source.go -- the member's agents, the threads the person sees and the person's messages, from the
// core or the daemon, through the surface that serves both.

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// See sidecarAgentsFeedSource.
type sidecarAgentsFeedCoreSource struct {
	owner *Sidecar
}

// The feed of the member's agents. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentsFeedViewController(api *Api) *SidecarAgentsFeedViewController {
	return newSidecarAgentsFeedViewController(self.ctx, &sidecarAgentsFeedCoreSource{owner: self}, newSidecarViewMember(self, api),
		defaultSidecarAgentsFeedSettings())
}

// The agents answered something this build cannot place, so none of it is shown.
var errSidecarAgentsAnswer = errors.New("the agents' answer cannot be read")

// The agents' surface with its calls ended by ctx. nil for a Sidecar that is closed.
func sidecarAgentsWithin(ctx context.Context, owner *Sidecar) *SidecarAgents {
	agents := owner.Agents()
	if agents == nil {
		return nil
	}
	args := *agents.args
	args.ctx = ctx
	return &SidecarAgents{args: &args, settings: agents.settings}
}

func sidecarAgentsReadError(err error) error {
	if errors.Is(err, errSidecarAgentsNoCore) || errors.Is(err, ErrSidecarComputeNotBuilt) {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	return err
}

func sidecarAgentsRead(ctx context.Context, owner *Sidecar, call func(agents *SidecarAgents) (string, error), answer any) error {
	agents := sidecarAgentsWithin(ctx, owner)
	if agents == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	answerJson, err := call(agents)
	if err != nil {
		return sidecarAgentsReadError(err)
	}
	return json.Unmarshal([]byte(answerJson), answer)
}

// See sidecarAgentsFeedSource.
func (self *sidecarAgentsFeedCoreSource) follow(ctx context.Context, began func(), heard func(message sidecarFeedMessage), changed func()) error {
	agents := self.owner.Agents()
	if agents == nil {
		return errSidecarAgentsNoCore
	}
	sub, err := agents.AddListener(&sidecarFeedListener{heard: heard, changed: changed})
	if err != nil {
		return err
	}
	defer sub.Close()
	began()
	<-ctx.Done()
	return ctx.Err()
}

type sidecarFeedListener struct {
	heard   func(message sidecarFeedMessage)
	changed func()
}

func (self *sidecarFeedListener) OnThreadMessage(messageJson string) {
	message := &sidecar.AgentThreadMessage{}
	if json.Unmarshal([]byte(messageJson), message) != nil {
		return
	}
	if shown, ok := sidecarFeedHeardMessageOf(message); ok {
		self.heard(shown)
	}
}

// The feed shows the message itself.
func (self *sidecarFeedListener) OnNotification(notificationJson string) {}

func (self *sidecarFeedListener) OnAgentsChanged() {
	self.changed()
}

// See sidecarAgentsFeedSource.
func (self *sidecarAgentsFeedCoreSource) agents(ctx context.Context) (*sidecarFeedAgents, error) {
	answer := &sidecar.AgentList{}
	if err := sidecarAgentsRead(ctx, self.owner, (*SidecarAgents).List, answer); err != nil {
		return nil, err
	}
	return sidecarFeedAgentsOf(answer.Agents, answer.More, time.Now())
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
		activity:      sidecarSessionLine(entry.Activity),
		task:          sidecarSessionLine(entry.Task),
		summary:       sidecarShownText(entry.Summary),
		startedMillis: sidecarFeedMillisOf(entry.Started),
		updatedMillis: sidecarFeedMillisOf(entry.Updated),
		retired:       entry.Retired != "",
		trusted:       entry.Trusted,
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
	answer := &sidecar.AgentsGraph{}
	if err := sidecarAgentsRead(ctx, self.owner, func(agents *SidecarAgents) (string, error) {
		return agents.Graph(`{"retired":true}`)
	}, answer); err != nil {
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
	answer := &sidecar.AgentPersonInbox{}
	if err := sidecarAgentsRead(ctx, self.owner, func(agents *SidecarAgents) (string, error) {
		return agents.Inbox("{}")
	}, answer); err != nil {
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
		subject:       sidecarSessionLine(read.Subject),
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
		message.body = sidecarShownText(read.Body)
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
		subject:       sidecarSessionLine(read.Subject),
		body:          sidecarShownText(read.Body),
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
	agents := sidecarAgentsWithin(ctx, self.owner)
	if agents == nil {
		return errSidecarAgentsNoCore
	}
	var err error
	if toName == "" {
		err = sidecarFeedRequest(&sidecarAgentsBroadcastRequest{Body: body}, agents.Broadcast)
	} else {
		err = sidecarFeedRequest(&sidecarAgentsSendRequest{To: toName, Body: body}, agents.Send)
	}
	var refusal *sidecarControlError
	if err == nil || agents.args.local != nil || errors.As(err, &refusal) || errors.Is(err, errSidecarRemoteNotSent) {
		// the core here answers what it did, as the daemon does when it refuses
		return err
	}
	return errors.Join(errSidecarFeedSendUnsure, err)
}

func sidecarFeedRequest(request any, call func(requestJson string) (string, error)) error {
	requestJson, err := json.Marshal(request)
	if err != nil {
		return err
	}
	_, err = call(string(requestJson))
	return err
}
