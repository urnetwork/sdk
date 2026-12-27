//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// Gives the app's own core the network's private names for calendars and connected services until ctx ends or the answer
// is called. The core's own links reach them, so they answer with the VPN off as well.
func bindAppPrivateNames(ctx context.Context, local *sidecar.Sidecar) func() {
	unbind, err := local.InstallAppServiceOverlay(ctx, &sidecar.AppOverlayLinks{Bridge: sidecardevice.AppLinkBridgeSettings()})
	if err != nil {
		return func() {}
	}
	return unbind
}
