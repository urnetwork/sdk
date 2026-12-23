//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_connected_apps_view_source_js.go -- the Connected apps page in a browser:
// over the account's own sign-in (sidecar_connected_apps_view_source_api.go).

// The sites of the person signed in to this Api. Close it with the page.
func (self *Api) OpenSidecarConnectedAppsViewController() *SidecarConnectedAppsViewController {
	return newSidecarConnectedAppsViewController(self.ctx, newSidecarConnectedAppsApiSource(self.ctx, self), newSidecarAccountRowsMember(self), defaultSidecarConnectedAppsViewSettings())
}

func newSidecarConnectedAppsViewSource(owner *Sidecar, api *Api) sidecarConnectedAppsSource {
	return newSidecarConnectedAppsApiSource(owner.ctx, api)
}
