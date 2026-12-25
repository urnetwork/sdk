//go:build darwin && (!ios || macos) && !ios_extension && !js

package sdk

// sidecar_approvals_unlock_mac.go -- a Mac app asks for the computer's unlock and its
// approval key itself (sidecar_approvals_unlock_app.go).

func setSidecarPersonUnlock(host SidecarPersonUnlock) {
	sidecarAppUnlockAsker.set(host)
}

// How a Mac app approves what its own agent asks; nil for a phone's class, which a test on
// a Mac opens too.
func (self *Sidecar) approvalUnlocker() sidecarApprovalUnlocker {
	if self.hostClass == nil || self.hostClass.foregroundOnly {
		return nil
	}
	return &sidecarAppUnlocker{owner: self}
}
