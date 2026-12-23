//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_connected_apps_view_source_core.go -- the Connected apps page beside a
// Sidecar, whose ConnectedApps live as long as it does.

func newSidecarConnectedAppsViewSource(owner *Sidecar, api *Api) sidecarConnectedAppsSource {
	return newSidecarConnectedAppsCoreSource(func() (*SidecarConnectedApps, func()) {
		return owner.ConnectedApps(), func() {}
	}, api)
}
