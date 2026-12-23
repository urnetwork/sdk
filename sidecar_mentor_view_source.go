//go:build !ios_extension && !js

package sdk

// sidecar_mentor_view_source.go -- the mentors of this device's core or its
// daemon. The member's settings need no open bot; an agent's own needs the bot
// its session is open in.

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/urnetwork/sidecar"
)

type sidecarMentorCoreSource struct {
	sidecarViewMember
	sidecarCoreDisclosures
}

func newSidecarMentorSource(owner *Sidecar, api *Api) sidecarMentorSource {
	return &sidecarMentorCoreSource{
		sidecarViewMember:      newSidecarViewMember(owner, api),
		sidecarCoreDisclosures: sidecarCoreDisclosures{owner: owner},
	}
}

func (self *sidecarMentorCoreSource) agent(ctx context.Context, agentId string) (*sidecarMentorAgent, error) {
	harness := self.owner.botHarness()
	if harness == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	encoded, err := harness.Agents()
	if err != nil {
		return nil, err
	}
	agents := []*sidecarHarnessAgentState{}
	if err := json.Unmarshal([]byte(encoded), &agents); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(agents, func(agent *sidecarHarnessAgentState) bool { return agent != nil && agent.Agent == agentId })
	if i < 0 {
		return nil, nil
	}
	named := slices.IndexFunc(agents, func(agent *sidecarHarnessAgentState) bool {
		return agent != nil && agent.Name == agents[i].Name && agent.Agent != agentId
	})
	if 0 <= named {
		// two of one name: a choice by name would be of both
		return nil, nil
	}
	return &sidecarMentorAgent{name: agents[i].Name, model: agents[i].Model, task: agents[i].Task}, nil
}

func (self *sidecarMentorCoreSource) mentors(ctx context.Context) (*sidecar.HarnessMentors, error) {
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		mentors, err := core.HarnessMentors(ctx)
		if err != nil {
			return nil, sidecarHarnessMemoryError(err)
		}
		return mentors, nil
	case remote != nil:
		return sidecarDaemonCall[sidecar.HarnessMentors](ctx, remote, sidecar.HarnessDaemonMethodMentor, true, func(network string) any {
			return &sidecar.HarnessMentorParams{Network: network, Read: true}
		})
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarMentorCoreSource) picker(ctx context.Context, task string) (*sidecar.InferPicker, error) {
	filter := sidecar.InferModelsFilter{Task: task, All: true}
	core, remote := self.owner.viewBackends()
	var listing *sidecar.InferModelsListing
	var err error
	switch {
	case core != nil:
		pull, _ := core.InferPull()
		listing, err = core.InferModels(ctx, &filter, pull)
	case remote != nil:
		listing, err = sidecarDaemonCall[sidecar.InferModelsListing](ctx, remote, sidecarControlMethodModelsList, false, func(network string) any {
			return &sidecarControlPickerParams{Network: network, InferModelsFilter: filter}
		})
	default:
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	if err != nil {
		return nil, err
	}
	if listing == nil || listing.Picker == nil || listing.Picker.Task != sidecar.PickerTask(task) {
		return nil, errSidecarReview
	}
	return listing.Picker, nil
}

func (self *sidecarMentorCoreSource) setMentor(ctx context.Context, agent string, model string, acknowledged bool) error {
	params := &sidecar.HarnessMentorParams{Agent: agent, Model: model, AcknowledgeLabel: acknowledged}
	core, remote := self.owner.viewBackends()
	switch {
	case core != nil:
		return core.SetHarnessMentor(ctx, params, true)
	case remote != nil:
		_, err := sidecarDaemonCall[json.RawMessage](ctx, remote, sidecar.HarnessDaemonMethodMentor, true, func(network string) any {
			params.Network = network
			return params
		})
		return err
	}
	return &sidecarReadError{state: SidecarReadUnavailable}
}
