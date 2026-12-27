//go:build !ios_extension && !sidecar_http && !js

package sdk

// Opens against the selected network, independently of the VPN's session.
func (self *viewControllerManager) OpenSidecarPrivacyViewController(owner *Sidecar) *SidecarPrivacyViewController {
	if owner == nil {
		return nil
	}
	view := owner.OpenPrivacyViewController()
	if view != nil {
		self.openViewController(view)
	}
	return view
}
