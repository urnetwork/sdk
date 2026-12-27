//go:build !js && !sidecar_page

package sdk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// A device whose forwarding directory another device of the process still holds, or that does not open, waits for it in
// pending, which refuses every bridged destination (device_sidecar_forward.go). That is right where forwarding was set
// up. A network without Sidecar has nothing to wait for: its device routes as it always did, from its first packet, and
// takes the directory when it is free.

// Whether forwarding was ever set up in the directory: something is kept in it, or what is there cannot be read.
func (self deviceForwardDirectoryRequest) used() bool {
	entries, err := os.ReadDir(filepath.Join(self.state.path, deviceForwardDirectoryName))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return 0 < len(entries)
}

// The restore of a device that has not got the directory: no bridge where no role was ever set up, in the directory or
// in the device's own posture store; else pending.
func (self *deviceLocalForwardingHost) restoreWithoutDirectory(owner *deviceLocalBridgeOwner) error {
	if records, err := owner.store.List(); err != nil || 0 < len(records) || self.request.used() {
		return owner.holdPendingForwarding()
	}
	owner.waitsPlain = true
	return nil
}
