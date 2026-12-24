//go:build !ios_extension && !js && sidecar_http

package sdk

// The Go apps of the http leg, which has none.
func newSidecarGoAppsSource(owner *Sidecar, api *Api) sidecarGoAppsSource {
	return sidecarGoAppsNoSource{sidecarViewMember: newSidecarViewMember(owner, api)}
}
