//go:build !ios_extension && !js

package sdk

import (
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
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
		asked.resetMillis != 1000 || asked.message != `Pick\u{202E} one` || len(asked.options) != 3 || asked.options[0].Choice != SidecarRunChoiceWaitForReset ||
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

// A stopped key is told by the page it is changed on, and what its provider said is the screen's alone.
func TestSidecarRunRequestOfAProviderKey(t *testing.T) {
	request := &sidecar.HarnessUiRequest{
		Id: "1", Method: sidecar.HarnessUiSelect, Title: "Provider key", Message: "It reached a limit",
		Options: []string{sidecar.HarnessFailureRetry, sidecar.HarnessFailureLocal, sidecar.PlanLimitPaid},
		Purpose: sidecar.HarnessUiPurposeProviderKey,
		Facts: &sidecar.HarnessUiFacts{
			Model: "workkey-maker-model", Code: sidecar.InferErrorKeyLimit, Reason: sidecar.InferKeyLimitReasonProvider, ResetAtMs: 7, ProviderText: sidecar.NewProviderWords(testProviderKeyWords),
		},
	}
	asked := sidecarRunRequestAskedOf(request)
	if asked == nil || strings.Contains(fmt.Sprintf("%v %+v", *asked, *asked), testProviderKeyWords) {
		t.Fatalf("it is %+v", asked)
	}
	shown := (&sidecarRunRequestsState{}).shown(&sidecarRunRequestEntry{request: asked})
	connect.AssertEqual(t, []any{shown.Purpose, shown.Untrusted, shown.ProviderKey, shown.ProviderText, shown.Code, shown.Reason, shown.ResetMillis},
		[]any{SidecarRunPurposeProviderKey, false, "workkey", testProviderKeyWords, "key_limit", "provider", int64(7)})
	choices := []string{}
	for _, option := range shown.Options.getAll() {
		choices = append(choices, option.Choice)
	}
	connect.AssertEqual(t, choices, []string{SidecarRunChoiceRetry, SidecarRunChoiceLocalModel, SidecarRunChoicePaidModel})
	connect.AssertEqual(t, []string{shown.ProviderKeyName, shown.ProviderKeyStop}, []string{"work", SidecarRunKeyStopProviderLimit})
	for _, test := range []struct {
		code   sidecar.InferErrorCode
		reason string
		model  string
		want   []string
	}{
		{sidecar.InferErrorKeyLimit, sidecar.InferKeyLimitReasonLimit, "anthropickey-model", []string{"Anthropic", SidecarRunKeyStopLimit}},
		{sidecar.InferErrorKeyRefused, "", "anthropickey-model", []string{"Anthropic", SidecarRunKeyStopRefused}},
	} {
		request.Facts.Code, request.Facts.Reason, request.Facts.Model = test.code, test.reason, test.model
		asked := sidecarRunRequestAskedOf(request)
		connect.AssertEqual(t, []string{asked.providerKeyName(), asked.providerKeyStop()}, test.want)
	}

	// a model on no key leads to no page, and another question says nothing of a provider
	request.Facts.Model = "claude"
	connect.AssertEqual(t, sidecarRunRequestAskedOf(request).providerKey, "")
	request.Facts.Model, request.Purpose = "workkey-maker-model", sidecar.HarnessUiPurposeModelFailure
	asked = sidecarRunRequestAskedOf(request)
	connect.AssertEqual(t, []any{asked.providerKey, asked.providerKeyName(), asked.providerKeyStop(), asked.ProviderText.Shown()}, []any{"", "", "", ""})
}

// A failed call that may have been charged says so on the harness's own questions, and on nobody else's.
func TestSidecarRunRequestSaysWhatMayHaveBeenCharged(t *testing.T) {
	for purpose, says := range map[sidecar.HarnessUiPurpose]bool{
		sidecar.HarnessUiPurposeModelFailure: true, sidecar.HarnessUiPurposeProviderKey: true, "": false, "another": false,
	} {
		for _, charged := range []bool{true, false} {
			asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{
				Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{sidecar.HarnessFailureRetry}, Purpose: purpose,
				Message: "It went away. " + sidecar.HarnessUiMaybeChargedText,
				Facts:   &sidecar.HarnessUiFacts{Model: "claude", Code: sidecar.InferErrorCapacity, MaybeCharged: charged},
			})
			shown := (&sidecarRunRequestsState{}).shown(&sidecarRunRequestEntry{request: asked})
			connect.AssertEqual(t, shown.MaybeCharged, charged && says)
			// the field says it, so the message doesn't say it a second time in English
			connect.AssertEqual(t, strings.Contains(shown.Message, sidecar.HarnessUiMaybeChargedText), !shown.MaybeCharged)
			connect.AssertEqual(t, strings.HasPrefix(shown.Message, "It went away."), true)
		}
	}
}

func TestSidecarRunRequestPricesAreTheOptions(t *testing.T) {
	asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{
		Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{"a", "b"}, Purpose: sidecar.HarnessUiPurposePaidModel,
		Facts: &sidecar.HarnessUiFacts{Prices: []sidecar.HarnessUiPrice{
			{Option: "b", Model: "chutes-qwen3.8-27b", InputNanoUsdPerMillion: 1, CachedInputNanoUsdPerMillion: 2, OutputNanoUsdPerMillion: 3},
			{Option: "c", Model: "engy-c", InputNanoUsdPerMillion: 9},
		}},
	})
	want := SidecarRunRequestOption{Option: "b", Label: "b", HasPrice: true, Model: "chutes-qwen3.8-27b", ModelName: "Qwen3.8 27B", InputNanoUsdPerMillion: 1, CachedInputNanoUsdPerMillion: 2, OutputNanoUsdPerMillion: 3}
	if asked == nil || len(asked.options) != 2 || asked.options[0].HasPrice || *asked.options[1] != want {
		t.Fatalf("it is %+v", asked)
	}
}

// T22 and every request of a tool: its words have what a screen would not show written out and what a language spells
// with kept. An answer is sent as it was offered, whatever is shown for it.
func TestSidecarRunRequestWordsAreSafe(t *testing.T) {
	const persian = "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"
	asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{
		Id: "1", Method: sidecar.HarnessUiDisclosure, Title: "Read\u200b this\n" + persian, Message: "One\ntwo\u202e " + persian,
	})
	if asked == nil || asked.title != `Read\u{200B} this `+persian || asked.message != "One\ntwo\\u{202E} "+persian {
		t.Fatalf("a disclosure is %+v", asked)
	}
	options := []string{"yes\u202e", "yes", "yes\nno", persian}
	asked = sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{Id: "1", Method: sidecar.HarnessUiSelect, Options: options})
	if asked == nil || len(asked.options) != len(options) {
		t.Fatalf("the options are %+v", asked)
	}
	for i, label := range []string{`yes\u{202E}`, "yes", `yes\u{000A}no`, persian} {
		if option := asked.options[i]; option.Label != label || option.Option != options[i] {
			t.Errorf("%+q is shown as %+q and sent as %+q", options[i], option.Label, option.Option)
		}
	}
}

// A request that a view could not show is not one to answer.
func TestSidecarRunRequestThatNoViewCanAnswer(t *testing.T) {
	for name, request := range map[string]*sidecar.HarnessUiRequest{
		"none":            nil,
		"no id":           {Method: sidecar.HarnessUiConfirm},
		"another kind":    {Id: "1", Method: "draw"},
		"an empty option": {Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{""}},
		"a blank option":  {Id: "1", Method: sidecar.HarnessUiSelect, Options: []string{" \n"}},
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
