//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_compute_view_source_js.go -- the compute balance in a browser: over
// the account's own session (sidecar_compute_view_source_api.go).

func newSidecarComputeViewSource(owner *Sidecar, api *Api) sidecarComputeViewSource {
	return newSidecarComputeViewApiSource(owner.ctx, api)
}
