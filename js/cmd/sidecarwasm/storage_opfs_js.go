//go:build js && wasm && sidecar_page

// A browser's disk (sidecar DESIGN §18.8's Islands, §11.13.1's backend row; D-SDK-36; owner decision 816): sidecar's
// StorageFs over the origin private file system, on which the storage service keeps this browser's Community island in
// store/<network_id>/, in the origin's default bucket beside the network's keys, so a browser that clears one clears
// both. The network's Web Lock, which worker.js holds, leaves one Worker writing it.
//
//	names     a name is walked one directory at a time from the store's own, so none leads out of it; a directory's
//	          handle is kept by name until it is removed
//	files     a file is read and written through its FileSystemSyncAccessHandle, which only a Worker has and which locks
//	          the file: everyone in this program who has a file open shares its one handle (opfsOpenFile)
//	rename    FileSystemFileHandle.move, which puts the file in the new name's place at once. The browser moves no file
//	          that is open and replaces none, so a file being moved is closed and opened again under its new name, and
//	          one being replaced goes on, for those who have it open, as a copy aside in store/<network_id>.aside/: the
//	          name itself stands until the move, so a Worker killed between leaves the old file under it
//	remove    a file someone has open is moved aside, and is gone with its last reader
//	aside     holds nothing a later Worker needs: a store's first open clears it
//	durable   Sync flushes the file. The browser offers no sync of a directory: a name is as durable as the browser makes
//	          its own record of the move, so SyncDirectory only checks that the directory stands. A name lost to a power
//	          cut reads as one that never landed, which an island's writer sends again
//	room      navigator.storage.estimate(): the origin's quota, and what the origin's use leaves of it. A write past it
//	          is ErrStorageDiskFull
//	cleared   a browser clears the origin whole. A name missing under a store whose own directory is gone is the store
//	          cleared (errOpfsCleared) and never a missing name, so nothing reads as deleted that the browser took
//
// Every call here waits on the browser, so none may run inside a js.FuncOf callback (async_js.go). Safe for concurrent
// use from goroutines.

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

const (
	// The directory of the origin's stores (§18.8's storage row).
	opfsStoresName = "store"
	// What a store's directory of files that lost their names adds to its own.
	opfsAsideSuffix = ".aside"
)

var (
	// The browser cleared the origin's storage under an open store.
	errOpfsCleared = errors.New("storage: the browser cleared this store")
	// A name that stands for the other kind: a directory where a file is meant, or the reverse.
	errOpfsKind = errors.New("storage: the name is another kind's")
	// A call on a file or directory already closed.
	errOpfsClosed = errors.New("storage: closed")
)

// The bounds of a browser's store files.
type opfsSettings struct {
	// The most bytes one call moves between the program and the browser: 1 MiB. Must be positive.
	TransferByteCount int
	// How many directories' handles a store keeps by name, so a deep name costs no walk: 1,024. Past it all are
	// dropped and kept anew. Must be positive.
	DirectoryHandleCount int
}

// The values in the settings' comments.
func defaultOpfsSettings() *opfsSettings {
	return &opfsSettings{
		TransferByteCount:    1024 * 1024,
		DirectoryHandleCount: 1024,
	}
}

// Whether this browser's Worker has every call the stores need: Firefox and Safari have them, as Chromium has, from the
// releases that have move. ErrStorageUnsupported otherwise, so a browser without them holds no island.
func checkOpfs() error {
	storage := js.Global().Get("navigator").Get("storage")
	fileHandle := js.Global().Get("FileSystemFileHandle")
	if storage.Type() != js.TypeObject || storage.Get("getDirectory").Type() != js.TypeFunction ||
		storage.Get("estimate").Type() != js.TypeFunction || fileHandle.Type() != js.TypeFunction {
		return sidecar.ErrStorageUnsupported
	}
	for _, name := range []string{"createSyncAccessHandle", "move"} {
		if fileHandle.Get("prototype").Get(name).Type() != js.TypeFunction {
			return sidecar.ErrStorageUnsupported
		}
	}
	return nil
}

