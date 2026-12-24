//go:build !js && !ios_extension

package sdk

// sidecar_harness_save_native.go -- see sidecar_harness_save_page.go.

import "github.com/urnetwork/sidecar"

// A save the person confirmed in the app.
func (self *Sidecar) harnessSaveArgs() *sidecar.MemberHarnessConfigUpdateArgs {
	return &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}
}
