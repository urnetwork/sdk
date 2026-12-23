//go:build !sidecar_page

package sdk

// local_state_sidecar_available.go — the account whose network last had the
// sidecar service, as the server said (DESIGN-UI.md UI-86). The apps show the
// sidecar's tabs from it while the server can't be reached, across a restart
// (sidecar_shell_view_controller.go). It is account state: a sign-out removes
// it with the rest, and a write after one is dropped (local_state_sign_in.go).

import (
	"os"
	"path/filepath"
)

const sidecarAvailableFileName = ".sidecar_available"

// Whether the last answer stored was a yes, and account's.
func (self *LocalState) getSidecarAvailable(account string) bool {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, sidecarAvailableFileName))
	return err == nil && account != "" && string(data) == account
}

// Stores a yes for account; a no removes whichever is stored.
func (self *LocalState) setSidecarAvailable(account string, available bool) error {
	var data []byte
	if available && account != "" {
		data = []byte(account)
	}
	return self.writeSignedIn(func() error {
		return self.writePreferenceBytesWithLock(sidecarAvailableFileName, data)
	})
}
