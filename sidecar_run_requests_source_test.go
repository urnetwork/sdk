//go:build !ios_extension && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The harness's own question has its purpose, its facts and what each option does. Without one the words are another's,
// and so are any facts beside them.
func TestSidecarRunRequestOfTheCore(t *testing.T) {
	request := &sidecar.HarnessUiRequest{
		Id: "1", Method: sidecar.HarnessUiSelect, Title: "Claude Max is at its limit", Message: "Pick\u202e one",
		Options: []string{sidecar.PlanLimitWait, sidecar.PlanLimitLocal, sidecar.PlanLimitPaid},
		Purpose: sidecar.HarnessUiPurposePlanLimit,
		Facts:   &sidecar.HarnessUiFacts{Plan: "claude-max", ResetAtMs: 1000, Model: "claude"},
	}
	asked := sidecarRunRequestAskedOf(request)
	if asked == nil || asked.kind != SidecarRunRequestSelect || asked.purpose != SidecarRunPurposePlanLimit || asked.plan != "claude-max" ||
		asked.resetMillis != 1000 || asked.message != "Pick one" || len(asked.options) != 3 || asked.options[0].Choice != SidecarRunChoiceWaitForReset ||
		asked.options[1].Choice != SidecarRunChoiceLocalModel || asked.options[2].Choice != SidecarRunChoicePaidModel || asked.options[2].HasPrice {
		t.Fatalf("it is %+v", asked)
	}
	for _, purpose := range []sidecar.HarnessUiPurpose{"", "another"} {
		tool := *request
		tool.Purpose = purpose
		if asked := sidecarRunRequestAskedOf(&tool); asked == nil || asked.purpose != SidecarRunPurposeNone || asked.plan != "" || asked.resetMillis != 0 || asked.options[0].Choice != SidecarRunChoiceNone {
			t.Fatalf("a tool's own request with purpose %q is %+v", purpose, asked)
		}
	}
}

func TestSidecarRunRequestPricesAreTheOptions(t *testing.T) {
	asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{
		Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{"a", "b"}, Purpose: sidecar.HarnessUiPurposePaidModel,
		Facts: &sidecar.HarnessUiFacts{Prices: []sidecar.HarnessUiPrice{
			{Option: "b", Model: "engy-b", InputNanoUsdPerMillion: 1, CachedInputNanoUsdPerMillion: 2, OutputNanoUsdPerMillion: 3},
			{Option: "c", Model: "engy-c", InputNanoUsdPerMillion: 9},
		}},
	})
	want := SidecarRunRequestOption{Option: "b", HasPrice: true, Model: "engy-b", InputNanoUsdPerMillion: 1, CachedInputNanoUsdPerMillion: 2, OutputNanoUsdPerMillion: 3}
	if asked == nil || len(asked.options) != 2 || asked.options[0].HasPrice || *asked.options[1] != want {
		t.Fatalf("it is %+v", asked)
	}
}

// A request that a view would show as something else than it answers is not one to answer.
func TestSidecarRunRequestThatNoViewCanAnswer(t *testing.T) {
	for name, request := range map[string]*sidecar.HarnessUiRequest{
		"none":             nil,
		"no id":            {Method: sidecar.HarnessUiConfirm},
		"another kind":     {Id: "1", Method: "draw"},
		"a turned option":  {Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{"yes\u202e"}},
		"an empty option":  {Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{""}},
		"a two-line label": {Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{"yes\nno"}},
	} {
		if asked := sidecarRunRequestAskedOf(request); asked != nil {
			t.Fatalf("%s is %+v", name, *asked)
		}
	}
	for method, kind := range map[sidecar.HarnessUiKind]string{
		sidecar.HarnessUiConfirm: SidecarRunRequestConfirm, sidecar.HarnessUiInput: SidecarRunRequestInput,
		sidecar.HarnessUiDisclosure: SidecarRunRequestDisclosure, sidecar.HarnessUiConnect: SidecarRunRequestConnect,
	} {
		if asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{Id: "1", Method: method}); asked == nil || asked.kind != kind {
			t.Fatalf("%q is %+v", method, asked)
		}
	}
}

// T70: what did not pass its review is told as fields, whole, with what each answer does. One that has none is told as the
// core's text, with its lines.
func TestSidecarRunRequestOfAFailedReview(t *testing.T) {
	request := &sidecar.HarnessUiRequest{
		Id: "delivery_review/7", Method: sidecar.HarnessUiSelect, Title: "Didn't pass review (major)\nThe tests pass",
		Options: []string{SidecarDeliveryAnswerStop, SidecarDeliveryAnswerSendAnyway, SidecarDeliveryAnswerRetry},
		Review: &sidecar.DeliveryReviewCard{
			Model: "gemma", Severity: SidecarReviewSeverityMajor,
			Reasons: []sidecar.HarnessReviewReason{{Criterion: "The tests pass", Finding: "Two fail", Evidence: "go test"}},
			Actions: []*sidecar.DeliveryReviewAction{{
				Kind:   "mail_send",
				Fields: []*sidecar.DeliveryReviewField{{Name: "recipients", Value: "ada@example.com"}}, Sections: []*sidecar.DeliveryReviewSection{},
				Subject: "Done", Text: []string{"All tests pass."},
			}},
			Result: []string{},
		},
	}
	asked := sidecarRunRequestAskedOf(request)
	if asked == nil || asked.kind != SidecarRunRequestSelect || asked.purpose != SidecarRunPurposeDeliveryReview || asked.title != "" || asked.message != "" {
		t.Fatalf("it is %+v", asked)
	}
	if review := asked.review; review == nil || review.Severity != SidecarReviewSeverityMajor || review.Reasons.Len() != 1 || review.Reasons.Get(0).Finding != "Two fail" ||
		review.Actions.Len() != 1 || review.Actions.Get(0).Subject != "Done" {
		t.Fatalf("its review is %+v", asked.review)
	}
	choices := []string{SidecarRunChoiceStop, SidecarRunChoiceSendAnyway, SidecarRunChoiceRetry}
	for i, option := range asked.options {
		if option.Option != request.Options[i] || option.Choice != choices[i] {
			t.Fatalf("option %d is %+v", i, *option)
		}
	}
	words := *request
	words.Review = nil
	if asked := sidecarRunRequestAskedOf(&words); asked.purpose != SidecarRunPurposeDeliveryReview || asked.review != nil || asked.message != request.Title {
		t.Fatalf("without fields it is %+v", asked)
	}
	// an answer this build does not know leaves it a question as every other
	other := *request
	other.Options = []string{SidecarDeliveryAnswerStop, "Send twice"}
	if asked := sidecarRunRequestAskedOf(&other); asked.purpose != SidecarRunPurposeNone || asked.review != nil || asked.title == "" || asked.options[0].Choice != SidecarRunChoiceNone {
		t.Fatalf("with another answer it is %+v", asked)
	}
}
