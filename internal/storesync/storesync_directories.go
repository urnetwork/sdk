//go:build !linux && !windows

// The directory walk of the platforms that flush directories one by one: darwin and those without syncfs.

package storesync

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Syncs each directory directly under directory with each, then directory itself with last.
func syncDirectories(
	open func(name string) (*os.File, error),
	readDir func(name string) ([]os.DirEntry, error),
	directory string,
	each func(*os.File) error,
	last func(*os.File) error,
) error {
	entries, err := readDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		err := syncPath(open, filepath.Join(directory, entry.Name()), each)
		// a directory removed since the listing holds nothing left to sync
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return syncPath(open, directory, last)
}

// Opens path and syncs it with sync.
func syncPath(open func(name string) (*os.File, error), path string, sync func(*os.File) error) error {
	file, err := open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return sync(file)
}
