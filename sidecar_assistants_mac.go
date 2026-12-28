//go:build darwin && (!ios || macos) && sdk_mobile_bind && !ios_extension && !js && !sidecar_http

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/mcp"
)

// A Mac's app serves the assistants outside URnetwork that the person lets in, by its own Sidecar and by the start, the
// rules and the tools that ur's daemon has on Windows and Linux (owner decisions 1597 and 1648; mcp's outside_own.go).
// Nothing of it is on before the person turns it on at this Mac, it listens on no port of the Mac, and it lasts while the
// app runs. An ur on the same Mac is a device of its own, with an address of its own.
func serveSidecarAssistants(ctx context.Context, local *sidecar.Sidecar, hostClass *sidecarHostClass, settings *sidecar.SidecarSettings) func() {
	if hostClass.foregroundOnly {
		return func() {}
	}
	return mcp.ServeOwnAssistants(ctx, local, settings)
}
