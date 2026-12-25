//go:build js && wasm && sidecar_page

// The storage that other people left in this browser (owner decision 1255). Each person of a network has stores of their
// own here (store_opfs.go), and signing out of ur.io alone leaves them whole. Whoever is signed in sees how much each of
// the others takes and when it was written last, so that the page can say what fills the browser:
//
//	no name  the answer says neither whose it is nor of which network, and has no id
//	no act   nobody deletes it from here. Its own person does after signing in, with the sign-out that removes this
//	         browser. Clearing the site's data deletes everything here, also what the person signed in now has
//
// Only the files' names, sizes and dates are read, and no file's bytes.

package main

import (
	"errors"
	"io"
	"io/fs"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

// What one other person has in this browser.
type pageLeftStorage struct {
	ByteCount int64 `json:"byte_count"`
	// when one of its files was written last, in ms since the epoch
	LastUsedAtMillis int64 `json:"last_used_at_millis"`
}

type pageLeftStorages struct {
	Storages []*pageLeftStorage `json:"storages"`
	// some of it couldn't be read, so there is more than Storages says
	Partial bool `json:"partial"`
}

// What everybody but the instance has here: none where this browser can hold none.
func (self *opfsFs) LeftStorages() (*pageLeftStorages, error) {
	left := &pageLeftStorages{Storages: []*pageLeftStorage{}}
	top, err := opfsTop()
	if err == nil {
		top, err = awaitBrowser(top, "getDirectoryHandle", opfsStoreDirectoryName)
		err = opfsError(err)
	}
	if errors.Is(err, fs.ErrNotExist) || opfsHoldsNone(err) {
		return left, nil
	}
	if err != nil {
		return nil, err
	}
	names, _, err := opfsNames(top)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if name == self.instance {
			continue
		}
		storage := &pageLeftStorage{}
		directory, err := awaitBrowser(top, "getDirectoryHandle", name)
		if err == nil {
			err = storage.add(directory, &left.Partial)
		}
		if err = opfsError(err); err != nil && !errors.Is(err, fs.ErrNotExist) {
			left.Partial = true
		}
		if 0 < storage.ByteCount {
			left.Storages = append(left.Storages, storage)
		}
	}
	return left, nil
}

// Counts the files under directory. One that goes meanwhile isn't there, and one that can't be read sets partial.
func (self *pageLeftStorage) add(directory js.Value, partial *bool) error {
	directories, files, err := opfsNames(directory)
	if err != nil {
		return err
	}
	for _, name := range files {
		file, err := awaitBrowser(directory, "getFileHandle", name)
		if err == nil {
			file, err = awaitBrowser(file, "getFile")
		}
		if err = opfsError(err); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			*partial = true
			continue
		}
		self.ByteCount += opfsByteCount(file.Get("size"))
		self.LastUsedAtMillis = max(self.LastUsedAtMillis, opfsByteCount(file.Get("lastModified")))
	}
	for _, name := range directories {
		below, err := awaitBrowser(directory, "getDirectoryHandle", name)
		if err == nil {
			err = self.add(below, partial)
		}
		if err = opfsError(err); err != nil && !errors.Is(err, fs.ErrNotExist) {
			*partial = true
		}
	}
	return nil
}

// The names in directory: its directories, and its files.
func opfsNames(directory js.Value) (directories []string, files []string, err error) {
	entries, err := callBrowser(directory, "entries")
	if err != nil {
		return nil, nil, opfsError(err)
	}
	reading := &opfsDirectory{names: entries}
	for {
		found, err := reading.Next(64)
		if errors.Is(err, io.EOF) {
			return directories, files, nil
		}
		if err != nil {
			return nil, nil, err
		}
		for _, entry := range found {
			if entry.Kind == sidecar.StorageFileDirectory {
				directories = append(directories, entry.Name)
			} else {
				files = append(files, entry.Name)
			}
		}
	}
}
