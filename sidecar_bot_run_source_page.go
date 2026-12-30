//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_bot_run_source_page.go -- the harness in the core of ur.io's page Worker, for the run's controller. The Worker
// opens it with the network and holds it in the foreground, so neither is done here. An agent of a page works in the
// page's own workspace and has no window but the page.

import (
	"context"
	"strings"

	"github.com/urnetwork/sidecar"
)

// See sidecarBotRunSource.
type sidecarBotRunPageSource struct {
	owner *Sidecar
}

// See the native build's. A page has no directory of its own to name, and is no phone's app.
func (self *Sidecar) OpenBotRunViewController(api *Api) *SidecarBotRunViewController {
	return newSidecarBotRunViewController(self.ctx, &sidecarBotRunPageSource{owner: self}, newSidecarViewMember(self, api), defaultSidecarBotRunSettings())
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) open(ctx context.Context) error {
	_, err := sidecarPageHarnessOf(self.owner)
	return err
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) setForeground(foreground bool) {}

// See sidecarBotRunSource. The models and the network's agents tell nothing here, so they are read again as the page's own
// agents begin and settle.
func (self *sidecarBotRunPageSource) follow(ctx context.Context, watch *sidecarBotRunWatch) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return
	}
	events := listenSidecarPageEvents(page.harness, func(event *sidecar.HarnessEvent) {
		switch event.Type {
		case sidecar.HarnessEventAgentStart, sidecar.HarnessEventAgentEnd:
			watch.agents()
			watch.activity()
		case sidecar.HarnessEventMessageEnd, sidecar.HarnessEventCompactionEnd:
			watch.agents()
		case sidecar.HarnessEventAgentSettled:
			watch.agents()
			watch.activity()
			watch.balance()
		case sidecar.HarnessEventFirstPass:
			runId, withheld := "", false
			if event.Decode("run", &runId) && !(event.Decode("withheld", &withheld) && withheld) {
				watch.firstPass(event.Agent, runId)
			}
		}
	}, watch.agents)
	<-ctx.Done()
	events.close()
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) agents(ctx context.Context) ([]*sidecarBotRunAgent, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, err
	}
	return sidecarBotRunAgentsOf(page.harness.AgentStates(ctx)), nil
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) models(ctx context.Context) (*sidecarBotRunModels, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, err
	}
	settings, err := page.core.InferModelsSettings(ctx)
	if err != nil {
		return nil, err
	}
	// a browser holds no model's files
	listing, err := page.core.InferModels(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	return sidecarBotRunModelsOf(settings, listing), nil
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) activity(ctx context.Context) (*sidecarBotRunActivity, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, err
	}
	agents, err := page.core.AgentsClient()
	if err != nil {
		return nil, err
	}
	list, err := agents.List(ctx, &sidecar.AgentListArgs{})
	if err != nil {
		return nil, err
	}
	return sidecarBotRunActivityOf(list, sidecarOpenAgentStates(ctx, self.owner)), nil
}

// The agents that are open in the page's harness, none where it isn't open.
func sidecarOpenAgentStates(ctx context.Context, owner *Sidecar) []*sidecar.HarnessAgentState {
	page, err := sidecarPageHarnessOf(owner)
	if err != nil {
		return nil
	}
	return page.harness.AgentStates(ctx)
}

// See sidecarBotRunSource. The Worker's core reads no balance yet.
func (self *sidecarBotRunPageSource) balance(ctx context.Context) (int64, error) {
	return 0, &sidecarReadError{state: SidecarReadUnavailable}
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) firstPass(ctx context.Context, agentId string, runId string) (bool, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return false, err
	}
	agent, err := page.agent(agentId)
	if err != nil {
		return false, err
	}
	card, err := page.harness.RunCardAction(ctx, agent, &sidecar.HarnessDeadlineParams{Agent: agentId, Card: true})
	if err != nil {
		return false, err
	}
	return sidecarBotFirstPassReady(card, runId), nil
}

// See sidecarBotRunSource. A run that began goes on when the read of the screen ends, so it has the page's ctx.
func (self *sidecarBotRunPageSource) start(ctx context.Context, spec *sidecarBotRunSpec, text string) (string, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return "", err
	}
	agent, err := page.harness.NewAgent(page.ctx, &sidecar.HarnessAgentSpec{
		Task:          spec.task,
		FirstWords:    sidecarBotFirstWords(text),
		SingleAttempt: spec.singleAttempt,
		Fallback:      strings.TrimSpace(spec.fallback),
		Model:         spec.model,
		Profile:       sidecar.HarnessProfileLocal,
	})
	if err != nil {
		return "", err
	}
	return agent.Id().String(), agent.PromptAs(page.ctx, sidecar.HarnessPersonOrigin(), text, nil)
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) send(ctx context.Context, agentId string, mode string, text string) error {
	page, agent, err := self.pageAgent(agentId)
	if err != nil {
		return err
	}
	origin := sidecar.HarnessPersonOrigin()
	switch mode {
	case SidecarBotSendSteer:
		return agent.SteerAs(page.ctx, origin, text)
	case SidecarBotSendQueue:
		return agent.FollowUpAs(page.ctx, origin, text)
	}
	return agent.PromptAs(page.ctx, origin, text, nil)
}

func (self *sidecarBotRunPageSource) pageAgent(agentId string) (*sidecarPageHarness, sidecar.HarnessAgent, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, nil, err
	}
	agent, err := page.agent(agentId)
	return page, agent, err
}

// See sidecarBotRunSource. The run's own end says whether it stopped.
func (self *sidecarBotRunPageSource) stop(ctx context.Context, agentId string) error {
	_, agent, err := self.pageAgent(agentId)
	if err != nil {
		return err
	}
	agent.AbortAs(sidecar.HarnessPersonOrigin())
	return nil
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) switchCost(ctx context.Context, agentId string, model string) (*sidecarBotRunSwitch, error) {
	_, agent, err := self.pageAgent(agentId)
	if err != nil {
		return nil, err
	}
	cost, err := agent.ModelSwitchCost(ctx, model)
	if err != nil {
		return nil, err
	}
	return sidecarBotSwitchOf(cost)
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) setModel(ctx context.Context, agentId string, model string) error {
	_, agent, err := self.pageAgent(agentId)
	if err != nil {
		return err
	}
	return agent.SetModel(model)
}

// See sidecarBotRunSource.
func (self *sidecarBotRunPageSource) compact(ctx context.Context, agentId string, focus string) error {
	page, agent, err := self.pageAgent(agentId)
	if err != nil {
		return err
	}
	return agent.Compact(page.ctx, focus)
}
