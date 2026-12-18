//go:build !ios_extension && (sidecar_http || js)

// Browser and HTTP-only bindings have no private decision backend.
package sdk

// No controller is created on these builds.
type SidecarPrivacyViewController struct {
	ViewController
}

// Declines without opening the native controls.
func (self *viewControllerManager) OpenSidecarPrivacyViewController(owner *Sidecar) *SidecarPrivacyViewController {
	return nil
}
