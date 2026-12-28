//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
)

// See sidecarStorageConflictsSource.
func (self *sidecarStorageConflictsCoreSource) follow(ctx context.Context, changed func()) {
	(&sidecarStoragePageSource{owner: self.owner}).follow(ctx, changed)
}

// See sidecarStorageConflictsSource.
func (self *sidecarStorageConflictsCoreSource) count() (int64, bool) {
	here, _ := self.owner.viewBackends()
	if here == nil {
		return 0, false
	}
	return int64(here.StorageStatus().Conflicts), true
}
