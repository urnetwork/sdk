//go:build !ios_extension && !js

package sdk

// sidecar_run_requests_source.go -- what a run of the harness the bot opened on this Sidecar waits for the person to
// answer.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunRequestsSource.
type sidecarRunRequestsHarnessSource struct {
	owner *Sidecar
}

func newSidecarRunRequestsSource(owner *Sidecar) sidecarRunRequestsSource {
	return &sidecarRunRequestsHarnessSource{owner: owner}
}

func (self *sidecarRunRequestsHarnessSource) harness() (*SidecarHarness, error) {
	if harness := self.owner.botHarness(); harness != nil {
		return harness, nil
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

// See sidecarRunRequestsSource. A daemon has no list of what waits: it tells the events it still holds to one who
// starts to watch, and the requests among them stand until they close.
func (self *sidecarRunRequestsHarnessSource) read(ctx context.Context, agentId string) (*sidecarRunRequestsRead, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	read := &sidecarRunRequestsRead{}
	for _, state := range harness.agentStates() {
		if state.Agent == agentId {
			read.runId = state.Run
		}
	}
	if harness.harness == nil {
		return read, nil
	}
	read.waiting = []*sidecarRunRequestAsked{}
	if runId, err := sidecar.ParseId(read.runId); err == nil && runId != (sidecar.Id{}) {
		for _, request := range harness.harness.UiBroker().Pending(runId) {
			if asked := sidecarRunRequestAskedOf(request); asked != nil {
				read.waiting = append(read.waiting, asked)
			}
		}
	}
	return read, nil
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) watch(agentId string, watch *sidecarRunRequestsWatch) Sub {
	harness := self.owner.botHarness()
	if harness == nil {
		return newSub(func() {})
	}
	return harness.watchEvents(agentId, false, func(event *sidecar.HarnessEvent) {
		switch event.Type {
		case sidecar.HarnessEventUiRequest:
			if asked := sidecarRunRequestAskedOf(event.UiRequest()); asked != nil {
				watch.asked(asked)
			}
		case sidecar.HarnessEventUiResponse:
			id := ""
			if event.Decode("id", &id) && id != "" {
				watch.closed(id)
			}
		case sidecar.HarnessEventAgentStart, sidecar.HarnessEventAgentEnd:
			// it may be another run now
			watch.changed()
		}
	}, watch.changed)
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) answer(ctx context.Context, id string, answer *sidecarRunRequestAnswer) error {
	harness, err := self.harness()
	if err != nil {
		return err
	}
	response := &sidecarHarnessUiAnswer{Value: answer.option, Confirmed: answer.confirmed, Cancelled: answer.canceled}
	if answer.text != nil {
		response.Value = answer.text
	}
	responseJson, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return harness.RespondUi(id, string(responseJson))
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	return readSidecarDisclosureText(ctx, self.owner, id)
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) acknowledge(ctx context.Context, shown *SidecarDisclosureText) error {
	err := self.owner.AckDisclosureShown(shown.Id, shown.TextVersion, shown.TextRevision, shown.Locale)
	if errors.Is(err, sidecar.ErrDisclosureChanged) {
		return errSidecarRunRequestChanged
	}
	return err
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) alwaysWaits(ctx context.Context) (map[string]bool, error) {
	plansJson, err := self.owner.Plans().List()
	if err != nil {
		return nil, err
	}
	plans := []*sidecar.PlanView{}
	if err := json.Unmarshal([]byte(plansJson), &plans); err != nil {
		return nil, err
	}
	waits := map[string]bool{}
	for _, plan := range plans {
		if plan != nil {
			waits[plan.Id] = plan.WaitAtLimit
		}
	}
	return waits, nil
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) setAlwaysWait(ctx context.Context, plan string, wait bool) error {
	return self.owner.Plans().SetLimitWait(plan, wait)
}

// What each of the harness's own options does, by what the question is about.
var sidecarRunRequestChoices = map[sidecar.HarnessUiPurpose]map[string]string{
	sidecar.HarnessUiPurposeModelFailure: {
		sidecar.HarnessFailureRetry:           SidecarRunChoiceRetry,
		sidecar.HarnessFailureAnotherProvider: SidecarRunChoiceAnotherProvider,
		sidecar.HarnessFailureAnotherModel:    SidecarRunChoiceAnotherModel,
		sidecar.HarnessFailureLocal:           SidecarRunChoiceLocalModel,
		sidecar.HarnessFailureAddCredit:       SidecarRunChoiceAddCredit,
		sidecar.HarnessFailureRaiseBudget:     SidecarRunChoiceRaiseBudget,
	},
	sidecar.HarnessUiPurposeModel:    {},
	sidecar.HarnessUiPurposeProvider: {},
	sidecar.HarnessUiPurposeProviderScope: {
		"once":   SidecarRunChoiceOnce,
		"always": SidecarRunChoiceAlways,
	},
	sidecar.HarnessUiPurposePlanLimit: {
		sidecar.PlanLimitWait:  SidecarRunChoiceWaitForReset,
		sidecar.PlanLimitLocal: SidecarRunChoiceLocalModel,
		sidecar.PlanLimitPaid:  SidecarRunChoicePaidModel,
	},
	sidecar.HarnessUiPurposePaidModel: {},
	sidecar.HarnessUiPurposePlanReview: {
		sidecar.HarnessPlanGo:    SidecarRunChoiceGo,
		sidecar.HarnessPlanSteer: SidecarRunChoiceSteer,
		sidecar.HarnessPlanStop:  SidecarRunChoiceStop,
	},
	sidecar.HarnessUiPurposePlanSteer: {},
}

var sidecarRunReviewChoices = map[string]string{
	SidecarDeliveryAnswerStop:       SidecarRunChoiceStop,
	SidecarDeliveryAnswerSendAnyway: SidecarRunChoiceSendAnyway,
	SidecarDeliveryAnswerRetry:      SidecarRunChoiceRetry,
}

// The question of a failed review, nil for any other request.
func sidecarRunRequestReviewOf(request *sidecar.HarnessUiRequest) *SidecarDeliveryQuestion {
	encoded, err := json.Marshal(map[string]any{
		"id": request.Id, "method": request.Method, "title": request.Title, "options": request.Options, "review": request.Review,
	})
	if err != nil {
		return nil
	}
	return newSidecarDeliveryQuestion(newSidecarJsonObject(encoded))
}

// A request as a view holds it, nil for one that no view can answer.
func sidecarRunRequestAskedOf(request *sidecar.HarnessUiRequest) *sidecarRunRequestAsked {
	if request == nil || request.Id == "" {
		return nil
	}
	asked := &sidecarRunRequestAsked{
		id:                request.Id,
		title:             sidecarSessionLine(request.Title),
		message:           sidecarShownText(request.Message),
		placeholder:       sidecarSessionLine(request.Placeholder),
		disclosureId:      request.DisclosureId,
		disclosureVersion: int64(request.DisclosureVersion),
	}
	switch request.Method {
	case sidecar.HarnessUiSelect:
		asked.kind = SidecarRunRequestSelect
	case sidecar.HarnessUiConfirm:
		asked.kind = SidecarRunRequestConfirm
	case sidecar.HarnessUiInput:
		asked.kind = SidecarRunRequestInput
	case sidecar.HarnessUiDisclosure:
		asked.kind = SidecarRunRequestDisclosure
	case sidecar.HarnessUiConnect:
		asked.kind = SidecarRunRequestConnect
	default:
		return nil
	}
	choices, isKnown := sidecarRunRequestChoices[request.Purpose]
	if isKnown {
		// the ids are the same words here
		asked.purpose = string(request.Purpose)
	}
	facts := request.Facts
	if facts == nil || !isKnown {
		facts = &sidecar.HarnessUiFacts{}
	}
	asked.model = sidecarSessionLine(facts.Model)
	asked.provider = sidecarSessionLine(facts.Provider)
	asked.code = string(facts.Code)
	asked.reason = sidecarSessionLine(facts.Reason)
	asked.buyer = sidecarSessionLine(facts.Buyer)
	asked.plan = facts.Plan
	asked.resetMillis = facts.ResetAtMs
	asked.planRevision = int64(facts.PlanRevision)
	if question := sidecarRunRequestReviewOf(request); question != nil {
		choices = sidecarRunReviewChoices
		asked.purpose = SidecarRunPurposeDeliveryReview
		asked.title = ""
		asked.message = ""
		if asked.review = question.Review; asked.review == nil {
			asked.message = question.Title
		}
	}
	for _, option := range request.Options {
		// one that shows as something else than it is sent as is not one to choose
		if option == "" || sidecarSessionLine(option) != option {
			return nil
		}
		offered := &SidecarRunRequestOption{Option: option, Choice: choices[option]}
		for _, price := range facts.Prices {
			if price.Option == option {
				offered.HasPrice = true
				offered.Model = sidecarSessionLine(price.Model)
				offered.InputNanoUsdPerMillion = price.InputNanoUsdPerMillion
				offered.CachedInputNanoUsdPerMillion = price.CachedInputNanoUsdPerMillion
				offered.OutputNanoUsdPerMillion = price.OutputNanoUsdPerMillion
			}
		}
		asked.options = append(asked.options, offered)
	}
	return asked
}
