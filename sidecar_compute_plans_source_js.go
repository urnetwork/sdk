//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_compute_plans_source_js.go -- the plan sheets in a browser: over the
// account's own session (sidecar_compute_plans_source_api.go).

// Opens the plan sheets over this Api alone: on ur.io the account's own sign-in
// is all there is. It ends with the Api.
func (self *Api) OpenSidecarComputePlansViewController() *SidecarComputePlansViewController {
	return newSidecarComputePlansViewController(self.ctx, newSidecarComputePlansApiSource(self.ctx, self), defaultSidecarComputePlansSettings())
}

func newSidecarComputePlansSource(owner *Sidecar, api *Api) sidecarComputePlansSource {
	return newSidecarComputePlansApiSource(owner.ctx, api)
}
