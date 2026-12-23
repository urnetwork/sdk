//go:build !ios_extension && ((sidecar_http && !js) || (js && sidecar_page))

package sdk

// sidecar_connections_view_source_none.go -- a build whose core keeps no
// connections: a page connects no service (DESIGN-COMPUTE.md §25.5).

import (
	"context"
)

// Opens Connected services.
func (self *Sidecar) OpenConnectionsViewController(api *Api) *SidecarConnectionsViewController {
	return newSidecarConnectionsViewController(self.ctx, nil, sidecarConnectionsNoSource{}, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

type sidecarConnectionsNoSource struct{}

func (self sidecarConnectionsNoSource) connections(ctx context.Context) ([]*sidecarConnection, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) services(ctx context.Context) ([]*SidecarConnectService, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) connects() bool {
	return false
}

func (self sidecarConnectionsNoSource) signIn(ctx context.Context, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) plan(ctx context.Context, row *SidecarConnectionRow) (*sidecarConnectionPlan, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) disconnect(ctx context.Context, plan *sidecarConnectionPlan, anyway bool) (*sidecarConnectionEnd, error) {
	return nil, errSidecarViewUnavailable
}
