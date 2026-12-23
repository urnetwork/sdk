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
	core    *sidecar.Sidecar
	harness *sidecar.Harness
}

func sidecarRunHarnessOf(owner *Sidecar) (sidecarRunHarness, error) {
	if core, _ := owner.viewBackends(); core != nil {
		if harness, err := core.Harness(); err == nil {
			return &sidecarPageRunHarness{core: core, harness: harness}, nil
		}
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) runIdOf(agentId string) string {
	if id, err := sidecar.ParseId(agentId); err == nil {
		if agent, ok := self.harness.Agent(id); ok {
			return agent.Run().Id().String()
		}
	}
	return ""
}

// See sidecarRunHarness.
func (self *sidecarPageRunHarness) watch(agentId string, receive func(event *sidecar.HarnessEvent), behind func()) Sub {
	watch := &sidecarPageRunWatch{run: self, agentId: agentId, receive: receive, behind: behind}
	watch.listen()
	watch.attach()
	return newSub(watch.close)
}

// One listener of an agent's events. The harness ends one whose queue is full, so it listens again and says that events
// were lost. Safe for concurrent use.
type sidecarPageRunWatch struct {
	run     *sidecarPageRunHarness
	agentId string
	receive func(event *sidecar.HarnessEvent)
	behind  func()

	stateLock   sync.Mutex
	closed      bool
	unsubscribe func()
	// ends that the person counts as attached to the run
	detach func()
}

func (self *sidecarPageRunWatch) listen() {
	unsubscribe := self.run.harness.SubscribeUntilBehind(self.offer, func() {
		if self.isClosed() {
			return
		}
		self.listen()
		self.behind()
	})
	self.stateLock.Lock()
	closed := self.closed
	if !closed {
		self.unsubscribe = unsubscribe
	}
	self.stateLock.Unlock()
	if closed {
		unsubscribe()
	}
}

func (self *sidecarPageRunWatch) isClosed() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.closed
}

func (self *sidecarPageRunWatch) offer(event *sidecar.HarnessEvent) {
	if event.Agent != self.agentId || event.Type == sidecar.HarnessEventMessageUpdate || self.isClosed() {
		return
	}
	if event.Type == sidecar.HarnessEventAgentStart {
		// it may be another run now
		self.attach()
	}
	self.receive(event)
}

// Attaches the person to the agent's run of now, so that it may ask them.
func (self *sidecarPageRunWatch) attach() {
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

func (self *sidecarPageRunWatch) close() {
	self.stateLock.Lock()
	unsubscribe, detach := self.unsubscribe, self.detach
	self.closed, self.unsubscribe, self.detach = true, nil, nil
	self.stateLock.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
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

// See sidecarRunHarness. The language that the page chose does not reach here yet, so the text is the policy's own.
func (self *sidecarPageRunHarness) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	list, err := self.core.ComputeDisclosures(ctx, "")
	if err != nil {
		return nil, err
	}
	return sidecarDisclosureTextIn(list, id)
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
