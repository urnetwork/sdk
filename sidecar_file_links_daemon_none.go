//go:build !ios_extension && !js && ((ios && !macos) || android)

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A phone stands on no daemon.
func sidecarDaemonGetFileLink(ctx context.Context, settings *SidecarSettings, link *sidecar.ShareLink, path string, progress func(byteCount int64, size int64)) error {
	return errSidecarRemoteOffline
}
