//go:build !ios_extension && !js

package sdk

// sidecar_bot_run_source.go -- the harness the bot opens on this Sidecar, for the run's controller: its sessions, what
// is sent to them, and the models, the agents and the balance shown beside them.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/urnetwork/sidecar"
)

// See sidecarBotRunSource.
type sidecarBotRunHarnessSource struct {
	owner              *Sidecar
	workspaceDirectory string
	mobile             bool

	stateLock  sync.Mutex
	foreground bool
}

// The bot's run, whose harness it opens where none is. workspaceDirectory is the app's own, where agents on this device
// have their files, and mobile is whether the app is a phone's. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenBotRunViewController(api *Api, workspaceDirectory string, mobile bool) *SidecarBotRunViewController {
	source := &sidecarBotRunHarnessSource{
		owner:              self,
		workspaceDirectory: workspaceDirectory,
		mobile:             mobile,
		foreground:         true,
	}
	return newSidecarBotRunViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarBotRunSettings())
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) open(ctx context.Context) error {
	self.stateLock.Lock()
	foreground := self.foreground
	self.stateLock.Unlock()
	settingsJson, err := json.Marshal(&sidecarHarnessSettings{
		WorkspaceDirectory: self.workspaceDirectory,
		Mobile:             self.mobile,
		Foreground:         &foreground,
	})
	if err != nil {
		return err
	}
	harness, err := self.owner.openBotHarness(string(settingsJson))
	if err != nil {
		return err
	}
	// it may have changed while the harness opened
	self.stateLock.Lock()
	foreground = self.foreground
	self.stateLock.Unlock()
	harness.SetForeground(foreground)
	return nil
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) setForeground(foreground bool) {
	self.stateLock.Lock()
	self.foreground = foreground
	self.stateLock.Unlock()
	if harness := self.owner.botHarness(); harness != nil {
		harness.SetForeground(foreground)
	}
}

