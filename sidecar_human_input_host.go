//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_human_input_host.go -- the private dialog (T42) of an app that is the
// sidecar itself: its host asks, and the app's own signer checks the person.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A platform without a signer has no local answering path.
func newSidecarInputDialogs(ctx context.Context, signer SidecarPresenceSigner) *sidecarInputDialogs {
	if signer == nil {
		return nil
	}
	self := newSidecarInputDialogsOf(ctx, sidecarActCheckOf(signer, SidecarPresenceActPrivateInput, ""))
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

// Unsupported or paired-only apps never receive a remote input field.
func (self *Sidecar) OpenHumanInputViewController() *SidecarHumanInputViewController {
	view, _ := traceWithReturn(func() *SidecarHumanInputViewController {
		if self.host == nil || self.host.human == nil || self.host.human.ctx.Err() != nil {
			return nil
		}
		return newSidecarHumanInputViewController(self.host.human)
	})
	return view
}
