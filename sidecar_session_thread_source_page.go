//go:build js && sidecar_page

package sdk

// sidecar_session_thread_source_page.go -- a thread in ur.io's page Worker, whose
// core has no Harness and no reader of a run's session yet: it opens, and says that
// it is unavailable.

import (
	"context"
)

// See sidecar_session_thread_source.go.
func (self *Sidecar) OpenSessionThreadViewController(api *Api, agentId string, runId string) *SidecarSessionThreadViewController {
	return newSidecarSessionThreadViewController(self.ctx, sidecarThreadNoSource{}, agentId, runId,
		defaultSidecarThreadSettings(), defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), nil)
}

type sidecarThreadNoSource struct{}

var errSidecarThreadUnavailable = &sidecarReadError{state: SidecarReadUnavailable}

func (sidecarThreadNoSource) open(ctx context.Context, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	return nil, nil, errSidecarThreadUnavailable
}

func (sidecarThreadNoSource) events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error) {
	return nil, errSidecarThreadUnavailable
}

func (sidecarThreadNoSource) page(ctx context.Context, request *sidecarThreadRecordRequest) (*sidecarThreadRecordPage, error) {
	return nil, errSidecarThreadUnavailable
}

func (sidecarThreadNoSource) part(ctx context.Context, request *sidecarThreadPartRequest) (*sidecarThreadPart, error) {
	return nil, errSidecarThreadUnavailable
}
