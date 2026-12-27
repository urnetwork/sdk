//go:build !ios_extension && !js

// Installs the dedicated route only on an in-process app backend.
package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// Bind lifetime to this instance of the app's core.
func installSidecarModelExits(ctx context.Context, local *sidecar.Sidecar) error {
	return sidecar.InstallAppModelExits(ctx, local, sidecardevice.AppLinkBridgeSettings())
}