// The origin's stores. Stores opened twice share their files' handles, since the browser locks a file to one.
type opfsStorageFs struct {
	settings *opfsSettings

	stateLock sync.Mutex
	// each store that is open, or has a file that still is
	stores map[string]*opfsStore
	// the directories whose last open told that the browser keeps no store (keepsNone)
	unsupported map[string]bool
}

var _ sidecar.StorageFs = (*opfsStorageFs)(nil)

// The origin's stores, none opened yet. One for the program.
func newOpfsStorageFs(settings *opfsSettings) *opfsStorageFs {
	return &opfsStorageFs{settings: settings, stores: map[string]*opfsStore{}, unsupported: map[string]bool{}}
}

// Opens one store's directory, made when it is missing.
func (self *opfsStorageFs) OpenStorageRoot(directory string) (sidecar.StorageRoot, error) {
	if !fs.ValidPath(directory) || directory == "." || strings.Contains(directory, "/") || strings.HasSuffix(directory, opfsAsideSuffix) {
		return nil, fmt.Errorf("storage: %q names no store directory", directory)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	store := self.stores[directory]
	if store == nil {
		err := checkOpfs()
		if err == nil {
			store, err = self.openStore(directory)
		}
		if err != nil {
			self.unsupported[directory] = errors.Is(err, sidecar.ErrStorageUnsupported)
			return nil, err
		}
		delete(self.unsupported, directory)
		self.stores[directory] = store
	}
	store.useCount += 1
	return &opfsRoot{store: store}, nil
}

// Whether the last open of directory told that this browser keeps no store: it lacks a call the stores need, or gives a
// page no files of its own. False before the first open, and after one that failed for anything else, as a full disk.
func (self *opfsStorageFs) keepsNone(directory string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.unsupported[directory]
}

// Opens the store nothing in this program has open, clearing what an ended Worker left aside.
func (self *opfsStorageFs) openStore(directory string) (*opfsStore, error) {
	origin, err := awaitBrowserCall(func() js.Value {
		return js.Global().Get("navigator").Get("storage").Call("getDirectory")
	})
	if err != nil {
		// a private window of a browser that gives a page no files of its own there
		return nil, fmt.Errorf("%w: %w", sidecar.ErrStorageUnsupported, opfsError("open", err))
	}
	create := map[string]any{"create": true}
	stores, err := awaitBrowserCall(func() js.Value {
		return origin.Call("getDirectoryHandle", opfsStoresName, create)
	})
	if err != nil {
		return nil, opfsError("open", err)
	}
	if _, err := awaitBrowserCall(func() js.Value {
		return stores.Call("removeEntry", directory+opfsAsideSuffix, map[string]any{"recursive": true})
	}); err != nil && browserErrorNameOf(err) != "NotFoundError" {
		return nil, opfsError("open", err)
	}
	handle, err := awaitBrowserCall(func() js.Value {
		return stores.Call("getDirectoryHandle", directory, create)
	})
	if err != nil {
		return nil, opfsError("open", err)
	}
	return &opfsStore{
		stores: self, settings: self.settings, name: directory, parent: stores, root: handle, aside: js.Undefined(),
		directories: map[string]js.Value{}, files: map[string]*opfsOpenFile{},
	}, nil
}

// Lets go of one use of store: its root's, or one of its open files'.
func (self *opfsStorageFs) release(store *opfsStore) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	store.useCount -= 1
	if store.useCount == 0 {
		delete(self.stores, store.name)
	}
}

// Takes one more use of store, whose caller holds one.
func (self *opfsStorageFs) use(store *opfsStore) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	store.useCount += 1
}

// A failure of operation as the storage backend reads it, the browser's name for it kept and nothing else of it.
func opfsError(operation string, err error) error {
	switch browserErrorNameOf(err) {
	case "NotFoundError":
		return fmt.Errorf("storage: %s: %w", operation, fs.ErrNotExist)
	case "QuotaExceededError":
		return fmt.Errorf("%w: %s: %w", sidecar.ErrStorageDiskFull, operation, err)
	case "TypeMismatchError":
		return fmt.Errorf("storage: %s: %w", operation, errOpfsKind)
	}
	return fmt.Errorf("storage: %s: %w", operation, err)
}

