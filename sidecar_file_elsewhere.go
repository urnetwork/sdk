//go:build !ios_extension && !js

package sdk

// sidecar_file_elsewhere.go -- a copy of a file for another app on this device: the core records that the version left,
// as it does for Export, once the copy stands in the app's folder.

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

func (self *fileViewSidecar) hasElsewhere(folder string) bool { return folder != "" }

func (self *fileViewSidecar) openElsewhere(id string, folder string) (*fileViewCopy, error) {
	place := &fileViewElsewherePlace{folder: folder, valid: self.valid}
	if _, err := self.exportWithHost(id, "open", place); err != nil {
		if place.held != nil {
			place.held.remove()
		}
		return nil, err
	}
	return place.held, nil
}

// The app's folder for copies, in the place of a picker.
type fileViewElsewherePlace struct {
	folder string
	valid  func() bool
	held   *fileViewCopy
}

func (self *fileViewElsewherePlace) Share(fileJson string) (string, error) {
	return "", sidecar.ErrFileExportCanceled
}

func (self *fileViewElsewherePlace) Export(fileJson string) (string, error) {
	var file sidecar.FileExportData
	if err := json.Unmarshal([]byte(fileJson), &file); err != nil {
		return "", err
	}
	if !self.valid() {
		return "", sidecar.ErrFileExportCanceled
	}
	held, err := writeFileElsewhere(self.folder, file.Name, file.Content)
	if err != nil {
		return "", err
	}
	self.held = held
	data, err := json.Marshal(&sidecar.FileDestination{Kind: "folder", Target: "Another app"})
	return string(data), err
}
