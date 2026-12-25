//go:build !ios_extension && !js

package sdk

import (
	"fmt"
	"io/fs"

	"github.com/urnetwork/sidecar"
)

// Opens "Restore from an export", for the person signed in to api. It works before this device is in its network. Where a
// daemon has the store it says that nothing can be restored here: `ur storage restore` is the way there.
func (self *Sidecar) OpenStorageRestoreViewController(api *Api) *SidecarStorageRestoreViewController {
	return newSidecarStorageRestoreViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarStorageRestoreCoreSource{owner: self, folderOf: self.pickedStorageFolder},
		defaultSidecarViewSettings(),
	)
}

// The folder that the person picked, named as the app's Export names one.
func (self *Sidecar) pickedStorageFolder(dir string) (sidecar.StorageFolder, error) {
	storage := self.Storage()
	if storage == nil {
		return nil, errSidecarViewUnavailable
	}
	storage.stateLock.Lock()
	folders := storage.folders
	storage.stateLock.Unlock()
	folder, err := sidecarStorageLocalFolderOf(dir, folders)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", fs.ErrPermission, err)
	}
	return folder, nil
}
