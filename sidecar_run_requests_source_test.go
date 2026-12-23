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
