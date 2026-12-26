//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_agents_feed_source_page.go -- the member's agents from the core of ur.io's page Worker.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// See sidecarAgentsCalls.
type sidecarPageAgentsCalls struct {
	owner *Sidecar
}

func newSidecarAgentsCalls(owner *Sidecar) sidecarAgentsCalls {
	return &sidecarPageAgentsCalls{owner: owner}
}

func (self *sidecarPageAgentsCalls) client() (*sidecar.AgentsClient, error) {
	if core, _ := self.owner.viewBackends(); core != nil {
		return core.AgentsClient()
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// See sidecarAgentsCalls.
func (self *sidecarPageAgentsCalls) list(ctx context.Context) (*sidecar.AgentList, error) {
	client, err := self.client()
	if err != nil {
		return nil, err
	}
	return client.List(ctx, &sidecar.AgentListArgs{})
}

// See sidecarAgentsCalls.
func (self *sidecarPageAgentsCalls) graph(ctx context.Context, agent string, retired bool) (*sidecar.AgentsGraph, error) {
	client, err := self.client()
	if err != nil {
		return nil, err
	}
	return client.Graph(ctx, &sidecar.AgentsGraphArgs{Agent: agent, Retired: retired})
}

// See sidecarAgentsCalls.
func (self *sidecarPageAgentsCalls) inbox(ctx context.Context, threadId string) (*sidecar.AgentPersonInbox, error) {
	client, err := self.client()
	if err != nil {
		return nil, err
	}
	return client.PersonInbox(ctx, &sidecar.AgentPersonInboxArgs{Thread: threadId})
}

// See sidecarAgentsCalls.
func (self *sidecarPageAgentsCalls) watch(ctx context.Context, heard func(message *sidecar.AgentThreadMessage), changed func()) (Sub, error) {
	client, err := self.client()
	if err != nil {
		return nil, err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	watch, err := client.WatchPerson(watchCtx, &sidecar.AgentPersonWatchArgs{
		Lifetime: watchCtx,
		Deliver: func(message *sidecar.AgentThreadMessage, notification *sidecar.AgentNotification) error {
			// one that nobody took stays unread
			if err := watchCtx.Err(); err != nil {
				return err
			}
			heard(message)
			return nil
		},
		Changed: func() {
			if watchCtx.Err() == nil {
				changed()
			}
		},
	})
	if err != nil {
		cancel()
		return nil, err
	}
	return newSub(func() {
		cancel()
		watch.Close()
	}), nil
}

// See sidecarAgentsCalls.
func (self *sidecarPageAgentsCalls) send(ctx context.Context, toName string, body string) error {
	client, err := self.client()
	if err != nil {
		return err
	}
	_, err = client.SendAsPerson(ctx, &sidecar.AgentPersonSendArgs{To: toName, Body: body, Broadcast: toName == ""})
	return err
}

// See sidecarAgentsCalls.
func (self *sidecarPageAgentsCalls) end(ctx context.Context, name string) (*sidecar.AgentEnd, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return core.EndAgent(ctx, name)
}
