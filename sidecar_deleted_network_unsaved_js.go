//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The changes made here that the storage doesn't have. A browser has no folder that a session works in.
func sidecarCoreUnsavedSessions(ctx context.Context, core *sidecar.Sidecar) (*sidecarUnsavedSessions, error) {
	changeCount, changesUnread := core.UnsavedChangeCount()
	return &sidecarUnsavedSessions{changeCount: changeCount, changesUnread: changesUnread}, nil
}
