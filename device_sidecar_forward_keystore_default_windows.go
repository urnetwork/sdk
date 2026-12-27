//go:build windows && !sidecar_page

package sdk

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DPAPI seals each file under the service's account.
const deviceForwardSealsFiles = true

var errDeviceForwardEmptyFile = errors.New("an empty forwarding key file")

func deviceForwardBlob(value []byte) *windows.DataBlob {
	blob := &windows.DataBlob{Size: uint32(len(value))}
	if 0 < len(value) {
		blob.Data = &value[0]
	}
	return blob
}

// The bytes of an output blob, copied, with the blob freed.
func deviceForwardTakeBlob(blob *windows.DataBlob) []byte {
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(blob.Data)))
	if blob.Size == 0 || blob.Data == nil {
		return []byte{}
	}
	return append([]byte{}, unsafe.Slice(blob.Data, blob.Size)...)
}

func sealDeviceForwardFile(value []byte, name []byte) ([]byte, error) {
	out := &windows.DataBlob{}
	if err := windows.CryptProtectData(deviceForwardBlob(value), nil, deviceForwardBlob(name), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out); err != nil {
		return nil, err
	}
	return deviceForwardTakeBlob(out), nil
}

func openDeviceForwardFile(sealed []byte, name []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return nil, errDeviceForwardEmptyFile
	}
	out := &windows.DataBlob{}
	if err := windows.CryptUnprotectData(deviceForwardBlob(sealed), nil, deviceForwardBlob(name), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, out); err != nil {
		return nil, err
	}
	return deviceForwardTakeBlob(out), nil
}
