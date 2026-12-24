//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_agent_source_page.go -- an agent's runs, from the core of ur.io's page Worker.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func sidecarAgentHistoryOf(owner *Sidecar) func(ctx context.Context, name string) (*sidecar.SessionSizes, []*sidecar.HarnessAgentState, error) {
	return func(ctx context.Context, name string) (*sidecar.SessionSizes, []*sidecar.HarnessAgentState, error) {
		page, err := sidecarPageHarnessOf(owner)
		if err != nil {
			return nil, nil, errSidecarSessionsNoHarness
		}
		sizes, err := (&sidecarSessionsPageHarness{sidecarPageHarness: page}).sizes(ctx, &sidecar.SessionSizesFilter{AgentLabel: name})
		if err != nil {
			return nil, nil, err
		}
		return sizes, page.harness.AgentStates(ctx), nil
	}
}
