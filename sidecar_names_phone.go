//go:build !js && ((ios && !macos) || android || (sdk_mobile_bind && !macos && (!darwin || ios))) && !ios_extension && !sidecar_http

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A phone's Sidecar opens nothing of itself to others (sidecar_names_own.go).
func publishSidecarNames(ctx context.Context, local *sidecar.Sidecar, hostClass *sidecarHostClass, args *sidecar.TlsComponentArgs) {
}

func serveSidecarShares(ctx context.Context, local *sidecar.Sidecar, hostClass *sidecarHostClass) {
}
