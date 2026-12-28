//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_page_folder.go -- the export that a person gives back to ur.io's page, as
// the folder that the core checks it in (sidecar's storage_folder.go). Its files
// stay the browser's: nothing of them is copied here, and they are read as the core
// asks. One is held at a time, by a name made as a picked file's is.

import (
	"io"

	"github.com/urnetwork/sidecar"
)

// It reads nothing once another took its place, its view closed or the files ended.
type sidecarPageFolder struct {
	files  *sidecarPageFiles
	name   string
	folder sidecar.StorageFolder
	// the view it goes with, nil for one that no view opened yet. Guarded by the
	// holder's lock
	view *sidecarPageViewFiles
}

var _ sidecar.StorageFolder = (*sidecarPageFolder)(nil)

// Holds folder in place of the one before it, and answers its name.
func (self *sidecarPageFiles) addFolder(folder sidecar.StorageFolder) (string, error) {
	name, err := newSidecarPageFileName()
	if err != nil {
		return "", err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return "", errSidecarPageFile
	}
	self.folder = &sidecarPageFolder{files: self, name: name, folder: folder}
	return name, nil
}

// The folder of name, which is this view's from then on. The view may open it again.
func (self *sidecarPageViewFiles) openFolder(name string) (sidecar.StorageFolder, error) {
	self.files.stateLock.Lock()
	defer self.files.stateLock.Unlock()
	folder := self.files.folder
	if self.closed || folder == nil || folder.name != name || folder.view != nil && folder.view != self {
		return nil, errSidecarPageFile
	}
	folder.view = self
	return folder, nil
}

func (self *sidecarPageFolder) stands() error {
	self.files.stateLock.Lock()
	defer self.files.stateLock.Unlock()
	if self.files.folder != self {
		return errSidecarPageFile
	}
	return nil
}

// Refused: what the person picked is read, never written.
func (self *sidecarPageFolder) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	return nil, errSidecarPageFile
}

func (self *sidecarPageFolder) OpenFile(name string) (io.ReadCloser, int64, error) {
	if err := self.stands(); err != nil {
		return nil, 0, err
	}
	return self.folder.OpenFile(name)
}

func (self *sidecarPageFolder) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	if err := self.stands(); err != nil {
		return err
	}
	return self.folder.ListFiles(prefix, visit)
}
