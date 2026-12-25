//go:build !ios_extension && !sidecar_http && !js

package sdk

import "github.com/urnetwork/sidecar"

// The page of a device that waits to be let in, for the person signed in to api. Close it with the page.
func (self *Sidecar) OpenWaitingViewController(api *Api) *SidecarWaitingViewController {
	var source sidecarWaitingSource = &sidecarWaitingCoreSource{owner: self}
	if _, remote := self.backends(); remote != nil {
		source = &sidecarWaitingDaemonSource{owner: self, remote: remote}
	}
	return newSidecarWaitingViewController(self.ctx, source, newSidecarAccountRowsMember(api), defaultSidecarWaitingSettings())
}

// Whether this device is set up and can't tell yet where it stands. A daemon's is as of its last status.
func (self *Sidecar) logUnread() bool {
	local, remote := self.backends()
	if local == nil {
		row, _ := sidecarNetworkRowOf(remote)
		return row.LogUnread
	}
	return local.StandingUnread()
}

// Whether the page of a device that waits is the one to show, and who can let it in, as far as that is known. A device that
// was let in while it recovers by code needs the code once more, and is SidecarWaitingRemoved where it was removed before
// that. A daemon's is as of its last status.
func (self *Sidecar) waitsToBeLetIn() (waits bool, byId string) {
	local, remote := self.backends()
	if local == nil {
		row, _ := sidecarNetworkRowOf(remote)
		return row.waitsToBeLetIn()
	}
	waiting := local.Waiting()
	return sidecarWaitsToBeLetIn(waiting.State, waiting.Admission, waiting.Recovery != nil)
}

func (self *sidecarControlNetworkStatus) waitsToBeLetIn() (waits bool, byId string) {
	return sidecarWaitsToBeLetIn(sidecar.SidecarWaitState(self.WaitState),
		&sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitter(self.WaitBy)}, self.WaitRecovers)
}

func sidecarWaitsToBeLetIn(state sidecar.SidecarWaitState, admission *sidecar.SidecarStartOverAdmission, recovers bool) (waits bool, byId string) {
	switch state {
	case sidecar.SidecarWaitWaiting:
		return true, sidecarWaitingById(admission)
	case sidecar.SidecarWaitAdmitted:
		return recovers, ""
	case sidecar.SidecarWaitRevoked:
		return recovers, SidecarWaitingRemoved
	}
	return false, ""
}

// Whether a start over kept a device here that can come back.
func sidecarKeepsOldDevice(local *sidecar.Sidecar) bool {
	return len(local.KeptDevices()) != 0
}
