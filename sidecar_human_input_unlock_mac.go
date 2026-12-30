//go:build darwin && (!ios || macos) && !ios_extension && !js && !sidecar_http

package sdk

// sidecar_human_input_unlock_mac.go -- a Mac app gives an agent one private value for
// one call with the Mac's own unlock, where the person has no approval key on it
// (DESIGN-COMPUTE 37.15; the core's human_unlock.go).

import (
	"github.com/urnetwork/sidecar"
)

// The broker of owner's requests, whose dialogs are these. A phone's class, which a test on a Mac opens too, has its key
// alone.
func (self *sidecarInputDialogs) newBroker(owner *sidecar.Sidecar) (*sidecar.HumanInput, error) {
	if !self.desktop || sidecarAppUnlockAsker.current() == nil {
		return owner.NewHumanInputDevice(self.prompt, self.check)
	}
	return owner.NewHumanInputDeviceUnlocking(self.prompt, self.check, sidecarAppUnlockDesk())
}
