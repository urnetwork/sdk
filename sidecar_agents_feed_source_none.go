//go:build !ios_extension && js && sidecar_page

package sdk

// The agents' feed where the build has no device to read it from.

import (
	"context"
)

type sidecarAgentsFeedNoSource struct{}

// See the native build's.
func (self *Sidecar) OpenAgentsFeedViewController(api *Api) *SidecarAgentsFeedViewController {
	return newSidecarAgentsFeedViewController(self.ctx, sidecarAgentsFeedNoSource{}, newSidecarViewMember(self, api),
		defaultSidecarAgentsFeedSettings())
}

var errSidecarAgentsFeedNoSource = &sidecarReadError{state: SidecarReadUnavailable}

func (self sidecarAgentsFeedNoSource) follow(ctx context.Context, began func(), heard func(message sidecarFeedMessage), changed func()) error {
	began()
	<-ctx.Done()
	return ctx.Err()
}

func (self sidecarAgentsFeedNoSource) agents(ctx context.Context) (*sidecarFeedAgents, error) {
	return nil, errSidecarAgentsFeedNoSource
}

func (self sidecarAgentsFeedNoSource) retired(ctx context.Context) ([]sidecarFeedAgent, error) {
	return nil, errSidecarAgentsFeedNoSource
}

func (self sidecarAgentsFeedNoSource) threads(ctx context.Context) ([]sidecarFeedThread, error) {
	return nil, errSidecarAgentsFeedNoSource
}

func (self sidecarAgentsFeedNoSource) send(ctx context.Context, toName string, body string) error {
	return errSidecarAgentsFeedNoSource
}
