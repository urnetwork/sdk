//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// ur.io's page has the member's core in itself, and no daemon.
func sidecarOldVersionsDaemonCall(context.Context, sidecarBackend, string, bool, func(network string) any) (*sidecar.DaemonOldVersionsReply, error) {
	return nil, errSidecarViewUnavailable
}
