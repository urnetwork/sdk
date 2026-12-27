//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunActor: an agent of this browser's own.
func (self *sidecarBotRunPageSource) runAct(ctx context.Context, agentId string, act string, ofId string) (*sidecar.HarnessRunActReply, error) {
	page, agent, err := self.pageAgent(agentId)
	if err != nil {
		return nil, err
	}
	if act == SidecarRunActStopJob {
		return page.harness.StopJob(agent.Id(), ofId)
	}
	return page.harness.TakeBackMessage(agent.Id(), ofId)
}
