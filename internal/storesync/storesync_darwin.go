//go:build darwin

// darwin's, iOS's among them: fsync(2) as each file is written, and one F_FULLFSYNC a sync.

package storesync

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// Hands file's data to the drive: fsync(2), which on darwin leaves it in the drive's cache until an F_FULLFSYNC.
func Member(file *os.File) error {
	return fsync(file)
}

// Makes every file and rename under directory durable: fsync(2) on each directory directly under it, then one
// F_FULLFSYNC of directory, which (*os.File).Sync is on darwin, so the drive's cache is flushed once.
func Sync(open func(name string) (*os.File, error), readDir func(name string) ([]os.DirEntry, error), directory string) error {
	return syncDirectories(open, readDir, directory, fsync, (*os.File).Sync)
}

// fsync(2) on file, retried while interrupted.
func fsync(file *os.File) error {
	rawConn, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var syncErr error
	if err := rawConn.Control(func(fd uintptr) {
		for {
			syncErr = unix.Fsync(int(fd))
			if !errors.Is(syncErr, unix.EINTR) {
				return
			}
		}
	}); err != nil {
		return err
	}
	if syncErr != nil {
		return &os.PathError{Op: "fsync", Path: file.Name(), Err: syncErr}
	}
	return nil
}
