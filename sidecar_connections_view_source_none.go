//go:build !ios_extension && sidecar_http && !js

package sdk

// sidecar_connections_view_source_none.go -- a build with no core of its own
// keeps no connections.

import (
	"context"
)

// Opens Connected services.
func (self *Sidecar) OpenConnectionsViewController(api *Api) *SidecarConnectionsViewController {
	return newSidecarConnectionsViewController(self.ctx, nil, self.connectionsSourceOf(nil), defaultSidecarViewSettings(), defaultSidecarListSettings())
}

func (self *Sidecar) connectionsSourceOf(member sidecarViewMember) sidecarConnectionsViewSource {
	return sidecarConnectionsNoSource{}
}

type sidecarConnectionsNoSource struct{}

func (self sidecarConnectionsNoSource) connections(ctx context.Context) ([]*sidecarConnection, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) services(ctx context.Context) ([]*SidecarConnectService, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) listenServices(changed func()) Sub { return nil }

func (self *Sidecar) connectionReplaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) replaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	return nil, errSidecarViewUnavailable
}

func (self sidecarConnectionsNoSource) followReplaces(ctx context.Context, changed func()) {}

func (self sidecarConnectionsNoSource) dismissReplace(ctx context.Context, key string) (*sidecarConnectionEnd, error) {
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