// One store's directory and the files of it that are open.
type opfsStore struct {
	stores   *opfsStorageFs
	settings *opfsSettings
	name     string
	// store/, and the store's own directory in it
	parent js.Value
	root   js.Value
	// under stores.stateLock: the open roots and files
	useCount int

	// Held through every call that reads or changes names, so a name and the file open under it agree. Taken before
	// an opfsOpenFile's handleLock.
	nameLock sync.Mutex
	// the directory of files that lost their names, undefined until one does
	aside      js.Value
	asideCount uint64
	// the handles of directories below the root, by name
	directories map[string]js.Value
	// the open files, by the names they stand under; one that lost its name is in none
	files map[string]*opfsOpenFile
}

// err of a lookup, which where it says a name is missing holds only while the store itself stands: errOpfsCleared once
// the browser took the store with the name.
func (self *opfsStore) lookupError(operation string, err error) error {
	if browserErrorNameOf(err) != "NotFoundError" {
		return opfsError(operation, err)
	}
	if _, err := awaitBrowserCall(func() js.Value { return self.parent.Call("getDirectoryHandle", self.name) }); err != nil {
		return errOpfsCleared
	}
	return opfsError(operation, err)
}

// The handle of the directory name, "." for the store's own. A name that is not there, or that is under a file, is
// fs.ErrNotExist, and a file's is errOpfsKind. The caller holds nameLock.
func (self *opfsStore) directoryWithLock(name string) (js.Value, error) {
	if name == "." {
		return self.root, nil
	}
	if handle, ok := self.directories[name]; ok {
		return handle, nil
	}
	parent, err := self.parentWithLock(name)
	if err != nil {
		return js.Undefined(), err
	}
	handle, err := awaitBrowserCall(func() js.Value { return parent.Call("getDirectoryHandle", path.Base(name)) })
	if err != nil {
		return js.Undefined(), self.lookupError("directory", err)
	}
	if self.settings.DirectoryHandleCount <= len(self.directories) {
		clear(self.directories)
	}
	self.directories[name] = handle
	return handle, nil
}

// The handle of the directory that holds name, fs.ErrNotExist where a file or nothing stands in its place. The caller
// holds nameLock.
func (self *opfsStore) parentWithLock(name string) (js.Value, error) {
	if !fs.ValidPath(name) || name == "." {
		return js.Undefined(), fmt.Errorf("storage: a name outside the store: %w", fs.ErrInvalid)
	}
	parent, err := self.directoryWithLock(path.Dir(name))
	if errors.Is(err, errOpfsKind) {
		return js.Undefined(), fmt.Errorf("storage: a name under a file: %w", fs.ErrNotExist)
	}
	return parent, err
}

// The handles of the file name and of the directory that holds it. fs.ErrNotExist for none, errOpfsKind for a
// directory. The caller holds nameLock.
func (self *opfsStore) fileWithLock(operation string, name string) (parent js.Value, file js.Value, err error) {
	if parent, err = self.parentWithLock(name); err != nil {
		return js.Undefined(), js.Undefined(), err
	}
	if file, err = awaitBrowserCall(func() js.Value { return parent.Call("getFileHandle", path.Base(name)) }); err != nil {
		return js.Undefined(), js.Undefined(), self.lookupError(operation, err)
	}
	return parent, file, nil
}

// The directory of files that lost their names, made at the first. The caller holds nameLock.
func (self *opfsStore) asideWithLock() (js.Value, error) {
	if self.aside.IsUndefined() {
		aside, err := awaitBrowserCall(func() js.Value {
			return self.parent.Call("getDirectoryHandle", self.name+opfsAsideSuffix, map[string]any{"create": true})
		})
		if err != nil {
			return js.Undefined(), opfsError("aside", err)
		}
		self.aside = aside
	}
	return self.aside, nil
}

// The next name in the aside directory. The caller holds nameLock.
func (self *opfsStore) nextAsideNameWithLock() string {
	self.asideCount += 1
	return strconv.FormatUint(self.asideCount, 10)
}

