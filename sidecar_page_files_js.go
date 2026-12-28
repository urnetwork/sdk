//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"io"

	"github.com/urnetwork/sidecar"
)

// What refuses a file of the page's.
var (
	ErrPageFileTooLarge = errSidecarPageFileTooLarge
	ErrPageFilesFull    = errSidecarPageFilesFull
	ErrPageFile         = errSidecarPageFile
)

// Copies a file of byteCount that the person picked from input, and answers the
// name that a controller opens it by. It ends with that controller, or with the
// Sidecar.
func (self *Sidecar) AddPageFile(byteCount int64, input io.Reader) (string, error) {
	return self.pageFiles.add(byteCount, input)
}

// Holds the export that the person picked, in place of any before it, and answers
// the name that "Restore from an export" opens it by. Its files are read as they are
// needed.
func (self *Sidecar) AddPageFolder(folder sidecar.StorageFolder) (string, error) {
	return self.pageFiles.addFolder(folder)
}

// The files of the page "Changes that aren't in your storage", which has no folder to save a version in.
func (self *Sidecar) storageConflictFiles() *sidecarPageViewFiles {
	return self.pageFiles.ofView()
}

// The bytes of a file that a controller wrote (written_file), once.
func (self *Sidecar) TakePageFile(name string) ([]byte, error) {
	return self.pageFiles.take(name)
}
