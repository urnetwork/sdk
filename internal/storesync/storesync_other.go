//go:build !darwin && !linux && !windows

// Every other platform's: fsync(2) as each file is written, and on each directory a sync.

package storesync

import (
	"os"
)

// fsync(2), which (*os.File).Sync is here: the file is durable before its rename.
func Member(file *os.File) error {
	return file.Sync()
}

// fsync(2) on each directory directly under directory and on its own, so each rename is durable.
func Sync(open func(name string) (*os.File, error), readDir func(name string) ([]os.DirEntry, error), directory string) error {
	return syncDirectories(open, readDir, directory, (*os.File).Sync, (*os.File).Sync)
}
