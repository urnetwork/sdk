//go:build !ios_extension && !js

package sdk

// sidecar_support_files_app.go -- the files of a message to support where the app has
// a disk: its own copies of what the person chose, named by their place beneath the
// file root (sidecar_support_message.go).

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/urnetwork/sidecar"
)

// A message with these files, each checked as it is added.
func (self *sidecarSupportCoreSource) messageWith(root string, files []SidecarSupportFile) (*SidecarSupportMessage, error) {
	message := self.support.NewMessage()
	if len(files) == 0 {
		return message, nil
	}
	if err := message.SetFileRoot(root); err != nil {
		return nil, err
	}
	for _, file := range files {
		if err := message.AddFile(file.Name, file.Path); err != nil {
			return nil, sidecarSupportReadError(err)
		}
	}
	return message, nil
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) checkFile(ctx context.Context, root string, files []SidecarSupportFile, file SidecarSupportFile) (SidecarSupportFile, error) {
	if _, err := self.messageWith(root, append(slices.Clone(files), file)); err != nil {
		return file, err
	}
	place, _ := sidecarSupportFilePlace(root, file.Path)
	info, err := os.Lstat(filepath.Join(root, place))
	if err != nil {
		return file, err
	}
	file.ByteCount = info.Size()
	return file, nil
}

// The support log's bundle as a new message would carry it.
func (self *SidecarSupport) newMessageBundle(client *sidecar.SupportClient) (*sidecar.SupportLogBundle, error) {
	return self.sidecar.supportLog.bundle()
}
