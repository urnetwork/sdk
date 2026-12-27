//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_storage_pages_js.go -- ur.io's page Worker's half of sidecar_storage_pages_source.go: the picked files that go with
// the page, and the passkey. This browser's own storage comes into the network's by the page program that opens a storage
// (sidecar_storage_move_view_source_js.go's SidecarPageWhole): the core says which one it needs.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

func (self *Sidecar) storagePageFiles() *sidecarStoragePageFiles {
	files := self.pageFiles.ofView()
	return &sidecarStoragePageFiles{open: files.openFolder, letGo: files.close}
}

func (self *Sidecar) storagePages(files *sidecarStoragePageFiles) sidecarStoragePagesBackend {
	return &sidecarStoragePagesCore{owner: self, files: files}
}

func (self *Sidecar) storageCopiesPresence(ctx context.Context) sidecar.SidecarPresenceCheck {
	return self.PagePresenceCheck(ctx)
}