func (self *sidecarBotRunHarnessSource) harness() (*SidecarHarness, error) {
	if harness := self.owner.botHarness(); harness != nil {
		return harness, nil
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

type sidecarBotRunModelsListener struct {
	changed func()
}

func (self *sidecarBotRunModelsListener) ModelsChanged() {
	self.changed()
}

type sidecarBotRunAgentsListener struct {
	changed func()
}

func (self *sidecarBotRunAgentsListener) OnThreadMessage(messageJson string) {}

func (self *sidecarBotRunAgentsListener) OnNotification(notificationJson string) {}

func (self *sidecarBotRunAgentsListener) OnAgentsChanged() {
	self.changed()
}

type sidecarBotRunComputeListener struct {
	changed func()
}

func (self *sidecarBotRunComputeListener) OnComputeChanged() {
	self.changed()
}

// See sidecarBotRunSource. It is told of every session of the harness, without the text that streams.
func (self *sidecarBotRunHarnessSource) follow(ctx context.Context, watch *sidecarBotRunWatch) {
	subs := []Sub{}
	if harness := self.owner.botHarness(); harness != nil {
		subs = append(subs, harness.watchEvents("", false, func(event *sidecar.HarnessEvent) {
			switch event.Type {
			case sidecar.HarnessEventAgentStart, sidecar.HarnessEventAgentEnd, sidecar.HarnessEventMessageEnd, sidecar.HarnessEventCompactionEnd:
				watch.agents()
			case sidecar.HarnessEventAgentSettled:
				watch.agents()
				watch.balance()
			case sidecar.HarnessEventFirstPass:
				runId, withheld := "", false
				if event.Decode("run", &runId) && !(event.Decode("withheld", &withheld) && withheld) {
					watch.firstPass(event.Agent, runId)
				}
			}
		}, watch.agents))
	}
	if models := self.owner.Models(); models != nil {
		subs = append(subs, models.AddListener(&sidecarBotRunModelsListener{changed: watch.models}))
	}
	if agents := self.owner.Agents(); agents != nil {
		// one that isn't enrolled tells nothing, and the harness' own events still come
		subs = append(subs, sidecarListenStarted(ctx, func() (Sub, error) {
			return agents.AddListener(&sidecarBotRunAgentsListener{changed: watch.activity})
		}, watch.activity))
	}
	if compute := self.owner.Compute(); compute != nil {
		subs = append(subs, compute.AddListener(&sidecarBotRunComputeListener{changed: watch.balance}))
	}
	<-ctx.Done()
	for _, sub := range subs {
		sub.Close()
	}
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) agents(ctx context.Context) ([]*sidecarBotRunAgent, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	return sidecarBotRunAgentsOf(harness.agentStates()), nil
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) models(ctx context.Context) (*sidecarBotRunModels, error) {
	settingsJson, err := self.owner.Models().Settings()
	if err != nil {
		return nil, err
	}
	catalogJson, err := self.owner.Models().Catalog()
	if err != nil {
		return nil, err
	}
	settings := &sidecar.InferModelsSettings{}
	listing := &sidecar.InferModelsListing{}
	if err := errors.Join(json.Unmarshal([]byte(settingsJson), settings), json.Unmarshal([]byte(catalogJson), listing)); err != nil {
		return nil, err
	}
	return sidecarBotRunModelsOf(settings, listing), nil
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) activity(ctx context.Context) (*sidecarBotRunActivity, error) {
	listJson, err := self.owner.Agents().List()
	if err != nil {
		return nil, err
	}
	list := &sidecar.AgentList{}
	if err := json.Unmarshal([]byte(listJson), list); err != nil {
		return nil, err
	}
	return sidecarBotRunActivityOf(list, sidecarOpenAgentStates(ctx, self.owner)), nil
}

// The agents that are open in this device's harness, none where it isn't open.
func sidecarOpenAgentStates(ctx context.Context, owner *Sidecar) []*sidecar.HarnessAgentState {
	if harness := owner.botHarness(); harness != nil {
		return harness.agentStates()
	}
	return nil
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) balance(ctx context.Context) (int64, error) {
	answer, err := self.owner.Compute().Balance()
	if err != nil {
		return 0, err
	}
	if refusal := sidecarComputeRemoteRefusal(answer); refusal != nil {
		return 0, &sidecarReadError{id: refusal.Code}
	}
	balance := struct {
		BalanceNanoUsd *int64 `json:"balance_nano_usd"`
	}{}
	if err := json.Unmarshal([]byte(answer), &balance); err != nil {
		return 0, err
	}
	if balance.BalanceNanoUsd == nil {
		return 0, &sidecarReadError{}
	}
	return *balance.BalanceNanoUsd, nil
}

// See sidecarBotRunSource. The card is the one of exactly this run, and one that was reviewed has been seen.
func (self *sidecarBotRunHarnessSource) firstPass(ctx context.Context, agentId string, runId string) (bool, error) {
	harness, err := self.harness()
	if err != nil {
		return false, err
	}
	card, err := harness.runCardOf(&sidecar.HarnessDeadlineParams{Agent: agentId, Card: true})
	if err != nil {
		return false, err
	}
	return sidecarBotFirstPassReady(card, runId), nil
}

// What a write that failed says of itself. The daemon's refusal is its answer, and a call that never left was not made:
// after anything else it may have been.
func sidecarBotWriteError(harness *SidecarHarness, err error) error {
	var refusal *sidecarControlError
	if err == nil || harness.harness != nil || errors.As(err, &refusal) || errors.Is(err, errSidecarRemoteNotSent) {
		return err
	}
	if errors.Is(err, errSidecarHarnessAgent) || errors.Is(err, errSidecarHarnessRequest) {
		return err
	}
	return errSidecarBotRunUnsure
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) start(ctx context.Context, spec *sidecarBotRunSpec, text string) (string, error) {
	harness, err := self.harness()
	if err != nil {
		return "", err
	}
	specJson, err := json.Marshal(&sidecarHarnessAgentSpec{
		Task:          spec.task,
		FirstWords:    sidecarBotFirstWords(text),
		SingleAttempt: spec.singleAttempt,
		Fallback:      strings.TrimSpace(spec.fallback),
		Model:         spec.model,
	})
	if err != nil {
		return "", err
	}
	agentId, err := harness.NewAgent(string(specJson))
	if err != nil {
		return "", sidecarBotWriteError(harness, err)
	}
	return agentId, sidecarBotWriteError(harness, harness.Prompt(agentId, text))
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) send(ctx context.Context, agentId string, mode string, text string) error {
	harness, err := self.harness()
	if err != nil {
		return err
	}
	switch mode {
	case SidecarBotSendSteer:
		err = harness.Steer(agentId, text)
	case SidecarBotSendQueue:
		err = harness.FollowUp(agentId, text)
	default:
		err = harness.Prompt(agentId, text)
	}
	return sidecarBotWriteError(harness, err)
}

// See sidecarBotRunSource. The run's own end says that it stopped; an error, that the stop did not reach it.
func (self *sidecarBotRunHarnessSource) stop(ctx context.Context, agentId string) error {
	harness, err := self.harness()
	if err != nil {
		return err
	}
	return harness.abort(agentId)
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) switchCost(ctx context.Context, agentId string, model string) (*sidecarBotRunSwitch, error) {
	harness, err := self.harness()
	if err != nil {
		return nil, err
	}
	costJson, err := harness.ModelSwitchCost(agentId, model)
	if err != nil {
		return nil, err
	}
	cost := &sidecar.HarnessModelSwitchCost{}
	if err := json.Unmarshal([]byte(costJson), cost); err != nil {
		return nil, err
	}
	return sidecarBotSwitchOf(cost)
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) setModel(ctx context.Context, agentId string, model string) error {
	harness, err := self.harness()
	if err != nil {
		return err
	}
	return harness.SetModel(agentId, model)
}

// See sidecarBotRunSource.
func (self *sidecarBotRunHarnessSource) compact(ctx context.Context, agentId string, focus string) error {
	harness, err := self.harness()
	if err != nil {
		return err
	}
	return harness.Compact(agentId, focus)
}
