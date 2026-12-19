//go:build !ios_extension && sidecar_http && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The HTTP build has no native enrolled SSH transport.
func bindAppHarnessRoster(_ context.Context, _ *sidecar.Sidecar, _ sidecarListenersDevice) func() {
	return func() {}
}
