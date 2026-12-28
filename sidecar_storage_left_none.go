//go:build !ios_extension && js && !sidecar_page

package sdk

// A worker without the core moves nothing.
func sidecarStorageLeftOf(err error) *sidecarStorageLeftRepos {
	return nil
}
