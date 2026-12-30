//go:build !ios_extension && !js && sidecar_http

package sdk

// The skills of the http leg, which has none.
func newSidecarSkillLibrarySource(owner *Sidecar, api *Api) sidecarSkillLibraryAllSource {
	return sidecarSkillLibraryNoSource{sidecarViewMember: newSidecarViewMember(owner, api)}
}
