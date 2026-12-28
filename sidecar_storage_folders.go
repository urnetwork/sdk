//go:build !ios_extension && !js

// SetStorageFolders and Storage().SetFolders (§18.7's storage hosts; D-SDK-34; QD-1870): the folder the person picked for Export or a restore,
// opened through the app's own seam (an iOS security-scoped folder, an Android document tree), which dir names in the
// app's own terms. With none set, dir is a path the core opens, as on a daemon's host.
//
// The seam as the core's StorageFolder (storage_folder.go), on the local backend: a file being written goes under a
// name no object has, ".part-" and random hex beside its own, through the seam's CreateFile, whose descriptor the core
// owns; its Commit syncs and closes it and renames it over its own name (RenameFile), whole or not at all; an Abort
// removes it (RemoveFile). OpenFile's descriptor gives a file and its size, and ListFiles' paths, each opened once for
// its size, the listing under a directory. RemoveFile makes the folder a StorageFolderRemover, so a killed export
// resumes. A descriptor of -1, or any answer but 0, is the folder's refusal, which the act answers STORAGE_FOLDER.
//
// A remote-mode app's daemon opens folders by path alone: with a seam set, its Export answers STORAGE_FOLDER
// and sends nothing.

package sdk

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What a remote-mode Export answers while a folder seam is set (the file's comment).
const sidecarStorageFoldersRemote = "ur daemon opens an export's folder by its path: name the folder's path"

// A file being written is named this beside its own name until its Commit, as the core's own directory folder names
// it.
const sidecarStorageFolderPartPrefix = ".part-"

// The random bytes of a part's name.
const sidecarStorageFolderPartByteCount = 8

// The app host's folder seam, at each start, whether this device's store is open or not: a restore that stopped keeps the
// store closed, so there is no Storage() then, and it goes on from the folder the person picks all the same
// (OpenStorageRestoreViewController). It is Storage()'s SetFolders too, once there is one. Nil takes dir as a path the core
// opens.
func (self *Sidecar) SetStorageFolders(folders SidecarStorageFolders) {
	trace(func() {
		self.stateLock.Lock()
		self.storageFolders = folders
		storage := self.storage
		self.stateLock.Unlock()
		if storage != nil {
			storage.SetFolders(folders)
		}
	})
}

// The folder the person picked, which dir names as SetStorageFolders' seam takes it, else as an app that set only
// Storage()'s does, else by its path.
func (self *Sidecar) pickedStorageFolder(dir string) (sidecar.StorageFolder, error) {
	self.stateLock.Lock()
	folders := self.storageFolders
	self.stateLock.Unlock()
	if folders == nil {
		if storage := self.Storage(); storage != nil {
			storage.stateLock.Lock()
			folders = storage.folders
			storage.stateLock.Unlock()
		}
	}
	folder, err := sidecarStorageLocalFolderOf(dir, folders)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", fs.ErrPermission, err)
	}
	return folder, nil
}

// The app host's folder seam, at each start: Export writes and the pages that bring an export back read the folder the person picked through it.
// Nil takes dir as a path the core opens. An app sets it through SetStorageFolders, which needs no open store.
func (self *SidecarStorage) SetFolders(folders SidecarStorageFolders) {
	trace(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.folders = folders
	})
}

// The seam's folder dir as the core's.
type sidecarStorageSeamFolder struct {
	folders SidecarStorageFolders
	dir     string
}

// The seam's dir as the core's folder, its every call under trace.
func newSidecarStorageSeamFolder(folders SidecarStorageFolders, dir string) *sidecarStorageSeamFolder {
	return &sidecarStorageSeamFolder{folders: folders, dir: dir}
}

// Whether name is one the core's folders hold: relative, '/' between parts, no part empty, "." or "..", and no
// backslash or NUL.
func sidecarStorageFolderNameValid(name string) bool {
	if name == "" || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// The folder's refusal of what it was asked.
func sidecarStorageFolderRefused(what string) error {
	return fmt.Errorf("%w: the folder refused to %s", fs.ErrPermission, what)
}

// The seam's descriptor as a file the core owns, or nil for a refusal.
func sidecarStorageFolderFile(descriptor int32, name string) *os.File {
	if descriptor < 0 {
		return nil
	}
	return os.NewFile(uintptr(descriptor), name)
}

// A new file at name: see sidecar.StorageFolder.
func (self *sidecarStorageSeamFolder) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	if !sidecarStorageFolderNameValid(name) {
		return nil, fmt.Errorf("%w: a name the folder cannot hold", sidecar.ErrStorageFolderName)
	}
	random := make([]byte, sidecarStorageFolderPartByteCount)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	part := sidecarStorageFolderPartPrefix + hex.EncodeToString(random)
	if directory := path.Dir(name); directory != "." {
		part = directory + "/" + part
	}
	descriptor, err := traceWithReturn(func() int32 {
		return self.folders.CreateFile(self.dir, part)
	})
	file := sidecarStorageFolderFile(descriptor, part)
	if err != nil || file == nil {
		return nil, sidecarStorageFolderRefused("create a file")
	}
	return &sidecarStorageSeamWriter{folder: self, file: file, part: part, name: name}, nil
}

