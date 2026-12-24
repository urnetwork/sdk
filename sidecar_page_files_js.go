//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"io"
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

// The bytes of a file that a controller wrote (written_file), once.
func (self *Sidecar) TakePageFile(name string) ([]byte, error) {
	return self.pageFiles.take(name)
}