// Opens the access handle of the file a directory's handle holds under name, which locks it.
func openOpfsAccess(directory js.Value, name string, create bool) (js.Value, error) {
	file, err := awaitBrowserCall(func() js.Value {
		return directory.Call("getFileHandle", name, map[string]any{"create": create})
	})
	if err != nil {
		return js.Undefined(), err
	}
	return awaitBrowserCall(func() js.Value { return file.Call("createSyncAccessHandle") })
}

// Closes an access handle, whose written bytes stay the file's.
func closeOpfsAccess(access js.Value) error {
	_, err := callBrowser(func() js.Value { return access.Call("close") })
	return err
}

// Gives the replaced file at name, which someone has open, a copy aside of its own to go on with, leaving the name and
// its file as they stand. The caller holds nameLock.
func (self *opfsStore) copyAsideWithLock(name string, open *opfsOpenFile) error {
	open.handleLock.Lock()
	defer open.handleLock.Unlock()
	if open.access.IsUndefined() {
		// one that did not open again after a move has nothing left to go on with
		delete(self.files, name)
		return nil
	}
	aside, err := self.asideWithLock()
	if err != nil {
		return err
	}
	asideName := self.nextAsideNameWithLock()
	discard := func(err error) error {
		awaitBrowserCall(func() js.Value { return aside.Call("removeEntry", asideName) })
		return opfsError("aside", err)
	}
	access, err := openOpfsAccess(aside, asideName, true)
	if err != nil {
		return discard(err)
	}
	if err := open.copyWithLock(access); err != nil {
		closeOpfsAccess(access)
		return discard(err)
	}
	closeOpfsAccess(open.access)
	open.access = access
	open.asideName = asideName
	delete(self.files, name)
	return nil
}

// Moves the file at name, an open one closed for the move and opened again, to newName in the directory newParent. The
// caller holds nameLock.
func (self *opfsStore) moveWithLock(name string, newParent js.Value, newName string) error {
	parent, file, err := self.fileWithLock("rename", name)
	if err != nil {
		return err
	}
	move := func() error {
		_, err := awaitBrowserCall(func() js.Value { return file.Call("move", newParent, newName) })
		return err
	}
	open := self.files[name]
	if open == nil {
		if err := move(); err != nil {
			return opfsError("rename", err)
		}
		return nil
	}
	open.handleLock.Lock()
	defer open.handleLock.Unlock()
	if !open.access.IsUndefined() {
		closeOpfsAccess(open.access)
		open.access = js.Undefined()
	}
	moveErr := move()
	standsIn, standsAs := newParent, newName
	if moveErr != nil {
		standsIn, standsAs = parent, path.Base(name)
	}
	// a file that does not open again is lost to those who had it open, whose calls then fail, and not to its name
	if access, err := openOpfsAccess(standsIn, standsAs, false); err == nil {
		open.access = access
	}
	if moveErr != nil {
		return opfsError("rename", moveErr)
	}
	return nil
}

// Opens the file at name for one more user of it. The caller holds nameLock.
func (self *opfsStore) openWithLock(name string, access js.Value) *opfsFile {
	open := self.files[name]
	if open == nil {
		open = &opfsOpenFile{store: self, name: name, access: access}
		self.files[name] = open
	}
	open.openCount += 1
	self.stores.use(self)
	return &opfsFile{open: open}
}

// One store's directory, open.
type opfsRoot struct {
	store     *opfsStore
	closeOnce sync.Once
}

var _ sidecar.StorageRoot = (*opfsRoot)(nil)

// What name stands for. A browser's file system holds no links.
func (self *opfsRoot) Lstat(name string) (sidecar.StorageFileInfo, error) {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	if name == "." {
		return sidecar.StorageFileInfo{Kind: sidecar.StorageFileDirectory}, nil
	}
	if open := store.files[name]; open != nil {
		return open.info()
	}
	_, file, err := store.fileWithLock("lstat", name)
	if errors.Is(err, errOpfsKind) {
		return sidecar.StorageFileInfo{Kind: sidecar.StorageFileDirectory}, nil
	}
	if err != nil {
		return sidecar.StorageFileInfo{}, err
	}
	content, err := awaitBrowserCall(func() js.Value { return file.Call("getFile") })
	if err != nil {
		return sidecar.StorageFileInfo{}, store.lookupError("lstat", err)
	}
	return sidecar.StorageFileInfo{Kind: sidecar.StorageFileRegular, ByteCount: int64(content.Get("size").Float())}, nil
}

