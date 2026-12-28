//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The remote backend's harness wire against ur daemon's own (the root's harness_daemon.go, which builds on desktop legs
// alone, as this file does): the method names and modes are the daemon's, every params SidecarHarness sends decodes
// whole into the daemon's params, which it reads strictly, and the daemon's replies decode into the sdk's.

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Each method name and mode is the daemon's, each params decodes into the daemon's with no field left over, and each
// reply the daemon writes reads back whole.
func TestSidecarHarnessControlWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodHarnessAgent:       sidecar.HarnessDaemonMethodAgent,
		sidecarControlMethodHarnessPrompt:      sidecar.HarnessDaemonMethodPrompt,
		sidecarControlMethodHarnessEvents:      sidecar.HarnessDaemonMethodEvents,
		sidecarControlMethodHarnessRespondUi:   sidecar.HarnessDaemonMethodRespondUi,
		sidecarControlMethodHarnessClose:       sidecar.HarnessDaemonMethodClose,
		sidecarControlMethodHarnessModelSwitch: sidecar.HarnessDaemonMethodModelSwitch,
		sidecarControlMethodHarnessWorkEarlier: sidecar.HarnessDaemonMethodWorkEarlier,
		"harness.compact":                      sidecar.HarnessDaemonMethodCompact,
		sidecarHarnessModePrompt:               sidecar.HarnessPromptModePrompt,
		sidecarHarnessModeSteer:                sidecar.HarnessPromptModeSteer,
		sidecarHarnessModeFollowUp:             sidecar.HarnessPromptModeFollowUp,
		sidecarHarnessModeAbort:                sidecar.HarnessPromptModeAbort,
	} {
		if own != daemon {
			t.Errorf("the sdk sends %s where the daemon takes %s", own, daemon)
		}
	}
	strict := func(label string, value any, into any) {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			t.Errorf("%s's %s does not decode as the other side's: %v", label, data, err)
		}
	}
	agent := &sidecar.HarnessAgentParams{}
	strict("harness.agent", &sidecarControlHarnessAgentParams{Network: "n", Agent: "a", Name: "helper", Model: "m"}, agent)
	spec := &sidecarHarnessAgentSpec{}
	if err := sidecarComputeDecode(`{"model":"m","first_words":"Fix the login","tools":["read"],"instructions":"Only read.","budget":{"run":0.25}}`, spec); err != nil {
		t.Fatal(err)
	}
	narrowed, opened := &sidecar.HarnessAgentParams{}, func() *sidecarControlHarnessAgentParams {
		params, err := spec.remoteParams("n")
		if err != nil {
			t.Fatal(err)
		}
		return params
	}()
	strict("harness.agent", opened, narrowed)
	if !slices.Equal(narrowed.Tools, []string{"read"}) || narrowed.Instructions != "Only read." || narrowed.RunBudgetUsd != "0.25" ||
		narrowed.Name != "" || narrowed.FirstWords != "Fix the login" {
		t.Errorf("the app's agent opens with %+v", narrowed)
	}
	spec.Budget.Day = 1
	if _, err := spec.remoteParams("n"); !errors.Is(err, errSidecarHarnessRequest) {
		t.Errorf("a day's budget, which the daemon does not take, was dropped: %v", err)
	}
	prompt := &sidecar.HarnessPromptParams{}
	strict("harness.prompt", &sidecarControlHarnessPromptParams{Network: "n", Agent: "a", Text: "hi", Mode: sidecarHarnessModeSteer}, prompt)
	events := &sidecar.HarnessEventsParams{}
	strict("harness.events", &sidecarControlHarnessEventsParams{Network: "n", Agent: "a", After: 7, WaitMs: 25, Thread: true}, events)
	confirmed := true
	respond := &sidecar.HarnessRespondUiParams{}
	strict("harness.respond_ui", &sidecarControlHarnessRespondUiParams{Network: "n", Agent: "a",
		Response: &sidecar.HarnessUiResponse{Id: "r", Confirmed: &confirmed}}, respond)
	closing := &sidecar.HarnessCloseParams{}
	strict("harness.close", &sidecarControlHarnessCloseParams{Network: "n", Agent: "a"}, closing)
	if agent.Name != "helper" || prompt.Mode != sidecarHarnessModeSteer || events.After != 7 || respond.Response == nil ||
		respond.Response.Confirmed == nil || !*respond.Response.Confirmed || closing.Agent != "a" {
		t.Errorf("the daemon reads %+v %+v %+v %+v %+v", agent, prompt, events, respond, closing)
	}
	earlier := &sidecar.HarnessWorkEarlierParams{}
	runId := sidecar.NewId()
	strict("harness.work.earlier", &sidecarControlHarnessWorkEarlierParams{Network: "n", Agent: sidecar.NewId(), Run: runId, Before: 3}, earlier)
	if earlier.Run != runId || earlier.Before != 3 {
		t.Errorf("the daemon reads %+v", earlier)
	}
	compact := &sidecar.HarnessCompactParams{}
	strict("harness.compact", &sidecar.HarnessCompactParams{Network: "n", Agent: "a", Instructions: "Keep the totals."}, compact)
	if compact.Agent != "a" || compact.Instructions != "Keep the totals." {
		t.Errorf("the daemon reads %+v", compact)
	}
	modelSwitch := &sidecar.HarnessModelSwitchParams{}
	strict("harness.model_switch", &sidecarControlHarnessModelSwitchParams{Network: "n", Agent: "a", Model: "m", Confirm: true}, modelSwitch)
	if modelSwitch.Agent != "a" || modelSwitch.Model != "m" || !modelSwitch.Confirm {
		t.Errorf("the daemon reads %+v", modelSwitch)
	}
	strict("harness.model_switch's reply", &sidecar.HarnessModelSwitchReply{Cost: &sidecar.HarnessModelSwitchCost{From: "m", To: "n",
		ContextTokens: 80_000}, Switched: true}, &sidecarControlHarnessModelSwitchReply{})
	strict("harness.agent's reply", &sidecar.HarnessAgentReply{Agent: "a", Name: "helper", Run: "r", Model: "m", Created: true},
		&sidecarControlHarnessAgentReply{})
	strict("harness.events' reply", &struct {
		Events []json.RawMessage `json:"events"`
		Next   uint64            `json:"next"`
		Gap    bool              `json:"gap,omitempty"`
		Closed bool              `json:"closed,omitempty"`
	}{Events: []json.RawMessage{json.RawMessage(`{"type":"agent_start"}`)}, Next: 3, Closed: true}, &sidecarControlHarnessEventsReply{})
}
