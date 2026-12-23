//go:build !ios_extension && ((js && sidecar_page) || (!js && sidecar_http))

package sdk

// sidecar_plan_view_source_none.go -- the plan of a run where the build runs no
// harness: unavailable.

import (
	"context"
)

type sidecarPlanNoSource struct {
	sidecarViewMember
}

// A build with no harness of its own answers "unavailable" in the plan's place.
func (self *Sidecar) OpenRunPlanViewController(api *Api, agentId string, runId string) *SidecarPlanViewController {
	source := &sidecarPlanNoSource{sidecarViewMember: newSidecarViewMember(self, api)}
	return newSidecarPlanViewController(self.ctx, source, agentId, runId, defaultSidecarViewSettings(), defaultSidecarPlanSettings())
}

func (self *sidecarPlanNoSource) follow(told func(encoded []byte)) (Sub, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarPlanNoSource) items(ctx context.Context, goalRevision int64, query []byte) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarPlanNoSource) earlierGoals(ctx context.Context, before int64) ([]byte, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}
