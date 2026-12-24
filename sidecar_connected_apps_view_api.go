//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_connected_apps_view_api.go -- the Connected apps page of an Api alone.
// ur.io's page Worker has no Api of its own to read, so it does not build this.

import (
	"context"

	"github.com/urnetwork/connect"
)

// The same page on a device where no Sidecar runs: a site that charges the
// person is stopped with their sign-in alone.
func NewSidecarConnectedAppsViewController(api *Api) *SidecarConnectedAppsViewController {
	ctx := context.Background()
	if api != nil {
		ctx = api.ctx
	}
	source, member, end := newSidecarConnectedAppsApiSource(ctx, api)
	self := newSidecarConnectedAppsViewController(ctx, source, member, defaultSidecarConnectedAppsViewSettings())
	context.AfterFunc(self.ctx, func() { connect.HandleError(end) })
	return self
}
