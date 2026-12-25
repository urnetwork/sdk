//go:build !(darwin && (!ios || macos)) && !ios_extension && !js

package sdk

// sidecar_approvals_unlock_other.go -- a phone approves with its own key, and on Windows
// and Linux ur's daemon asks for the computer's unlock: the app's Sidecar asks for none.

func setSidecarPersonUnlock(host SidecarPersonUnlock) {
}

func (self *Sidecar) approvalUnlocker() sidecarApprovalUnlocker {
	return nil
}
