//go:build sidecar_alone

package main

// folders.go -- a phone's documents, whose folders have no path: the person picks one, and the app reaches it through the
// system by the name it was given. android DocumentFolders.kt, over Android's document provider.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/urnetwork/sdk"
)

// What such a name begins with.
const documentTree = "content://picked"

const documentRefused = -1

type documentFolders struct{}

func (self documentFolders) path(dir string, name string) string {
	return filepath.Join(strings.TrimPrefix(dir, documentTree), filepath.FromSlash(name))
}

// The descriptor of an open file, which goes to the sdk.
func (self documentFolders) handOver(file *os.File, err error) int32 {
	if err != nil {
		return documentRefused
	}
	defer file.Close()
	descriptor, err := syscall.Dup(int(file.Fd()))
	if err != nil {
		return documentRefused
	}
	return int32(descriptor)
}

func (self documentFolders) answer(err error) int32 {
	if err != nil {
		return documentRefused
	}
	return 0
}

func (self documentFolders) CreateFile(dir string, name string) int32 {
	path := self.path(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return documentRefused
	}
	return self.handOver(os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600))
}

func (self documentFolders) OpenFile(dir string, name string) int32 {
	return self.handOver(os.Open(self.path(dir, name)))
}

func (self documentFolders) ListFiles(dir string) *sdk.StringList {
	names, root := sdk.NewStringList(), self.path(dir, "")
	filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if name, err := filepath.Rel(root, path); err == nil {
				names.Add(filepath.ToSlash(name))
			}
		}
		return nil
	})
	return names
}

func (self documentFolders) RenameFile(dir string, from string, to string) int32 {
	return self.answer(os.Rename(self.path(dir, from), self.path(dir, to)))
}

func (self documentFolders) RemoveFile(dir string, name string) int32 {
	err := os.Remove(self.path(dir, name))
	if os.IsNotExist(err) {
		err = nil
	}
	return self.answer(err)
}