// The file at name and its size: see sidecar.StorageFolder.
func (self *sidecarStorageSeamFolder) OpenFile(name string) (io.ReadCloser, int64, error) {
	if !sidecarStorageFolderNameValid(name) {
		return nil, 0, fmt.Errorf("%w: a name the folder cannot hold", sidecar.ErrStorageFolderName)
	}
	descriptor, err := traceWithReturn(func() int32 {
		return self.folders.OpenFile(self.dir, name)
	})
	file := sidecarStorageFolderFile(descriptor, name)
	if err != nil || file == nil {
		return nil, 0, fs.ErrNotExist
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, 0, err
	}
	return file, info.Size(), nil
}

// Every file under the directory prefix, "" for the whole folder, with its size: see sidecar.StorageFolder.
func (self *sidecarStorageSeamFolder) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	if prefix != "" && !sidecarStorageFolderNameValid(prefix) {
		return fmt.Errorf("%w: a name the folder cannot hold", sidecar.ErrStorageFolderName)
	}
	listed, err := traceWithReturn(func() *StringList {
		return self.folders.ListFiles(self.dir)
	})
	if err != nil {
		return sidecarStorageFolderRefused("list its files")
	}
	if listed == nil {
		return nil
	}
	for _, name := range listed.getAll() {
		if !sidecarStorageFolderNameValid(name) || (prefix != "" && !strings.HasPrefix(name, prefix+"/")) {
			continue
		}
		file, byteCount, err := self.OpenFile(name)
		if err != nil {
			// gone since the listing, or one the folder will not open: not a file of the export
			continue
		}
		file.Close()
		if err := visit(name, byteCount); err != nil {
			return err
		}
	}
	return nil
}

// Removes the file at name; none there is nil: see sidecar.StorageFolderRemover.
func (self *sidecarStorageSeamFolder) RemoveFile(name string) error {
	if !sidecarStorageFolderNameValid(name) {
		return fmt.Errorf("%w: a name the folder cannot hold", sidecar.ErrStorageFolderName)
	}
	answer, err := traceWithReturn(func() int32 {
		return self.folders.RemoveFile(self.dir, name)
	})
	if err != nil || answer != 0 {
		return sidecarStorageFolderRefused("remove a file")
	}
	return nil
}

// A file being written under its part's name.
type sidecarStorageSeamWriter struct {
	folder *sidecarStorageSeamFolder
	file   *os.File
	part   string
	name   string
	// committed or aborted: nothing more happens
	ended bool
}

// Writes to the part.
func (self *sidecarStorageSeamWriter) Write(data []byte) (int, error) {
	return self.file.Write(data)
}

// Syncs and closes the part, then renames it over its own name, whole or not at all.
func (self *sidecarStorageSeamWriter) Commit() error {
	if self.ended {
		return nil
	}
	self.ended = true
	// as durable as the folder can make it: a document provider's descriptor may not sync, which its rename then is
	_ = self.file.Sync()
	if err := self.file.Close(); err != nil {
		self.folder.removePart(self.part)
		return err
	}
	answer, err := traceWithReturn(func() int32 {
		return self.folder.folders.RenameFile(self.folder.dir, self.part, self.name)
	})
	if err != nil || answer != 0 {
		self.folder.removePart(self.part)
		return sidecarStorageFolderRefused("put a file under its name")
	}
	return nil
}

// Closes and removes the part. After Commit it does nothing.
func (self *sidecarStorageSeamWriter) Abort() {
	if self.ended {
		return
	}
	self.ended = true
	self.file.Close()
	self.folder.removePart(self.part)
}

// Removes a part, its failure left to the resumed export, which lists and removes it.
func (self *sidecarStorageSeamFolder) removePart(part string) {
	_ = self.RemoveFile(part)
}
