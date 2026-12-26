//go:build !ios_extension && !js

package sdk

// sidecar_storage_conflicts_follow.go -- when the changes that aren't in the storage are read again, over the Sidecar's Storage().

import (
	"context"
)

// See sidecarStorageConflictsSource.
func (self *sidecarStorageConflictsCoreSource) follow(ctx context.Context, changed func()) {
	(&sidecarStorageCoreSource{owner: self.owner}).follow(ctx, changed)
}

// See sidecarStorageConflictsSource.
func (self *sidecarStorageConflictsCoreSource) count() (int64, bool) {
	view, _ := (&sidecarStorageCoreSource{owner: self.owner}).now()
	if view == nil || view.Status == nil {
		return 0, false
	}
	return view.Status.ConflictCount, true
}
