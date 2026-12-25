//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"github.com/urnetwork/sidecar"
)

// A publish, as an approval's Action names it.
const sidecarActionPublish = "publish"

// The person's check for a publish on another device (T77), named to them as the
// approval of one is.
func sidecarGoAppsCheckOf(owner *Sidecar) sidecar.SidecarPresenceCheck {
	return sidecarActCheckOf(owner.presenceSigner, SidecarPresenceActApprove, sidecarActionPublish)
}
