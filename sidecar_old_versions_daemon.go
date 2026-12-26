//go:build !ios_extension && !js

package sdk

// sidecar_old_versions_daemon.go -- the old versions of files over the daemon that has the member's core.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func sidecarOldVersionsDaemonCall(
	ctx context.Context, remote sidecarBackend, method string, confirmed bool, paramsOf func(network string) any,
) (*sidecar.DaemonOldVersionsReply, error) {
	return sidecarDaemonCall[sidecar.DaemonOldVersionsReply](ctx, remote, method, confirmed, paramsOf)
}
