//go:build !ios_extension && !sidecar_http && ((js && sidecar_page) || ios || android || sdk_mobile_bind)

package sdk

// The app runs the core itself here, and stands on no daemon.
func newSidecarSkillLibraryDaemon(remote sidecarBackend) sidecarSkillLibraryCore {
	return nil
}
