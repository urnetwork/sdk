//go:build !ios_extension && !sidecar_http && !js

package sdk

import "github.com/urnetwork/sidecar"

// The page of a device that waits to be let in, for the person signed in to api. Close it with the page.
func (self *Sidecar) OpenWaitingViewController(api *Api) *SidecarWaitingViewController {
	return newSidecarWaitingViewController(self.ctx, &sidecarWaitingCoreSource{owner: self}, newSidecarAccountRowsMember(api), defaultSidecarWaitingSettings())
}

// Whether this device is set up and can't tell yet where it stands. A daemon answers for itself.
func (self *Sidecar) logUnread() bool {
	local, _ := self.backends()
	return local != nil && local.StandingUnread()
}

// Whether the page of a device that waits is the one to show, and who can let it in, as far as that is known. A device that
// was let in while it recovers by code needs the code once more, and is SidecarWaitingRemoved where it was removed before
// that. A daemon answers for itself.
func (self *Sidecar) waitsToBeLetIn() (waits bool, byId string) {
	local, _ := self.backends()
	if local == nil {
		return false, ""
	}
	waiting := local.Waiting()
	switch waiting.State {
	case sidecar.SidecarWaitWaiting:
		return true, sidecarWaitingById(waiting.Admission)
	case sidecar.SidecarWaitAdmitted:
		return waiting.Recovery != nil, ""
	case sidecar.SidecarWaitRevoked:
		return waiting.Recovery != nil, SidecarWaitingRemoved
	}
	return false, ""
}

// Whether a start over kept a device here that can come back.
func sidecarKeepsOldDevice(local *sidecar.Sidecar) bool {
	return len(local.KeptDevices()) != 0
}
