//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_compute_view_source_js.go -- the compute balance in a browser: over
// the account's own session (sidecar_compute_view_source_api.go).

// Opens the balance's page over this Api alone, which it ends with.
func (self *Api) OpenSidecarComputeViewController() *SidecarComputeViewController {
	return newSidecarComputeViewController(self.ctx, newSidecarComputeViewApiSource(self.ctx, self), defaultSidecarComputeViewSettings())
}

func newSidecarComputeViewSource(owner *Sidecar, api *Api) sidecarComputeViewSource {
	return newSidecarComputeViewApiSource(owner.ctx, api)
}
