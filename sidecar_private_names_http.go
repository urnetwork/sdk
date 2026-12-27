//go:build !ios_extension && sidecar_http && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The HTTP build has no links of its own to the network's devices.
func bindAppPrivateNames(_ context.Context, _ *sidecar.Sidecar) func() {
	return func() {}
}
