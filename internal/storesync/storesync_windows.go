//go:build windows

// Windows': FlushFileBuffers as each file is written, and nothing a sync.

package storesync

import (
	"os"
)

// FlushFileBuffers, which (*os.File).Sync is on Windows: the file is durable before its rename.
func Member(file *os.File) error {
	return file.Sync()
}

// Nothing: each file was flushed as it was written (Member), and Windows directories are not flushed here.
func Sync(open func(name string) (*os.File, error), readDir func(name string) ([]os.DirEntry, error), directory string) error {
	return nil
}
