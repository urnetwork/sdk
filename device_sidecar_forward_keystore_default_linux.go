//go:build linux && !android && !sidecar_page

package sdk

// The daemon's files are its own user's alone.
const deviceForwardSealsFiles = true

func sealDeviceForwardFile(value []byte, name []byte) ([]byte, error) { return value, nil }

func openDeviceForwardFile(sealed []byte, name []byte) ([]byte, error) { return sealed, nil }