// A file open to read, or a directory, whose Info alone answers.
func (self *opfsRoot) OpenFile(name string) (sidecar.StorageFile, error) {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	if name == "." {
		return opfsDirectoryFile{}, nil
	}
	if store.files[name] != nil {
		return store.openWithLock(name, js.Undefined()), nil
	}
	_, file, err := store.fileWithLock("open", name)
	if errors.Is(err, errOpfsKind) {
		return opfsDirectoryFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	access, err := awaitBrowserCall(func() js.Value { return file.Call("createSyncAccessHandle") })
	if err != nil {
		return nil, store.lookupError("open", err)
	}
	return store.openWithLock(name, access), nil
}

// The browser's own File of the file at name, which nobody has open: what a page saves of it (storage_folder_js.go).
func (self *opfsRoot) browserFile(name string) (js.Value, error) {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	_, file, err := store.fileWithLock("file", name)
	if err != nil {
		return js.Undefined(), err
	}
	content, err := awaitBrowserCall(func() js.Value { return file.Call("getFile") })
	if err != nil {
		return js.Undefined(), store.lookupError("file", err)
	}
	return content, nil
}

// Whether name is taken, by a file or a directory. The caller holds nameLock.
func (self *opfsStore) takenWithLock(name string) (parent js.Value, err error) {
	if parent, err = self.parentWithLock(name); err != nil {
		return js.Undefined(), err
	}
	_, _, err = self.fileWithLock("create", name)
	switch {
	case err == nil || errors.Is(err, errOpfsKind):
		return js.Undefined(), fmt.Errorf("storage: create: %w", fs.ErrExist)
	case errors.Is(err, fs.ErrNotExist):
		return parent, nil
	}
	return js.Undefined(), err
}

// A new file, refused when the name is taken.
func (self *opfsRoot) CreateFile(name string) (sidecar.StorageFile, error) {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	parent, err := store.takenWithLock(name)
	if err != nil {
		return nil, err
	}
	access, err := openOpfsAccess(parent, path.Base(name), true)
	if err != nil {
		// a file that did not open is not left under its name
		awaitBrowserCall(func() js.Value { return parent.Call("removeEntry", path.Base(name)) })
		return nil, store.lookupError("create", err)
	}
	return store.openWithLock(name, access), nil
}

// Gives a file a new name, in place of any file there: see the file's comment.
func (self *opfsRoot) Rename(oldName string, newName string) error {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	if _, _, err := store.fileWithLock("rename", oldName); err != nil {
		return err
	}
	newParent, _, err := store.fileWithLock("rename", newName)
	switch {
	case err == nil && oldName == newName:
		return nil
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		if newParent, err = store.parentWithLock(newName); err != nil {
			return err
		}
	default:
		return err
	}
	if replaced := store.files[newName]; replaced != nil {
		if err := store.copyAsideWithLock(newName, replaced); err != nil {
			return err
		}
	}
	if err := store.moveWithLock(oldName, newParent, path.Base(newName)); err != nil {
		return err
	}
	if open := store.files[oldName]; open != nil {
		delete(store.files, oldName)
		open.name = newName
		store.files[newName] = open
	}
	return nil
}

// Removes a file, and never a directory. One that is open goes aside until its last user closes it.
func (self *opfsRoot) Remove(name string) error {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	parent, _, err := store.fileWithLock("remove", name)
	if err != nil {
		return err
	}
	if open := store.files[name]; open != nil {
		aside, err := store.asideWithLock()
		if err != nil {
			return err
		}
		asideName := store.nextAsideNameWithLock()
		if err := store.moveWithLock(name, aside, asideName); err != nil {
			return err
		}
		delete(store.files, name)
		open.asideName = asideName
		return nil
	}
	if _, err := awaitBrowserCall(func() js.Value { return parent.Call("removeEntry", path.Base(name)) }); err != nil {
		return store.lookupError("remove", err)
	}
	return nil
}

// Removes a directory that holds nothing, and never a file.
func (self *opfsRoot) RemoveDirectory(name string) error {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	parent, err := store.parentWithLock(name)
	if err != nil {
		return err
	}
	if _, err := store.directoryWithLock(name); err != nil {
		return err
	}
	if _, err := awaitBrowserCall(func() js.Value { return parent.Call("removeEntry", path.Base(name)) }); err != nil {
		return store.lookupError("remove directory", err)
	}
	delete(store.directories, name)
	return nil
}

// Makes one directory.
func (self *opfsRoot) MakeDirectory(name string) error {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	parent, err := store.takenWithLock(name)
	if err != nil {
		return err
	}
	if _, err := awaitBrowserCall(func() js.Value {
		return parent.Call("getDirectoryHandle", path.Base(name), map[string]any{"create": true})
	}); err != nil {
		return store.lookupError("make directory", err)
	}
	return nil
}

// Checks that the directory stands: the browser has no sync of its names (the file's comment).
func (self *opfsRoot) SyncDirectory(name string) error {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	_, err := store.directoryWithLock(name)
	return err
}

// A directory open to read its names.
func (self *opfsRoot) OpenDirectory(name string) (sidecar.StorageDirectory, error) {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	handle, err := store.directoryWithLock(name)
	if errors.Is(err, errOpfsKind) {
		return nil, fmt.Errorf("storage: a file is no directory: %w", fs.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	names, err := callBrowser(func() js.Value { return handle.Call("values") })
	if err != nil {
		return nil, store.lookupError("list", err)
	}
	return &opfsDirectory{store: store, names: names}, nil
}

// Takes the store's lock: the browser gives a file's access handle to one holder in the whole origin.
func (self *opfsRoot) Lock(name string) (io.Closer, error) {
	store := self.store
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	parent, err := store.parentWithLock(name)
	if err != nil {
		return nil, err
	}
	access, err := openOpfsAccess(parent, path.Base(name), true)
	if browserErrorNameOf(err) == "NoModificationAllowedError" {
		return nil, sidecar.ErrStorageHeld
	}
	if err != nil {
		return nil, store.lookupError("lock", err)
	}
	return &opfsLock{access: access}, nil
}

// The origin's quota, and what its use leaves of it.
func (self *opfsRoot) DiskSpace() (*sidecar.StorageDiskSpace, error) {
	return opfsDiskSpace()
}

// Releases the directory. Files still open stay readable.
func (self *opfsRoot) Close() error {
	self.closeOnce.Do(func() { self.store.stores.release(self.store) })
	return nil
}

// navigator.storage.estimate()'s quota and what the origin's use leaves of it.
func opfsDiskSpace() (*sidecar.StorageDiskSpace, error) {
	estimate, err := awaitBrowserCall(func() js.Value {
		return js.Global().Get("navigator").Get("storage").Call("estimate")
	})
	if err != nil {
		return nil, opfsError("room", err)
	}
	quota, usage := estimate.Get("quota"), estimate.Get("usage")
	if quota.Type() != js.TypeNumber || usage.Type() != js.TypeNumber {
		return nil, opfsError("room", errBrowserCall)
	}
	return &sidecar.StorageDiskSpace{
		ByteCount:     int64(quota.Float()),
		FreeByteCount: max(0, int64(quota.Float())-int64(usage.Float())),
	}, nil
}

// A store's lock, let go once.
type opfsLock struct {
	closeOnce sync.Once
	access    js.Value
}

// Lets the lock go.
func (self *opfsLock) Close() error {
	var err error
	self.closeOnce.Do(func() { err = closeOpfsAccess(self.access) })
	return err
}

// One file while anyone has it open, under whatever name it has now.
type opfsOpenFile struct {
	store *opfsStore
	// under store.nameLock: the name it stands under, its name aside once it lost that, and its users
	name      string
	asideName string
	openCount int

	// held by each read and write, and while the file moves
	handleLock sync.Mutex
	// undefined once the file could not be opened again after a move
	access js.Value
}

// The file's own size now.
func (self *opfsOpenFile) info() (sidecar.StorageFileInfo, error) {
	self.handleLock.Lock()
	defer self.handleLock.Unlock()
	if self.access.IsUndefined() {
		return sidecar.StorageFileInfo{}, errOpfsClosed
	}
	size, err := callBrowser(func() js.Value { return self.access.Call("getSize") })
	if err != nil {
		return sidecar.StorageFileInfo{}, opfsError("info", err)
	}
	return sidecar.StorageFileInfo{Kind: sidecar.StorageFileRegular, ByteCount: int64(size.Float())}, nil
}

// Copies the whole open file into another access handle. The caller holds handleLock.
func (self *opfsOpenFile) copyWithLock(to js.Value) error {
	buffer := js.Global().Get("Uint8Array").New(self.store.settings.TransferByteCount)
	for offset := 0; ; {
		at := map[string]any{"at": offset}
		read, err := callBrowser(func() js.Value { return self.access.Call("read", buffer, at) })
		if err != nil {
			return err
		}
		count := read.Int()
		if count == 0 {
			return nil
		}
		written, err := callBrowser(func() js.Value { return to.Call("write", buffer.Call("subarray", 0, count), at) })
		if err != nil {
			return err
		}
		if written.Int() != count {
			return &browserCallError{name: "QuotaExceededError"}
		}
		offset += count
	}
}

// Lets go of one user, the last closing the file, and removing it where it has lost its name.
func (self *opfsOpenFile) release() error {
	store := self.store
	defer store.stores.release(store)
	store.nameLock.Lock()
	defer store.nameLock.Unlock()
	self.openCount -= 1
	if self.openCount != 0 {
		return nil
	}
	self.handleLock.Lock()
	defer self.handleLock.Unlock()
	var err error
	if !self.access.IsUndefined() {
		err = closeOpfsAccess(self.access)
		self.access = js.Undefined()
	}
	if store.files[self.name] == self {
		delete(store.files, self.name)
	}
	if self.asideName != "" {
		// one that stays is cleared at the store's next first open
		awaitBrowserCall(func() js.Value { return store.aside.Call("removeEntry", self.asideName) })
	}
	return err
}

// One user's open file.
type opfsFile struct {
	open *opfsOpenFile

	stateLock sync.Mutex
	closed    bool
}

var _ sidecar.StorageFile = (*opfsFile)(nil)

// Whether the caller has closed it.
func (self *opfsFile) isClosed() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.closed
}

// Runs transfer over count bytes at offset, at most TransferByteCount at a time, until one moves fewer than asked.
func (self *opfsFile) transfer(count int, offset int64, transfer func(access js.Value, start int, end int, at map[string]any) (int, error)) (int, error) {
	if self.isClosed() {
		return 0, errOpfsClosed
	}
	if offset < 0 {
		return 0, fmt.Errorf("storage: a negative offset: %w", fs.ErrInvalid)
	}
	self.open.handleLock.Lock()
	defer self.open.handleLock.Unlock()
	access := self.open.access
	if access.IsUndefined() {
		return 0, errOpfsClosed
	}
	done := 0
	for done < count {
		end := min(count, done+self.open.store.settings.TransferByteCount)
		// the browser takes an offset as a number, exact to 2^53
		moved, err := transfer(access, done, end, map[string]any{"at": float64(offset + int64(done))})
		done += moved
		if err != nil {
			return done, err
		}
		if done < end {
			return done, nil
		}
	}
	return done, nil
}

// Reads at offset, io.EOF where the file ends first.
func (self *opfsFile) ReadAt(p []byte, offset int64) (int, error) {
	count, err := self.transfer(len(p), offset, func(access js.Value, start int, end int, at map[string]any) (int, error) {
		buffer := js.Global().Get("Uint8Array").New(end - start)
		read, err := callBrowser(func() js.Value { return access.Call("read", buffer, at) })
		if err != nil {
			return 0, opfsError("read", err)
		}
		return js.CopyBytesToGo(p[start:start+read.Int()], buffer), nil
	})
	if err == nil && count < len(p) {
		return count, io.EOF
	}
	return count, err
}

// Writes at offset. A write the browser cuts short had no room for the rest.
func (self *opfsFile) WriteAt(p []byte, offset int64) (int, error) {
	count, err := self.transfer(len(p), offset, func(access js.Value, start int, end int, at map[string]any) (int, error) {
		buffer := bytesToJs(p[start:end])
		written, err := callBrowser(func() js.Value { return access.Call("write", buffer, at) })
		if err != nil {
			return 0, opfsError("write", err)
		}
		return written.Int(), nil
	})
	if err == nil && count < len(p) {
		return count, fmt.Errorf("%w: write", sidecar.ErrStorageDiskFull)
	}
	return count, err
}

// The open file's own kind and size, whatever its name stands for since.
func (self *opfsFile) Info() (sidecar.StorageFileInfo, error) {
	if self.isClosed() {
		return sidecar.StorageFileInfo{}, errOpfsClosed
	}
	return self.open.info()
}

// Flushes the file's bytes to the browser's disk.
func (self *opfsFile) Sync() error {
	if self.isClosed() {
		return errOpfsClosed
	}
	self.open.handleLock.Lock()
	defer self.open.handleLock.Unlock()
	if self.open.access.IsUndefined() {
		return errOpfsClosed
	}
	if _, err := callBrowser(func() js.Value { return self.open.access.Call("flush") }); err != nil {
		return opfsError("sync", err)
	}
	return nil
}

// Closes the file for this user of it.
func (self *opfsFile) Close() error {
	self.stateLock.Lock()
	closed := self.closed
	self.closed = true
	self.stateLock.Unlock()
	if closed {
		return errOpfsClosed
	}
	return self.open.release()
}

// A directory opened as a file, which a disk allows too: only its Info answers.
type opfsDirectoryFile struct{}

var _ sidecar.StorageFile = opfsDirectoryFile{}

// Refuses: a directory holds no bytes.
func (self opfsDirectoryFile) ReadAt(p []byte, offset int64) (int, error) {
	return 0, errOpfsKind
}

// Refuses: a directory holds no bytes.
func (self opfsDirectoryFile) WriteAt(p []byte, offset int64) (int, error) {
	return 0, errOpfsKind
}

// A directory.
func (self opfsDirectoryFile) Info() (sidecar.StorageFileInfo, error) {
	return sidecar.StorageFileInfo{Kind: sidecar.StorageFileDirectory}, nil
}

// Nothing to flush.
func (self opfsDirectoryFile) Sync() error {
	return nil
}

// Nothing to close.
func (self opfsDirectoryFile) Close() error {
	return nil
}

// One open directory: the browser's iterator over its names. For the one caller that opened it.
type opfsDirectory struct {
	store  *opfsStore
	names  js.Value
	ended  bool
	closed bool
}

var _ sidecar.StorageDirectory = (*opfsDirectory)(nil)

// Up to count further names, io.EOF once all are read.
func (self *opfsDirectory) Next(count int) ([]sidecar.StorageDirectoryEntry, error) {
	if count <= 0 {
		return nil, errors.New("storage: a read of no names")
	}
	if self.closed {
		return nil, errOpfsClosed
	}
	entries := []sidecar.StorageDirectoryEntry{}
	for !self.ended && len(entries) < count {
		step, err := awaitBrowserCall(func() js.Value { return self.names.Call("next") })
		if err != nil {
			return nil, self.store.lookupError("list", err)
		}
		if step.Get("done").Truthy() {
			self.ended = true
			break
		}
		handle := step.Get("value")
		entry := sidecar.StorageDirectoryEntry{Name: handle.Get("name").String(), Kind: sidecar.StorageFileOther}
		switch handle.Get("kind").String() {
		case "file":
			entry.Kind = sidecar.StorageFileRegular
		case "directory":
			entry.Kind = sidecar.StorageFileDirectory
		}
		entries = append(entries, entry)
	}
	if len(entries) == 0 {
		return nil, io.EOF
	}
	return entries, nil
}

// Ends the read.
func (self *opfsDirectory) Close() error {
	if self.closed {
		return errOpfsClosed
	}
	self.closed = true
	return nil
}
