//go:build !ios_extension && !js && sidecar_http

package sdk

// sidecar_plan_view_source_none.go -- the plan of a run in the sidecar_http build,
// whose core has no Harness: unavailable. ur.io's page has one
// (sidecar_plan_view_source_harness.go).

import (
	"context"
)

type sidecarPlanNoSource struct {
	sidecarViewMember
}

// Opens the plan of a run, which this build answers "unavailable" for.
func (self *Sidecar) OpenRunPlanViewController(api *Api, agentId string, runId string) *SidecarPlanViewController {
	agentId = idTextOf(agentId)
	runId = idTextOf(runId)
	source := &sidecarPlanNoSource{sidecarViewMember: newSidecarViewMember(self, api)}
	return newSidecarPlanViewController(self.ctx, source, agentId, runId, defaultSidecarViewSettings(), defaultSidecarPlanSettings())
}

func (self *sidecarPlanNoSource) follow(told func(encoded []byte, err error)) (Sub, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarPlanNoSource) items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarPlanNoSource) earlierGoals(ctx context.Context, before int64) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}
