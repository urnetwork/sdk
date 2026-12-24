//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// None: a page runs nothing on another device.
func sidecarGoAppsCheckOf(owner *Sidecar) sidecar.SidecarPresenceCheck {
	return nil
}
