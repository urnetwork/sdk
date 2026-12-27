//go:build !ios_extension && !js

package sdk

// sidecar_run_deadline_source_opened.go -- the runs' cards of the harness that the bot opened on this Sidecar.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

func newSidecarRunDeadlineSource(owner *Sidecar) sidecarRunDeadlineSource {
	return &sidecarRunDeadlineHarnessSource{harness: func() sidecarRunCards {
		if harness := owner.botHarness(); harness != nil {
			return &sidecarOpenedRunCards{owner: owner, harness: harness}
		}
		return nil
	}}
}

// See sidecarRunCards.
type sidecarOpenedRunCards struct {
	owner   *Sidecar
	harness *SidecarHarness
}

// See sidecarRunCards.
func (self *sidecarOpenedRunCards) card(params *sidecar.HarnessDeadlineParams) (*sidecar.HarnessRunCard, error) {
	card, err := self.harness.runCardOf(params)
	if errors.Is(err, sidecar.ErrHarnessNotPrompted) || errors.Is(err, errSidecarHarnessAgent) {
		return nil, nil
	}
	return card, err
}

// See sidecarRunCards.
func (self *sidecarOpenedRunCards) deadline(params *sidecar.HarnessDeadlineParams) error {
	_, err := self.harness.deadlineAction(params)
	return err
}

// See sidecarRunCards.
func (self *sidecarOpenedRunCards) deviceNames(ctx context.Context) map[string]string {
	return sidecarDeviceNames(ctx, self.owner)
}

// See sidecarRunCards.
func (self *sidecarOpenedRunCards) watch(agentId string, receive func(event *sidecar.HarnessEvent), behind func()) Sub {
	return self.harness.watchEvents(agentId, false, receive, behind)
}
