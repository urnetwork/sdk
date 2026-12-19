//go:build !ios_extension && !js

// Installs the dedicated route only on an in-process app backend.
package sdk

import (
	"context"

	"github.com/urnetwork/sdk/internal/modelexit"
	"github.com/urnetwork/sidecar"
)

// Bind lifetime to this instance of the app's core.
func installSidecarModelExits(ctx context.Context, local *sidecar.Sidecar) error {
	return modelexit.Install(ctx, local)
}
