//go:build !ios_extension && !js && !sidecar_http

package sdk

// No computer of the service's.
func linuxServiceWritable(folder string) error {
	return nil
}
