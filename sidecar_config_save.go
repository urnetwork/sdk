//go:build !ios_extension && !js

// A person's save of what a whole network goes by, and the acts that sign: over the paired daemon each takes a session
// of its own (sidecarCallApart), bounded by CallTimeout of the daemon's own work (sidecar.WithRequestTimeout). Such an
// act may wait with an end of its own, for the person at the daemon's prompt or for a base another device is to sign
// first (DESIGN.md §5.8), and the daemon says so while it does. On the shared session it would hold the app's other calls
// back as long, and a plain bound would tell the person that the daemon does not answer while their act goes on and lands.

package sdk

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// How long remote's daemon may work on one call.
func sidecarCallTimeoutOf(remote sidecarBackend) time.Duration {
	if backend, ok := remote.(*sidecarRemoteBackend); ok {
		return backend.settings.CallTimeout
	}
	return defaultSidecarRemoteSettings().CallTimeout
}

// Sends one such save, which the person confirmed in the app's UI, and decodes its answer into result.
func sidecarConfigSaveApart(ctx context.Context, remote sidecarBackend, method string, params any, result any) error {
	saveCtx, cancel := sidecar.WithRequestTimeout(ctx, nil, sidecarCallTimeoutOf(remote))
	defer cancel()
	return sidecarCallApart(saveCtx, remote, method, params, true, result)
}
