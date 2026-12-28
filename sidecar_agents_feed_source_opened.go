//go:build !ios_extension && !js

package sdk

// sidecar_agents_feed_source_opened.go -- the member's agents from the core here or from the daemon, through the surface
// that serves both.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarAgentsCalls.
type sidecarOpenedAgentsCalls struct {
	owner *Sidecar
}

func newSidecarAgentsCalls(owner *Sidecar) sidecarAgentsCalls {
	return &sidecarOpenedAgentsCalls{owner: owner}
}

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

// See sidecarAgentsCalls.
func (self *sidecarOpenedAgentsCalls) list(ctx context.Context) (*sidecar.AgentList, error) {
	answer := &sidecar.AgentList{}
	if err := sidecarAgentsRead(ctx, self.owner, (*SidecarAgents).List, answer); err != nil {
		return nil, err
	}
	return answer, nil
}

// See sidecarAgentsCalls.
func (self *sidecarOpenedAgentsCalls) graph(ctx context.Context, agent string, retired bool) (*sidecar.AgentsGraph, error) {
	requestJson, err := json.Marshal(&sidecarAgentsGraphRequest{Agent: agent, Retired: retired})
	if err != nil {
		return nil, err
	}
	answer := &sidecar.AgentsGraph{}
	if err := sidecarAgentsRead(ctx, self.owner, func(agents *SidecarAgents) (string, error) {
		return agents.Graph(string(requestJson))
	}, answer); err != nil {
		return nil, err
	}
	return answer, nil
}

// See sidecarAgentsCalls.
func (self *sidecarOpenedAgentsCalls) inbox(ctx context.Context, threadId string) (*sidecar.AgentPersonInbox, error) {
	requestJson, err := json.Marshal(&sidecarAgentsInboxRequest{Thread: threadId})
	if err != nil {
		return nil, err
	}
	answer := &sidecar.AgentPersonInbox{}
	if err := sidecarAgentsRead(ctx, self.owner, func(agents *SidecarAgents) (string, error) {
		return agents.Inbox(string(requestJson))
	}, answer); err != nil {
		return nil, err
	}
	return answer, nil
}

// See sidecarAgentsCalls. The Sidecar ends it too.
func (self *sidecarOpenedAgentsCalls) watch(ctx context.Context, heard func(message *sidecar.AgentThreadMessage), changed func()) (Sub, error) {
	agents := self.owner.Agents()
	if agents == nil {
		return nil, errSidecarAgentsNoCore
	}
	return agents.AddListener(&sidecarFeedListener{heard: heard, changed: changed})
}

type sidecarFeedListener struct {
	heard   func(message *sidecar.AgentThreadMessage)
	changed func()
}

func (self *sidecarFeedListener) OnThreadMessage(messageJson string) {
	message := &sidecar.AgentThreadMessage{}
	if json.Unmarshal([]byte(messageJson), message) == nil {
		self.heard(message)
	}
}

// The feed shows the message itself.
func (self *sidecarFeedListener) OnNotification(notificationJson string) {}

func (self *sidecarFeedListener) OnAgentsChanged() {
	self.changed()
}

// See sidecarAgentsCalls.
func (self *sidecarOpenedAgentsCalls) send(ctx context.Context, toName string, body string) error {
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

// See sidecarAgentsCalls.
func (self *sidecarOpenedAgentsCalls) end(ctx context.Context, name string) (*sidecar.AgentEnd, error) {
	agents := sidecarAgentsWithin(ctx, self.owner)
	if agents == nil {
		return nil, errSidecarAgentsNoCore
	}
	end, err := agents.end(name)
	if err == nil || agents.args.local != nil || errors.Is(err, errSidecarRemoteNotSent) || !sidecarRemoteUnanswered(err) {
		return end, err
	}
	return nil, errors.Join(errSidecarAgentEndUnsure, err)
}

func sidecarFeedRequest(request any, call func(requestJson string) (string, error)) error {
	requestJson, err := json.Marshal(request)
	if err != nil {
		return err
	}
	_, err = call(string(requestJson))
	return err
}
