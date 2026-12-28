//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_human_input_host.go -- the private dialog (T42) of an app that is the
// sidecar itself: its host asks, and the app's own signer checks the person.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A platform without a signer has no local answering path. desktop says that the app is a computer's, whose own unlock
// may confirm where the person has no approval key there (sidecar_human_input_unlock_mac.go).
func newSidecarInputDialogs(ctx context.Context, signer SidecarPresenceSigner, desktop bool) *sidecarInputDialogs {
	if signer == nil {
		return nil
	}
	self := newSidecarInputDialogsOf(ctx, sidecarActCheckOf(signer, SidecarPresenceActPrivateInput, ""))
	self.desktop = desktop
	if standing, ok := signer.(sidecarStandingSigner); ok {
		self.lost = func() string {
			if statusId, _ := standing.standing(); statusId == SidecarPresenceKeyLost {
				return statusId
			}
			return ""
		}
	}
	return self
}

// An optional native capability.
func (self *sdkSidecarHost) HumanInputFor(owner *sidecar.Sidecar) *sidecar.HumanInput {
	return self.human.inputFor(owner)
}

// Open the device's view of private prompts.
func (self *viewControllerManager) OpenSidecarHumanInputViewController(owner *Sidecar) *SidecarHumanInputViewController {
	if owner == nil {
		return nil
	}
	view := owner.OpenHumanInputViewController()
	if view != nil {
		self.openViewController(view)
	}
	return view
}

// Unsupported apps have no input field, and none answers for another device: a desktop app whose agents run in ur's
// daemon answers for that daemon, on this computer (sidecar_human_input_remote.go).
func (self *Sidecar) OpenHumanInputViewController() *SidecarHumanInputViewController {
	view, _ := traceWithReturn(func() *SidecarHumanInputViewController {
		dialogs := self.inputDialogs()
		if dialogs == nil || dialogs.ctx.Err() != nil {
			return nil
		}
		return newSidecarHumanInputViewController(dialogs)
	})
	return view
}
