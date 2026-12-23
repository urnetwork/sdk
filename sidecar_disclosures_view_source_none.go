//go:build !ios_extension && ((sidecar_http && !js) || (js && sidecar_page))

package sdk

// sidecar_disclosures_view_source_none.go -- a build with no core of its own has
// no disclosures to acknowledge.

import (
	"context"
)

// Opens Disclosures.
func (self *Sidecar) OpenDisclosuresViewController(api *Api) *SidecarDisclosuresViewController {
	return newSidecarDisclosuresViewController(self.ctx, nil, sidecarDisclosuresNoSource{}, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

type sidecarDisclosuresNoSource struct{}

func (self sidecarDisclosuresNoSource) follow(ctx context.Context, changed func()) {
}

func (self sidecarDisclosuresNoSource) read(ctx context.Context, groupId string) (*sidecarDisclosureRead, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarDisclosuresNoSource) opened(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error {
	return errSidecarViewUnavailable
}

func (self sidecarDisclosuresNoSource) acknowledge(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error {
	return errSidecarViewUnavailable
}
