//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_run_deadline_source_page.go -- the runs' cards of the harness in the core of ur.io's page Worker.

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

func newSidecarRunDeadlineSource(owner *Sidecar) sidecarRunDeadlineSource {
	return &sidecarRunDeadlineHarnessSource{harness: func() sidecarRunCards {
		if page, err := sidecarPageHarnessOf(owner); err == nil {
			return &sidecarPageRunCards{sidecarPageHarness: page}
		}
		return nil
	}}
}

// See sidecarRunCards.
type sidecarPageRunCards struct {
	*sidecarPageHarness
}

// See sidecarRunCards.
func (self *sidecarPageRunCards) card(params *sidecar.HarnessDeadlineParams) (*sidecar.HarnessRunCard, error) {
	agent, err := self.agent(params.Agent)
	if err != nil {
		return nil, nil
	}
	card, err := self.harness.RunCardAction(self.ctx, agent, params)
	switch {
	case errors.Is(err, sidecar.ErrHarnessNotPrompted):
		return nil, nil
	case err != nil:
		return nil, err
	case !sidecarRunCardAnswers(card, params):
		return nil, errSidecarRunChanged
	}
	return card, nil
}

// See sidecarRunCards.
func (self *sidecarPageRunCards) deadline(params *sidecar.HarnessDeadlineParams) error {
	agent, err := self.agent(params.Agent)
	if err != nil {
		return err
	}
	_, err = self.harness.DeadlineAction(self.ctx, agent, params)
	return err
}

// See sidecarRunCards.
func (self *sidecarPageRunCards) watch(agentId string, receive func(event *sidecar.HarnessEvent), behind func()) Sub {
	events := listenSidecarPageEvents(self.harness, func(event *sidecar.HarnessEvent) {
		if event.Agent == agentId {
			receive(event)
		}
	}, behind)
	return newSub(events.close)
}
