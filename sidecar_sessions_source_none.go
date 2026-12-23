//go:build !ios_extension && js && sidecar_page

package sdk

// The sessions where no harness runs: the bot's harness is a device's, and this build has none to ask.

import (
	"context"
)

type sidecarSessionsNoSource struct{}

func newSidecarSessionsSource(owner *Sidecar, member sidecarViewMember) sidecarSessionsSource {
	return sidecarSessionsNoSource{}
}

var errSidecarSessionsNoSource = &sidecarReadError{state: SidecarReadUnavailable}

func (self sidecarSessionsNoSource) read(ctx context.Context) (*sidecarSessionsRead, error) {
	return nil, errSidecarSessionsNoSource
}

func (self sidecarSessionsNoSource) agents(ctx context.Context) ([]sidecarSessionAgent, error) {
	return nil, errSidecarSessionsNoSource
}

func (self sidecarSessionsNoSource) search(ctx context.Context, query string) (*sidecarSessionsFound, error) {
	return nil, errSidecarSessionsNoSource
}

func (self sidecarSessionsNoSource) plan(ctx context.Context, runId string, model string) (*sidecarSessionPlan, error) {
	return nil, errSidecarSessionsNoSource
}

func (self sidecarSessionsNoSource) continueRun(ctx context.Context, runId string, model string) (string, error) {
	return "", errSidecarSessionsNoSource
}

func (self sidecarSessionsNoSource) elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error) {
	return nil, errSidecarSessionsNoSource
}

func (self sidecarSessionsNoSource) join(ctx context.Context, harnessId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error) {
	return nil, errSidecarSessionsNoSource
}
