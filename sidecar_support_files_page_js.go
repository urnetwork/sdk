//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_support_files_page_js.go -- the files of a message to support in ur.io's
// page, which has no disk: bytes that the page picked (sidecar_page_files.go). Each is
// the message's from its check on, and goes with it: sent, taken off, or closed. No
// browser keeps one.

import (
	"context"
	"io"

	"github.com/urnetwork/sidecar"
)

func (self *sidecarSupportCoreSource) messageWith(root string, files []SidecarSupportFile) (*SidecarSupportMessage, error) {
	message := self.support.NewMessage()
	for index, file := range files {
		if file.held == nil {
			return nil, sidecarSupportReadError(&sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalFileRefused, FileIndex: index})
		}
		message.held = append(message.held, &sidecar.SupportFile{Name: file.Name, Data: file.held.data})
	}
	return message, nil
}

// See sidecarSupportViewSource. file's Path is the name that file_put answered.
func (self *sidecarSupportCoreSource) checkFile(ctx context.Context, root string, files []SidecarSupportFile, file SidecarSupportFile) (SidecarSupportFile, error) {
	input, err := self.owner.pageFiles.open(file.Path)
	if err != nil {
		return file, err
	}
	defer input.Close()
	settings := self.support.fileSettings()
	// one byte past the bound says that there are more
	data, err := io.ReadAll(io.LimitReader(input, settings.FileMaxByteCount+1))
	if err != nil {
		return file, err
	}
	if err := sidecar.SupportCheckFile(&sidecar.SupportFile{Name: file.Name, Data: data}, len(files), settings); err != nil {
		return file, sidecarSupportReadError(err)
	}
	file.Path, file.ByteCount, file.held = "", int64(len(data)), &sidecarSupportHeldFile{data: data}
	return file, nil
}

// See sidecarPageCopySource.
func (self *sidecarSupportCoreSource) claimCopy(path string) {
	self.owner.pageFiles.claim(path)
}

// See sidecarPageCopySource.
func (self *sidecarSupportCoreSource) removeCopy(path string) {
	self.owner.pageFiles.drop(path)
}

// The page's log as a new message would carry it, which its core's support client
// reads: eight kinds of event, and nothing of the person's.
func (self *SidecarSupport) newMessageBundle(client *sidecar.SupportClient) (*sidecar.SupportLogBundle, error) {
	return client.FollowUpBundle(self.ctx(), "")
}
