//go:build !ios_extension && !js

package sdk

// sidecar_run_harness_opened.go -- the harness that the bot opened on this Sidecar, for the run's screen.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunHarness.
type sidecarOpenedRunHarness struct {
	owner   *Sidecar
	harness *SidecarHarness
}

func sidecarRunHarnessOf(owner *Sidecar) (sidecarRunHarness, error) {
	if harness := owner.botHarness(); harness != nil {
		return &sidecarOpenedRunHarness{owner: owner, harness: harness}, nil
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) runIdOf(agentId string) string {
	for _, state := range self.harness.agentStates() {
		if state.Agent == agentId {
			return state.Run
		}
	}
	return ""
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) watch(agentId string, receive func(event *sidecar.HarnessEvent), behind func()) Sub {
	return self.harness.watchEvents(agentId, false, receive, behind)
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) questions(agentId string, runId string) ([]*sidecar.HarnessQuestionRequest, error) {
	questionsJson, err := self.harness.PendingQuestions(agentId, runId)
	if err != nil {
		return nil, err
	}
	requests := []*sidecar.HarnessQuestionRequest{}
	if err := json.Unmarshal([]byte(questionsJson), &requests); err != nil {
		return nil, err
	}
	return requests, nil
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) answerQuestion(agentId string, runId string, response *sidecar.HarnessQuestionResponse) error {
	responseJson, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return self.harness.RespondQuestion(agentId, runId, string(responseJson))
}

// See sidecarRunHarness. A daemon has no such list.
func (self *sidecarOpenedRunHarness) requests(runId string) ([]*sidecar.HarnessUiRequest, bool) {
	if self.harness.harness == nil {
		return nil, false
	}
	id, err := sidecar.ParseId(runId)
	if err != nil || id == (sidecar.Id{}) {
		return nil, true
	}
	return self.harness.harness.UiBroker().Pending(id), true
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) answerRequest(response *sidecar.HarnessUiResponse) error {
	responseJson, err := json.Marshal(&sidecarHarnessUiAnswer{Value: response.Value, Confirmed: response.Confirmed, Cancelled: response.Cancelled})
	if err != nil {
		return err
	}
	return self.harness.RespondUi(response.Id, string(responseJson))
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return readSidecarDisclosureText(ctx, self.owner, id)
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) acknowledge(ctx context.Context, shown *SidecarDisclosureText) error {
	return self.owner.AckDisclosureShown(shown.Id, shown.TextVersion, shown.TextRevision, shown.Locale)
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) alwaysWaits(ctx context.Context) (map[string]bool, error) {
	plansJson, err := self.owner.Plans().List()
	if err != nil {
		return nil, err
	}
	plans := []*sidecar.PlanView{}
	if err := json.Unmarshal([]byte(plansJson), &plans); err != nil {
		return nil, err
	}
	return sidecarPlansThatWait(plans), nil
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) setAlwaysWait(ctx context.Context, plan string, wait bool) error {
	return self.owner.Plans().SetLimitWait(plan, wait)
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) confirmSettings(ctx context.Context, shown []*sidecar.MemberHarnessConfigUnconfirmed) error {
	return self.owner.confirmRunSettings(ctx, shown)
}

// See sidecarRunHarness.
func (self *sidecarOpenedRunHarness) deviceNames(ctx context.Context) map[string]string {
	return sidecarDeviceNames(ctx, self.owner)
}
