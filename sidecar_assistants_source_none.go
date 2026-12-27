//go:build !ios_extension && sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_assistants_source_none.go -- a build whose core serves nobody and has no list of what lasts.

import (
	"context"
)

type sidecarAssistantsNoneSource struct{}

// See the other build's.
func (self *Sidecar) OpenAssistantsViewController(api *Api) *SidecarAssistantsViewController {
	return newSidecarAssistantsViewController(self.ctx, sidecarAssistantsNoneSource{}, newSidecarViewMember(self, api), defaultSidecarViewSettings())
}

func (self sidecarAssistantsNoneSource) follow(changed func()) Sub { return newSub(func() {}) }

func (self sidecarAssistantsNoneSource) read(ctx context.Context) (*sidecarAssistantsReading, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarAssistantsNoneSource) turn(ctx context.Context, actId string) (string, error) {
	return SidecarAssistantsNoticeRefused, nil
}

func (self sidecarAssistantsNoneSource) remove(ctx context.Context, key string) (string, error) {
	return SidecarStandingOutcomeDevice, nil
}

func (self sidecarAssistantsNoneSource) turnCloud(ctx context.Context, key string, actId string) (string, error) {
	return SidecarAssistantsNoticeRefused, nil
}
