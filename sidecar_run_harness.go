//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_harness.go -- the harness that holds an open run, as the parts of the run's screen use it: what the run
// asks and waits for. It is the bot's, in this process or in the daemon (sidecar_run_harness_opened.go), or that of ur.io's
// page Worker (sidecar_run_harness_page.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarRunHarness interface {
	// the run of the agent, "" for one that is not open
	runIdOf(agentId string) string
	// tells each event of the agent but the text that streams, and calls behind where some were lost. The person counts
	// as attached while it is open, so that the run may ask
	watch(agentId string, receive func(event *sidecar.HarnessEvent), behind func()) Sub

	questions(agentId string, runId string) ([]*sidecar.HarnessQuestionRequest, error)
	answerQuestion(agentId string, runId string, response *sidecar.HarnessQuestionResponse) error

	// what the run waits for. false where that is not listed: the events tell it to one who starts to watch
	requests(runId string) ([]*sidecar.HarnessUiRequest, bool)
	answerRequest(response *sidecar.HarnessUiResponse) error

	// the disclosure as this device's policy has it, and what the person agreed to by it
	disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error)
	acknowledge(ctx context.Context, shown *SidecarDisclosureText) error

	// whether each plan waits at its limit by itself, by the plan's id
	alwaysWaits(ctx context.Context) (map[string]bool, error)
	setAlwaysWait(ctx context.Context, plan string, wait bool) error

	// the member's devices' names by their ids, those that can be read
	deviceNames(ctx context.Context) map[string]string
	// keeps the settings that a run waits for as they were shown, before it is told so
	confirmSettings(ctx context.Context, shown []*sidecar.MemberHarnessConfigUnconfirmed) error
}

func sidecarPlansThatWait(plans []*sidecar.PlanView) map[string]bool {
	waits := map[string]bool{}
	for _, plan := range plans {
		if plan != nil {
			waits[plan.Id] = plan.WaitAtLimit
		}
	}
	return waits
}

// The core's view as a screen shows it.
func sidecarDisclosureTextOf(view *sidecar.ComputeDisclosureView) *SidecarDisclosureText {
	text := &SidecarDisclosureText{
		Id:           view.Id,
		TextVersion:  int64(view.Version),
		TextRevision: int64(view.Revision),
		Locale:       view.Locale,
		LabelText:    view.LabelText,
		Summary:      view.Summary,
		Exposed:      NewStringList(),
		Private:      NewStringList(),
		Asks:         view.Asks,
		AsksText:     view.AsksText,
		Acknowledged: view.Version != 0 && view.Acknowledged == view.Version,
		Covered:      view.Covered,
		Changed:      view.Changed,
	}
	text.Exposed.addAll(view.Exposed...)
	text.Private.addAll(view.Private...)
	return text
}

// The disclosure id of list. One that is not there, or has an empty text, is a failed read: nothing the person could
// have read may be acknowledged.
func sidecarDisclosureTextIn(list *sidecar.ComputeDisclosureList, id string) (*SidecarDisclosureText, error) {
	for _, view := range list.Disclosures {
		if view != nil && view.Id == id && view.Version != 0 && view.Summary != "" {
			return sidecarDisclosureTextOf(view), nil
		}
	}
	return nil, &sidecarReadError{}
}
