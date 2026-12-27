//go:build !js && !sidecar_page && (!linux || android) && !windows

package sdk

import "errors"

// The app hands its platform's own key store over (SetForwardKeyStore).
const deviceForwardSealsFiles = false

var errDeviceForwardNoFileStore = errors.New("this platform's forwarding keys live in its own key store")

func sealDeviceForwardFile(value []byte, name []byte) ([]byte, error) {
	return nil, errDeviceForwardNoFileStore
}

func openDeviceForwardFile(sealed []byte, name []byte) ([]byte, error) {
	return nil, errDeviceForwardNoFileStore
}
