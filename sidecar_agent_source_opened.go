//go:build !ios_extension && !js

package sdk

// sidecar_agent_source_opened.go -- an agent's runs, from the harness that the bot opened on this Sidecar.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func sidecarAgentHistoryOf(owner *Sidecar) func(ctx context.Context, name string) (*sidecar.SessionSizes, []*sidecar.HarnessAgentState, error) {
	return func(ctx context.Context, name string) (*sidecar.SessionSizes, []*sidecar.HarnessAgentState, error) {
		harness := owner.botHarness()
		if harness == nil {
			return nil, nil, errSidecarSessionsNoHarness
		}
		storage, err := harness.storageOf()
		if err != nil {
			return nil, nil, err
		}
		sizes, err := storage.Runs(ctx, &sidecar.SessionSizesFilter{AgentLabel: name})
		if err != nil {
			return nil, nil, err
		}
		return sizes, harness.agentStates(), nil
	}
}
