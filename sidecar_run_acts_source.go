//go:build !ios_extension && !js

package sdk

// sidecar_run_acts_source.go -- the acts of sidecar_run_acts.go by a SidecarHarness: over the link of a session elsewhere, by this
// computer's daemon, or in this process.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunActor.
func (self *sidecarBotRunHarnessSource) runAct(ctx context.Context, agentId string, act string, ofId string) (*sidecar.HarnessRunActReply, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	return harness.runAct(ctx, agentId, act, ofId)
}

func (self *SidecarHarness) runAct(ctx context.Context, agentId string, act string, ofId string) (*sidecar.HarnessRunActReply, error) {
	if known, reply, err := self.runActManaged(agentId, act, ofId); known {
		return reply, err
	}
	if self.harness == nil {
		method := sidecar.HarnessDaemonMethodTakeBack
		if act == SidecarRunActStopJob {
			method = sidecar.HarnessDaemonMethodJobStop
		}
		reply := &sidecar.HarnessRunActReply{}
		params := &sidecar.HarnessRunActParams{Network: self.network(), Agent: agentId, Id: ofId}
		if err := self.remote().call(ctx, method, params, true, reply); err != nil {
			return nil, err
		}
		return reply, nil
	}
	agent, err := self.agent(agentId)
	if err != nil {
		return nil, err
	}
	if act == SidecarRunActStopJob {
		return self.harness.StopJob(agent.Id(), ofId)
	}
	return self.harness.TakeBackMessage(agent.Id(), ofId)
}
