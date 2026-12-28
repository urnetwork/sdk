//go:build !(darwin && (!ios || macos)) && !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_human_input_unlock_other.go -- a phone and a browser confirm a private value
// with their own key, and on Windows and Linux ur's daemon asks for the computer's
// unlock (sidecar_human_input_remote.go).

import (
	"github.com/urnetwork/sidecar"
)

// The broker of owner's requests, whose dialogs are these.
func (self *sidecarInputDialogs) newBroker(owner *sidecar.Sidecar) (*sidecar.HumanInput, error) {
	return owner.NewHumanInputDevice(self.prompt, self.check)
}
