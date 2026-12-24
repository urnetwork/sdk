//go:build !ios_extension && !js

package sdk

// ModelSwitchCost (DESIGN-SECOND-PASS.md entry 25 §50.6, D-CACHE-29; CACHE-24's sdk half): what a person's switch of
// model costs the run's cache, which the app shows before SetModel applies it, in process and over the daemon.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A priced model beside the test router's: input at $2 a million tokens, cached input at $0.20.
const sidecarHarnessTestPricedModel = "chutes-kimi-3-high"

// The test router's catalog with the priced model added.
func sidecarHarnessTestPricedCatalog(t *testing.T, router *sidecarHarnessTestRouter) *sidecar.InferCatalog {
	t.Helper()
	priced := &sidecar.InferCatalogEntry{
		Provider: "chutes", Model: "kimi-3", Kind: sidecar.InferCatalogKindTee, Label: sidecar.ComputeLabelA1,
		Efforts: []sidecar.InferEffort{sidecar.InferEffortHigh}, DefaultEffort: sidecar.InferEffortHigh,
		ContextWindow: 128 * 1024, MaxOutput: 32 * 1024, Tools: true, StructuredOutput: true,
		Modalities: []sidecar.InferModality{sidecar.InferModalityText}, License: "MIT",
		Remote: &sidecar.InferRemoteModel{ProviderModelId: "kimi-3", InputNanoUsdPerMillion: 2_000_000_000,
			CachedInputNanoUsdPerMillion: 200_000_000},
	}
	catalog, err := sidecar.NewInferCatalog(append(router.catalog.Entries(), priced), sidecar.DefaultInferSettings())
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

// In process: the cost names the switch's two models, the context written cold and the new model's write of it at its
// input price, the current model's read costing nothing where it lists no price; asking changes nothing, so the next
// call stays on the agent's model; a model the catalog does not name and an agent not open here are refused.
func TestSidecarHarnessModelSwitchCostChangesNothing(t *testing.T) {
	world := newSidecarHarnessTestWorld(t, nil, true)
	world.router.catalog = sidecarHarnessTestPricedCatalog(t, world.router)
	modelsLock := sync.Mutex{}
	models := []string{}
	world.router.refuse = func(request *sidecar.InferRequest) error {
		modelsLock.Lock()
		defer modelsLock.Unlock()
		models = append(models, request.Model)
		return nil
	}
	listener := newSidecarHarnessTestListener()
	sub := world.view.AddListener(listener)
	defer sub.Close()
	agentId, err := world.view.NewAgent(`{"name":"helper","model":"` + sidecarHarnessTestModel + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	world.router.script(sidecarHarnessTestText("Hello."))
	if err := world.view.Prompt(agentId, "Say hello."); err != nil {
		t.Fatal(err)
	}
	listener.until(t, sidecar.HarnessEventAgentSettled)

	answer, err := world.view.ModelSwitchCost(agentId, sidecarHarnessTestPricedModel)
	if err != nil {
		t.Fatal(err)
	}
	cost := &sidecar.HarnessModelSwitchCost{}
	if err := json.Unmarshal([]byte(answer), cost); err != nil {
		t.Fatal(err)
	}
	if cost.From != sidecarHarnessTestModel || cost.To != sidecarHarnessTestPricedModel || cost.ContextTokens <= 0 ||
		cost.WriteNanoUsd != uint64(cost.ContextTokens)*2000 || cost.ReadNanoUsd != 0 {
		t.Fatalf("the switch's cost: %s", answer)
	}

	// agent_settled comes before the run has ended, and until the core keeps a prompt of that moment it refuses it
	if id, err := sidecar.ParseId(agentId); err != nil {
		t.Fatal(err)
	} else if agent, ok := world.harness.Agent(id); !ok {
		t.Fatal("the agent is gone")
	} else if err := agent.WaitForIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	world.router.script(sidecarHarnessTestText("Still here."))
	if err := world.view.Prompt(agentId, "Go on."); err != nil {
		t.Fatal(err)
	}
	listener.until(t, sidecar.HarnessEventAgentSettled)
	modelsLock.Lock()
	for _, model := range models {
		if model == sidecarHarnessTestPricedModel {
			t.Errorf("asking the cost moved a call to %s: %v", model, models)
		}
	}
	modelsLock.Unlock()

	if _, err := world.view.ModelSwitchCost(agentId, "nobody-nothing-high"); err == nil {
		t.Fatal("a model the catalog does not name has a cost")
	}
	if _, err := world.view.ModelSwitchCost(sidecar.NewId().String(), sidecarHarnessTestPricedModel); !errors.Is(err, errSidecarHarnessAgent) {
		t.Fatalf("an agent not open here: %v", err)
	}
}

// A daemon a test answers harness.model_switch for.
type sidecarHarnessModelSwitchTestBackend struct {
	sidecarBackend
	method string
	params *sidecarControlHarnessModelSwitchParams
	reply  *sidecarControlHarnessModelSwitchReply
}

func (self *sidecarHarnessModelSwitchTestBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.method = method
	self.params, _ = params.(*sidecarControlHarnessModelSwitchParams)
	if reply, ok := result.(*sidecarControlHarnessModelSwitchReply); ok {
		*reply = *self.reply
	}
	return nil
}

// Over the daemon: the cost is harness.model_switch's, asked without confirm so nothing changes; a reply with no cost
// is refused rather than shown as free.
func TestSidecarHarnessRemoteModelSwitchCostAsksWithoutConfirm(t *testing.T) {
	backend := &sidecarHarnessModelSwitchTestBackend{reply: &sidecarControlHarnessModelSwitchReply{
		Cost: &sidecar.HarnessModelSwitchCost{From: "a-b-high", To: "c-d-high", ContextTokens: 80_000, CachedPercent: 78,
			WriteNanoUsd: 720_000, ReadNanoUsd: 1_200_000}}}
	view := newSidecarHarnessOver(&sidecarComputeArgs{ctx: t.Context(), remote: backend}, nil, &sidecarHarnessHost{}, nil)
	agentId := sidecar.NewId().String()
	answer, err := view.ModelSwitchCost(agentId, "c-d-high")
	if err != nil {
		t.Fatal(err)
	}
	if backend.method != sidecarControlMethodHarnessModelSwitch || backend.params == nil || backend.params.Agent != agentId ||
		backend.params.Model != "c-d-high" || backend.params.Confirm {
		t.Fatalf("the daemon was asked %s %+v", backend.method, backend.params)
	}
	cost := &sidecar.HarnessModelSwitchCost{}
	if err := json.Unmarshal([]byte(answer), cost); err != nil || cost.ContextTokens != 80_000 || cost.CachedPercent != 78 ||
		cost.WriteNanoUsd != 720_000 {
		t.Fatalf("the cost: %s", answer)
	}
	backend.reply = &sidecarControlHarnessModelSwitchReply{}
	if _, err := view.ModelSwitchCost(agentId, "c-d-high"); !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatalf("a reply with no cost: %v", err)
	}
}
