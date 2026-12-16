//go:build linux

// Linux's, Android's among them: nothing as each file is written, and one syncfs(2) a sync.

package storesync

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// Nothing: Sync's syncfs takes the file's data with the rest of its filesystem's.
func Member(file *os.File) error {
	return nil
}

// Makes every file and rename under directory durable: one syncfs(2) of its filesystem, which takes whatever any
// process wrote there, or sync(2) of every filesystem where the kernel has no syncfs.
func Sync(open func(name string) (*os.File, error), readDir func(name string) ([]os.DirEntry, error), directory string) error {
	file, err := open(directory)
	if err != nil {
		return err
	}
	defer file.Close()
	rawConn, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var syncErr error
	if err := rawConn.Control(func(fd uintptr) {
		for {
			syncErr = unix.Syncfs(int(fd))
			if !errors.Is(syncErr, unix.EINTR) {
				return
			}
		}
	}); err != nil {
		return err
	}
	if errors.Is(syncErr, unix.ENOSYS) {
		unix.Sync()
		return nil
	}
	if syncErr != nil {
		return &os.PathError{Op: "syncfs", Path: file.Name(), Err: syncErr}
	}
	return nil
}
