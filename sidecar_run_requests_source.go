//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_requests_source.go -- what a run of the harness that is open here (sidecar_run_harness.go) waits for the
// person to answer.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// See sidecarRunRequestsSource.
type sidecarRunRequestsHarnessSource struct {
	harness func() (sidecarRunHarness, error)
	// SidecarConnections.Answer
	answerConnection func(requestId string, answerJson string) error
}

func newSidecarRunRequestsSource(owner *Sidecar) sidecarRunRequestsSource {
	return &sidecarRunRequestsHarnessSource{
		harness: func() (sidecarRunHarness, error) { return sidecarRunHarnessOf(owner) },
		answerConnection: func(requestId string, answerJson string) error {
			return owner.Connections().Answer(requestId, answerJson)
		},
	}
}

// See sidecarRunRequestsSource. A daemon has no list of what waits: it tells the events it still holds to one who
// starts to watch, and the requests among them stand until they close.
func (self *sidecarRunRequestsHarnessSource) read(ctx context.Context, agentId string) (*sidecarRunRequestsRead, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	read := &sidecarRunRequestsRead{runId: harness.runIdOf(agentId)}
	requests, listed := harness.requests(read.runId)
	if !listed {
		return read, nil
	}
	read.waiting = []*sidecarRunRequestAsked{}
	for _, request := range requests {
		if asked := sidecarRunRequestAskedOf(request); asked != nil {
			read.waiting = append(read.waiting, asked)
		}
	}
	return read, nil
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) watch(agentId string, watch *sidecarRunRequestsWatch) Sub {
	harness, err := self.harness()
	if err != nil {
		return newSub(func() {})
	}
	return harness.watch(agentId, func(event *sidecar.HarnessEvent) {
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
	if answer.declinesConnection {
		return self.declineConnection(ctx, id)
	}
	harness, err := self.harness()
	if err != nil {
		return err
	}
	if len(answer.settings) != 0 {
		// the run only asks again whether they are confirmed, so it isn't told so before they are
		if err := harness.confirmSettings(ctx, answer.settings); err != nil {
			return err
		}
	}
	response := &sidecar.HarnessUiResponse{Id: id, Value: answer.option, Confirmed: answer.confirmed, Cancelled: answer.canceled}
	if answer.text != nil {
		response.Value = answer.text
	}
	return harness.answerRequest(response)
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	return harness.disclosure(ctx, id)
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) acknowledge(ctx context.Context, shown *SidecarDisclosureText) error {
	harness, err := self.harness()
	if err != nil {
		return err
	}
	err = harness.acknowledge(ctx, shown)
	if errors.Is(err, sidecar.ErrDisclosureChanged) {
		return errSidecarRunRequestChanged
	}
	return err
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) alwaysWaits(ctx context.Context) (map[string]bool, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	return harness.alwaysWaits(ctx)
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) setAlwaysWait(ctx context.Context, plan string, wait bool) error {
	harness, err := self.harness()
	if err != nil {
		return err
	}
	return harness.setAlwaysWait(ctx, plan, wait)
}

// See sidecarRunRequestsSource.
func (self *sidecarRunRequestsHarnessSource) deviceNames(ctx context.Context) map[string]string {
	harness, err := self.harness()
	if err != nil {
		return nil
	}
	return harness.deviceNames(ctx)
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
		sidecar.PlanLimitRetry: SidecarRunChoiceRetry,
		sidecar.PlanLimitLocal: SidecarRunChoiceLocalModel,
		sidecar.PlanLimitPaid:  SidecarRunChoicePaidModel,
	},
	sidecar.HarnessUiPurposePaidModel: {},
	sidecar.HarnessUiPurposeProviderKey: {
		sidecar.HarnessFailureRetry: SidecarRunChoiceRetry,
		sidecar.HarnessFailureLocal: SidecarRunChoiceLocalModel,
		sidecar.PlanLimitPaid:       SidecarRunChoicePaidModel,
	},
	sidecar.HarnessUiPurposePlanReview: {
		sidecar.HarnessPlanGo:    SidecarRunChoiceGo,
		sidecar.HarnessPlanSteer: SidecarRunChoiceSteer,
		sidecar.HarnessPlanStop:  SidecarRunChoiceStop,
	},
	sidecar.HarnessUiPurposePlanSteer: {},
	sidecar.HarnessUiPurposeSettings: {
		sidecar.HarnessSettingsConfirmed: SidecarRunChoiceConfirmSettings,
		sidecar.HarnessSettingsStop:      SidecarRunChoiceStop,
	},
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

// A question's message without what MaybeCharged says already, in the person's language.
func sidecarMessageBesideCharge(message string, maybeCharged bool) string {
	if !maybeCharged {
		return message
	}
	return strings.TrimSpace(strings.TrimSuffix(message, sidecar.HarnessUiMaybeChargedText))
}

// A request as a view holds it, nil for one that no view can answer.
func sidecarRunRequestAskedOf(request *sidecar.HarnessUiRequest) *sidecarRunRequestAsked {
	if request == nil || request.Id == "" {
		return nil
	}
	asked := &sidecarRunRequestAsked{
		id:                request.Id,
		title:             sidecarAskedLine(request.Title),
		message:           sidecarAskedText(request.Message),
		placeholder:       sidecarAskedLine(request.Placeholder),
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
		if request.DisclosureId == sidecar.ComputeDisclosureIdModelTiers {
			asked.kind = SidecarRunRequestModelTiers
		}
	case sidecar.HarnessUiConnect:
		asked.kind = SidecarRunRequestConnect
		asked.connect = sidecarRunRequestServiceOf(request.Connect)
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
	asked.maybeCharged = facts.MaybeCharged
	asked.message = sidecarAskedText(sidecarMessageBesideCharge(request.Message, facts.MaybeCharged))
	asked.plan = facts.Plan
	asked.resetMillis = facts.ResetAtMs
	asked.retryMillis, asked.usageUrl = facts.RetryAtMs, sidecar.PlanUsageUrl(facts.Plan)
	asked.planRevision = int64(facts.PlanRevision)
	if request.Purpose == sidecar.HarnessUiPurposeSettings {
		asked.settings = facts.Settings
		asked.settingsDevice = facts.SettingsDevice
	}
	if request.Purpose == sidecar.HarnessUiPurposeProviderKey {
		if slug, modelId, isCut := strings.Cut(facts.Model, "-"); isCut && modelId != "" && sidecar.ProviderKeySlug(slug) {
			asked.providerKey = slug
		}
		asked.ProviderText = facts.ProviderText
	}
	if question := sidecarRunRequestReviewOf(request); question != nil {
		choices = sidecarRunReviewChoices
		asked.purpose = SidecarRunPurposeDeliveryReview
		asked.title = ""
		asked.message = ""
		if asked.review = question.Review; asked.review == nil {
			asked.message = question.Title
		}
	}
	labels := sidecar.ApprovalUntrustedChoices(request.Options)
	for i, option := range request.Options {
		// one with no words is not one to choose
		if strings.TrimSpace(option) == "" {
			return nil
		}
		offered := &SidecarRunRequestOption{Option: option, Label: labels[i], Choice: choices[option]}
		for _, price := range facts.Prices {
			if price.Option == option {
				offered.HasPrice = true
				offered.Model = sidecarSessionLine(price.Model)
				offered.ModelName = sidecarModelShownName(nil, offered.Model)
				offered.InputNanoUsdPerMillion = price.InputNanoUsdPerMillion
				offered.CachedInputNanoUsdPerMillion = price.CachedInputNanoUsdPerMillion
				offered.OutputNanoUsdPerMillion = price.OutputNanoUsdPerMillion
				offered.TierId = sidecarModelTierIdOf(price.Tier)
			}
		}
		asked.options = append(asked.options, offered)
	}
	return asked
}
