//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// None: a browser has no folder that a session works in.
func sidecarCoreUnsavedSessions(ctx context.Context, core *sidecar.Sidecar) (*sidecarUnsavedSessions, error) {
	return &sidecarUnsavedSessions{}, nil
}
