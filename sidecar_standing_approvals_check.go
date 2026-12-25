//go:build !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The person's check for taking a device's access back, which the network's log keeps.
func sidecarStandingCheckOf(ctx context.Context, owner *Sidecar) sidecar.SidecarPresenceCheck {
	return sidecarPresenceCheckOf(owner.presenceSigner)
}
