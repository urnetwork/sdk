//go:build !ios_extension && (sidecar_http || js) && !sidecar_page

// Only an enrolled native host can accept a private dialog.
package sdk

import "context"

// The Go host on HTTP-only builds has no input capability.
type sidecarInputDialogs struct{}

// These bindings never acquire an input source.
func newSidecarInputDialogs(context.Context, SidecarPresenceSigner, bool) *sidecarInputDialogs {
	return nil
}

// No private controller on unsupported bindings.
type SidecarHumanInputViewController struct {
	ViewController
}

// Unsupported platforms cannot collect human-only input.
func (self *viewControllerManager) OpenSidecarHumanInputViewController(owner *Sidecar) *SidecarHumanInputViewController {
	return nil
}
