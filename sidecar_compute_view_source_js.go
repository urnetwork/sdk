//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_compute_view_source_js.go -- the compute balance in a browser: over
// the account's own session (sidecar_compute_view_source_api.go).

func newSidecarComputeViewSource(owner *Sidecar, api *Api) sidecarComputeViewSource {
	return newSidecarComputeViewApiSource(owner.ctx, api)
}

// A page's own acts are over its Api, which tells of them by itself.
func sidecarComputeListenMoved(owner *Sidecar, moved func()) Sub {
	return newSub(func() {})
}
