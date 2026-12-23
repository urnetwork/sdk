//go:build !ios_extension && js && sidecar_page

package sdk

// An agent's page where the build has no device to read it from.

import (
	"context"
)

type sidecarAgentNoSource struct{}

// See the native build's.
func (self *Sidecar) OpenAgentViewController(api *Api, name string) *SidecarAgentViewController {
	return newSidecarAgentViewController(self.ctx, sidecarAgentNoSource{}, newSidecarViewMember(self, api), name, defaultSidecarAgentSettings())
}

func (self sidecarAgentNoSource) follow(ctx context.Context, began func(), changed func(), heard func(threadId string)) error {
	began()
	<-ctx.Done()
	return ctx.Err()
}

func (self sidecarAgentNoSource) card(ctx context.Context, name string) (*sidecarAgentCard, error) {
	return nil, errSidecarAgentsFeedNoSource
}

func (self sidecarAgentNoSource) runs(ctx context.Context, name string) (*sidecarAgentRuns, error) {
	return nil, errSidecarAgentsFeedNoSource
}

func (self sidecarAgentNoSource) thread(ctx context.Context, threadId string) (*sidecarFeedThread, error) {
	return nil, errSidecarAgentsFeedNoSource
}
