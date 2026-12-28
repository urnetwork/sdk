//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_run_harness_page.go -- the harness in the core of ur.io's page Worker, for the run's screen.

import (
	"context"
	"sync"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunHarness.
type sidecarPageRunHarness struct {
	*sidecarPageHarness
}

func sidecarRunHarnessOf(owner *Sidecar) (sidecarRunHarness, error) {
	page, err := sidecarPageHarnessOf(owner)
	if err != nil {
		return nil, err
	}
	return &sidecarPageRunHarness{sidecarPageHarness: page}, nil
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) runIdOf(agentId string) string {
	if agent, err := self.agent(agentId); err == nil {
		return agent.Run().Id().String()
	}
	return ""
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) watch(agentId string, receive func(event *sidecar.HarnessEvent), behind func()) Sub {
	person := &sidecarPagePerson{run: self, agentId: agentId}
	person.attach()
	events := listenSidecarPageEvents(self.harness, func(event *sidecar.HarnessEvent) {
		if event.Agent != agentId {
			return
		}
		if event.Type == sidecar.HarnessEventAgentStart {
			// it may be another run now
			person.attach()
		}
		receive(event)
	}, func() {
		person.attach()
		behind()
	})
	return newSub(func() {
		events.close()
		person.close()
	})
}

// The person at one agent, who counts as attached to its run, so that it may ask them. Safe for concurrent use.
type sidecarPagePerson struct {
	run     *sidecarPageRunHarness
	agentId string

	stateLock sync.Mutex
	closed    bool
	detach    func()
}

// Attaches the person to the agent's run of now.
func (self *sidecarPagePerson) attach() {
	runId, err := sidecar.ParseId(self.run.runIdOf(self.agentId))
	if err != nil || runId == (sidecar.Id{}) {
		return
	}
	detach := self.run.harness.UiBroker().AttachPerson(runId)
	self.stateLock.Lock()
	if !self.closed {
		// the old one ends after the new one began, so a run that is the same is never without the person
		self.detach, detach = detach, self.detach
	}
	self.stateLock.Unlock()
	if detach != nil {
		detach()
	}
}

func (self *sidecarPagePerson) close() {
	self.stateLock.Lock()
	detach := self.detach
	self.closed, self.detach = true, nil
	self.stateLock.Unlock()
	if detach != nil {
		detach()
	}
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) questions(agentId string, runId string) ([]*sidecar.HarnessQuestionRequest, error) {
	agent, agentErr := sidecar.ParseId(agentId)
	run, runErr := sidecar.ParseId(runId)
	if agentErr != nil || runErr != nil {
		return nil, sidecar.ErrHarnessQuestionNotPending
	}
	return self.harness.PendingQuestions(agent, run), nil
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) answerQuestion(agentId string, runId string, response *sidecar.HarnessQuestionResponse) error {
	agent, agentErr := sidecar.ParseId(agentId)
	run, runErr := sidecar.ParseId(runId)
	if agentErr != nil || runErr != nil {
		return sidecar.ErrHarnessQuestionNotPending
	}
	return self.harness.AnswerQuestion(agent, run, response)
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) requests(runId string) ([]*sidecar.HarnessUiRequest, bool) {
	id, err := sidecar.ParseId(runId)
	if err != nil || id == (sidecar.Id{}) {
		return nil, true
	}
	return self.harness.UiBroker().Pending(id), true
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) answerRequest(response *sidecar.HarnessUiResponse) error {
	return self.harness.UiBroker().Respond(response)
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return readSidecarDisclosureText(ctx, self.owner, id)
}

// See sidecarRunHarness. The person confirmed it on the page.
func (self *sidecarPageRunHarness) acknowledge(ctx context.Context, shown *SidecarDisclosureText) error {
	return self.core.AckComputeDisclosureShown(ctx, sidecar.ComputeDisclosureShown{
		Id: shown.Id, Version: uint32(shown.TextVersion), Revision: uint32(shown.TextRevision), Locale: shown.Locale,
	}, sidecar.SidecarActConfirmed)
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) alwaysWaits(ctx context.Context) (map[string]bool, error) {
	plans, err := self.core.PlanViews(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarPlansThatWait(plans), nil
}

// See sidecarRunHarness. The person confirmed it on the page.
func (self *sidecarPageRunHarness) setAlwaysWait(ctx context.Context, plan string, wait bool) error {
	end, err := self.core.PlanEnd()
	if err != nil {
		return err
	}
	return end.SetLimitWait(ctx, sidecar.SidecarActConfirmed, plan, wait)
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) confirmSettings(ctx context.Context, shown []*sidecar.MemberHarnessConfigUnconfirmed) error {
	return self.owner.confirmRunSettings(ctx, shown)
}
