//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_compute_plans_source_js.go -- the plan sheets in a browser: over the
// account's own session (sidecar_compute_plans_source_api.go).

func newSidecarComputePlansSource(owner *Sidecar, api *Api) sidecarComputePlansSource {
	return newSidecarComputePlansApiSource(owner.ctx, api)
}
