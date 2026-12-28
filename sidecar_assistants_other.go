//go:build !(darwin && (!ios || macos) && sdk_mobile_bind && !sidecar_http) && !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// On Windows and Linux ur's daemon in the app serves the assistants, and a phone serves none (sidecar_assistants_mac.go).
func serveSidecarAssistants(ctx context.Context, local *sidecar.Sidecar, hostClass *sidecarHostClass, settings *sidecar.SidecarSettings) func() {
	return func() {}
}
