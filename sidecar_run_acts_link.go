//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_run_acts_link.go -- the acts of sidecar_run_acts.go for a session on another device of the person's or in their enclave.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Does act over the view that has the agent. known is false for an agent that never was one of another harness, as with tell.
func (self *sidecarHarnessCaller) runAct(agentId string, act string, ofId string) (known bool, reply *sidecar.HarnessRunActReply, err error) {
	view, known := self.views.viewOf(agentId)
	if !known {
		return false, nil, nil
	}
	if view == nil || view.life.Err() != nil || view.joined {
		return true, nil, errSidecarHarnessAgent
	}
	call := &sidecar.HarnessRunActCall{Act: sidecar.HarnessRunActTakeBack, Agent: agentId, Id: ofId}
	if act == SidecarRunActStopJob {
		call.Act = sidecar.HarnessRunActStopJob
	}
	answer, err := self.call(view.life, view, sidecar.HarnessRemoteRunAct, call)
	if err != nil {
		return true, nil, err
	}
	if answer.RunAct == nil {
		return true, nil, sidecar.ErrHarnessRunActOutdated
	}
	return true, answer.RunAct, nil
}

// See sidecarRunActor: by the thread's own link, and by no other view of the agent.
func (self *sidecarLinkThreadSource) runAct(ctx context.Context, agentId string, act string, ofId string) (*sidecar.HarnessRunActReply, error) {
	link := self.openLink()
	if link == nil {
		return nil, errSidecarThreadLinkLost
	}
	known, reply, err := link.caller.runAct(link.agentId, act, ofId)
	if !known {
		return nil, errSidecarHarnessAgent
	}
	return reply, err
}
