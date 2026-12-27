//go:build !ios_extension && js && sidecar_page

package sdk

// ur.io's page Worker has the core in its own process, and no daemon.
func newSidecarThreadDaemon() sidecarThreadDaemon {
	return nil
}
