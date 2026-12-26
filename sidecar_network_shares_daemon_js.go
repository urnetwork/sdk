//go:build !ios_extension && js && sidecar_page

package sdk

// ur.io's page has the member's core in itself, and no daemon.
func sidecarNetworkSharesDaemonOf(sidecarBackend) sidecarNetworkSharesDaemon {
	return nil
}
