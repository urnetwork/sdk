//go:build !ios_extension && sidecar_http && !js

package sdk

// The names of the member's devices: this leg opens no screen of a member's.
type sidecarDeviceNameStore struct{}

func newSidecarDeviceNameStore(owner *Sidecar) *sidecarDeviceNameStore {
	return nil
}

func (self *sidecarDeviceNameStore) reading(read func() ([]*SidecarDevice, error)) ([]*SidecarDevice, error) {
	return read()
}

func (self *sidecarDeviceNameStore) nameOf(deviceId string) string {
	return ""
}
