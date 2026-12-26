//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The changes made here that the storage doesn't have. A browser has no folder that a session works in.
func sidecarCoreUnsavedSessions(ctx context.Context, core *sidecar.Sidecar) (*sidecarUnsavedSessions, error) {
	unsaved := &sidecarUnsavedSessions{}
	changes, err := core.UnsavedChanges()
	if unsaved.changesUnread = err != nil; err == nil {
		unsaved.changeCount = len(changes) + max(0, core.StorageStatus().Queued)
	}
	return unsaved, nil
}
