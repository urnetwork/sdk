//go:build js && wasm && sidecar_page

// The disk under a Community island in the browser (DESIGN §18.8's Islands row, D-SDK-36; owner decision 816): the
// core's StorageFs (storage_fs.go) over the origin private file system, so the storage service, its backend and its
// engines run here as they do on a computer. sidecartest's storagefssuite and blobsuite pass on it.
//
//	place      store/<instance>/<network_id>/, the instance being the person in the network that their database is
//	           named by too (store_indexeddb.go), so two people of one team in one browser never share an island. It is
//	           the same storage bucket as the database, so a browser clears the island and the keys that open it
//	           together. The page never reads it: only this Worker does
//	one writer the Worker opens a network only while it holds the person's Web Lock (worker.js). The store's own lock is
//	           a second guard: an access handle on its lock file, which the browser gives to one holder at a time and
//	           takes back when that Worker ends
//	handles    a file is read and written through a sync access handle, one a file, shared by everyone in this Worker
//	           who has the file open. While a file has one, the browser refuses to move, replace or remove it, so those
//	           calls close it and open it again where the file then is
//	open files a file keeps its bytes for whoever has it open, whatever becomes of its name. One that is removed moves
//	           to store/<instance>/<network_id>.open/ until its last reader closes it; one that is replaced is copied
//	           there first, so that the replacement stays one step of the browser's. What a Worker that ended left
//	           there goes when the next one takes the lock
//	durable    Sync flushes a file's bytes. A browser has no call that flushes a directory, so SyncDirectory only says
//	           whether the directory stands: a name survives the end of the Worker, the tab and the browser, and after
//	           a power cut the names of the last moments may be missing
//	room       navigator.storage.estimate()'s quota for the origin and what is left of it
//	cleared    a person who clears the site's data takes the store away under an open Worker. Its names then read as
//	           missing, which the engines would take for an empty store, so a missing name is answered only while the
//	           lock file still stands, and every later call fails otherwise
//
// Every call here waits on the browser, so none may run inside a js.FuncOf callback (async_js.go). Safe for concurrent
// use from goroutines, but for a StorageFile or StorageDirectory, which is its opener's alone.

package main

import (
	"container/list"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"github.com/urnetwork/sidecar"
)

// The names above a store's directory, and what the directory of its open files without a name adds to it.
const (
	opfsStoreDirectoryName = "store"
	opfsOpenSuffix         = ".open"
)

var (
	// The browser cleared the store while it was open.
	errOpfsCleared = errors.New("storage: the browser cleared this store while it was open")
	// A name that stands for a directory where a file was asked for, or the other way around.
	errOpfsKind = errors.New("storage: a name of the other kind")
)

// How the browser's file system is used.
type opfsSettings struct {
	// The most bytes one read or write hands the browser: 256 KiB, which is also what the copy between the browser's
	// memory and Go's takes. Must be positive.
	CopyByteCount int
	// How long a file another Worker still has is waited for: 3 s, for one that is ending. The Web Lock says that it
	// ended, and the browser takes its file handles back a moment later. Not positive: no wait.
	HeldTimeout time.Duration
	// How often it is tried meanwhile, 20 ms.
	HeldRetryInterval time.Duration
	// The directories kept open, 512, so that a name deep in the store costs one call and not one for each part.
	DirectoryCount int
}

// Fresh each call.
func defaultOpfsSettings() *opfsSettings {
	return &opfsSettings{
		CopyByteCount:     256 * 1024,
		HeldTimeout:       3 * time.Second,
		HeldRetryInterval: 20 * time.Millisecond,
		DirectoryCount:    512,
	}
}

// One person's stores in this browser: see the file's comment.
type opfsFs struct {
	instance string
	settings *opfsSettings

	stateLock sync.Mutex
	// the locks this Worker has, so that a second open here is refused without a wait
	lockNames map[string]bool
}

var _ sidecar.StorageFs = (*opfsFs)(nil)

// The stores of the instance, a name of sidecar.SidecarInstanceForMember's.
func newOpfsFs(instance string, settings *opfsSettings) *opfsFs {
	return &opfsFs{instance: instance, settings: settings, lockNames: map[string]bool{}}
}

// Whether name may be one part of a path.
func isOpfsName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "/")
}

// The browser's own error as this package's callers know it: a missing name, a full quota, a file another holder has.
func opfsError(err error) error {
	switch {
	case err == nil:
		return nil
	case isBrowserError(err, "NotFoundError"):
		return fmt.Errorf("storage: %w", fs.ErrNotExist)
	case isBrowserError(err, "QuotaExceededError"):
		return fmt.Errorf("%w: %w", sidecar.ErrStorageDiskFull, err)
	case isBrowserError(err, "NoModificationAllowedError"):
		return fmt.Errorf("%w: %w", sidecar.ErrStorageHeld, err)
	case isBrowserError(err, "TypeMismatchError"):
		return errOpfsKind
	}
	return fmt.Errorf("storage: %w", err)
}

// The browser's private file system, ErrStorageUnsupported where this browser, or this window of it, has none that can
// hold a store: sync access handles and a file's move are not in every browser.
func opfsTop() (js.Value, error) {
	navigatorStorage := js.Global().Get("navigator").Get("storage")
	fileHandle := js.Global().Get("FileSystemFileHandle")
	if !fileHandle.Truthy() || !navigatorStorage.Truthy() || navigatorStorage.Get("getDirectory").Type() != js.TypeFunction {
		return js.Undefined(), fmt.Errorf("%w: no private file system", sidecar.ErrStorageUnsupported)
	}
	for _, method := range []string{"createSyncAccessHandle", "move"} {
		if fileHandle.Get("prototype").Get(method).Type() != js.TypeFunction {
			return js.Undefined(), fmt.Errorf("%w: no %s", sidecar.ErrStorageUnsupported, method)
		}
	}
	top, err := awaitBrowser(navigatorStorage, "getDirectory")
	if err != nil {
		return js.Undefined(), fmt.Errorf("%w: %w", sidecar.ErrStorageUnsupported, err)
	}
	return top, nil
}

// Options that make what is missing.
func opfsCreate() map[string]any {
	return map[string]any{"create": true}
}

// Opens the store in directory, made when it is missing.
func (self *opfsFs) OpenStorageRoot(directory string) (sidecar.StorageRoot, error) {
	if !isOpfsName(directory) || strings.HasSuffix(directory, opfsOpenSuffix) {
		return nil, fmt.Errorf("storage: %q names no store directory", directory)
	}
	above, err := opfsTop()
	if err != nil {
		return nil, err
	}
	for _, name := range []string{opfsStoreDirectoryName, self.instance} {
		if above, err = awaitBrowser(above, "getDirectoryHandle", name, opfsCreate()); err != nil {
			return nil, opfsError(err)
		}
	}
	store, err := awaitBrowser(above, "getDirectoryHandle", directory, opfsCreate())
	if err != nil {
		return nil, opfsError(err)
	}
	return &opfsRoot{
		opfs:            self,
		above:           above,
		directory:       directory,
		store:           store,
		buffer:          newOpfsBuffer(self.settings.CopyByteCount),
		directories:     map[string]*list.Element{},
		directoryRecent: list.New(),
		nodes:           map[string]*opfsNode{},
	}, nil
}

// Takes the lock name for this Worker, false while it has it already.
func (self *opfsFs) takeLock(name string) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.lockNames[name] {
		return false
	}
	self.lockNames[name] = true
	return true
}

func (self *opfsFs) releaseLock(name string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.lockNames, name)
}

// One store's directory. Every call that reads or changes names holds namesLock to its end, waits on the browser
// included, so that a check and the change it allows are one step.
type opfsRoot struct {
	opfs      *opfsFs
	above     js.Value
	directory string
	store     js.Value
	buffer    *opfsBuffer

	namesLock sync.Mutex
	// the lock file's name once the store is locked, whose absence says that the browser cleared the store
	lockName string
	cleared  bool
	// the directory of open files without a name, undefined until one needs it, and how many it has had
	aside      js.Value
	asideCount int
	// the directories kept open by name, the last used at the front
	directories     map[string]*list.Element
	directoryRecent *list.List
	// the open files that have a name, by it
	nodes map[string]*opfsNode
}

// A directory kept open.
type opfsDirectoryHandle struct {
	name   string
	handle js.Value
}

// Refuses once the browser cleared the store.
func (self *opfsRoot) standsWithLock() error {
	if self.cleared {
		return errOpfsCleared
	}
	return nil
}

// err as opfsError has it, a missing name only while the store itself still stands.
func (self *opfsRoot) nameErrorWithLock(err error) error {
	err = opfsError(err)
	if !errors.Is(err, fs.ErrNotExist) || self.lockName == "" {
		return err
	}
	if _, lockErr := awaitBrowser(self.store, "getFileHandle", self.lockName); isBrowserError(lockErr, "NotFoundError") {
		self.cleared = true
		return errOpfsCleared
	}
	return err
}

// The directory above name, and name's own last part.
func (self *opfsRoot) parentWithLock(name string) (js.Value, string, error) {
	directory, base := "", name
	if cut := strings.LastIndexByte(name, '/'); 0 <= cut {
		directory, base = name[:cut], name[cut+1:]
	}
	if !isOpfsName(base) {
		return js.Undefined(), "", fmt.Errorf("storage: %q names nothing in a store", name)
	}
	parent, err := self.directoryWithLock(directory)
	if errors.Is(err, errOpfsKind) {
		// a name under a file is a name that is not there
		err = fmt.Errorf("storage: %w", fs.ErrNotExist)
	}
	return parent, base, err
}

// The directory name, "" being the store's own, from those kept open where it is one of them.
func (self *opfsRoot) directoryWithLock(name string) (js.Value, error) {
	if name == "" {
		return self.store, nil
	}
	if element, ok := self.directories[name]; ok {
		self.directoryRecent.MoveToFront(element)
		return element.Value.(*opfsDirectoryHandle).handle, nil
	}
	handle, err := self.openDirectoryWithLock(name)
	if err != nil {
		return js.Undefined(), err
	}
	self.directories[name] = self.directoryRecent.PushFront(&opfsDirectoryHandle{name: name, handle: handle})
	if self.opfs.settings.DirectoryCount < len(self.directories) {
		self.forgetDirectoryWithLock(self.directoryRecent.Back().Value.(*opfsDirectoryHandle).name)
	}
	return handle, nil
}

// The directory name as the browser finds it now.
func (self *opfsRoot) openDirectoryWithLock(name string) (js.Value, error) {
	parent, base, err := self.parentWithLock(name)
	if err != nil {
		return js.Undefined(), err
	}
	handle, err := awaitBrowser(parent, "getDirectoryHandle", base)
	return handle, self.nameErrorWithLock(err)
}

func (self *opfsRoot) forgetDirectoryWithLock(name string) {
	if element, ok := self.directories[name]; ok {
		self.directoryRecent.Remove(element)
		delete(self.directories, name)
	}
}

// The file name as the browser finds it now, errOpfsKind for a directory.
func (self *opfsRoot) fileWithLock(name string) (js.Value, error) {
	parent, base, err := self.parentWithLock(name)
	if err != nil {
		return js.Undefined(), err
	}
	handle, err := awaitBrowser(parent, "getFileHandle", base)
	return handle, self.nameErrorWithLock(err)
}

// What name stands for. The browser's private file system has no links.
func (self *opfsRoot) Lstat(name string) (sidecar.StorageFileInfo, error) {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.standsWithLock(); err != nil {
		return sidecar.StorageFileInfo{}, err
	}
	if name == "." {
		return sidecar.StorageFileInfo{Kind: sidecar.StorageFileDirectory}, nil
	}
	if node := self.nodes[name]; node != nil {
		return node.info()
	}
	handle, err := self.fileWithLock(name)
	if errors.Is(err, errOpfsKind) {
		return sidecar.StorageFileInfo{Kind: sidecar.StorageFileDirectory}, nil
	}
	if err != nil {
		return sidecar.StorageFileInfo{}, err
	}
	file, err := awaitBrowser(handle, "getFile")
	if err != nil {
		return sidecar.StorageFileInfo{}, self.nameErrorWithLock(err)
	}
	return sidecar.StorageFileInfo{Kind: sidecar.StorageFileRegular, ByteCount: opfsByteCount(file.Get("size"))}, nil
}

// A byte count of the browser's, a number that may be past what js.Value.Int holds on wasm.
func opfsByteCount(value js.Value) int64 {
	if value.Type() != js.TypeNumber {
		return 0
	}
	return int64(value.Float())
}

// An access handle on file, waiting out a Worker that is ending and still has it.
func (self *opfsRoot) openHandle(file js.Value) (js.Value, error) {
	return self.opfs.whileHeld(func() (js.Value, error) { return awaitBrowser(file, "createSyncAccessHandle") })
}

// What call answers once the browser no longer refuses it for a file that another Worker has, or at HeldTimeout.
func (self *opfsFs) whileHeld(call func() (js.Value, error)) (js.Value, error) {
	deadline := time.Now().Add(self.settings.HeldTimeout)
	for {
		value, err := call()
		if !isBrowserError(err, "NoModificationAllowedError") || !time.Now().Before(deadline) {
			return value, err
		}
		time.Sleep(self.settings.HeldRetryInterval)
	}
}

// A file open to read, or a directory, which says so.
func (self *opfsRoot) OpenFile(name string) (sidecar.StorageFile, error) {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.standsWithLock(); err != nil {
		return nil, err
	}
	if node := self.nodes[name]; node != nil {
		node.openCount += 1
		return &opfsFile{node: node}, nil
	}
	if name == "." {
		return opfsDirectoryFile{}, nil
	}
	file, err := self.fileWithLock(name)
	if errors.Is(err, errOpfsKind) {
		return opfsDirectoryFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	handle, err := self.openHandle(file)
	if err != nil {
		return nil, self.nameErrorWithLock(err)
	}
	return &opfsFile{node: self.addNodeWithLock(name, handle)}, nil
}

// The open file handle has, under name, its first opener counted.
func (self *opfsRoot) addNodeWithLock(name string, handle js.Value) *opfsNode {
	node := &opfsNode{root: self, handle: handle, name: name, openCount: 1}
	self.nodes[name] = node
	return node
}

// A new file open to read and write.
func (self *opfsRoot) CreateFile(name string) (sidecar.StorageFile, error) {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.freeWithLock(name); err != nil {
		return nil, err
	}
	parent, base, err := self.parentWithLock(name)
	if err != nil {
		return nil, err
	}
	file, err := awaitBrowser(parent, "getFileHandle", base, opfsCreate())
	if err != nil {
		return nil, self.nameErrorWithLock(err)
	}
	handle, err := self.openHandle(file)
	if err != nil {
		awaitBrowser(parent, "removeEntry", base)
		return nil, self.nameErrorWithLock(err)
	}
	return &opfsFile{node: self.addNodeWithLock(name, handle), isWritable: true}, nil
}

// Refuses a name that is taken, and one whose directory is not there.
func (self *opfsRoot) freeWithLock(name string) error {
	if err := self.standsWithLock(); err != nil {
		return err
	}
	parent, base, err := self.parentWithLock(name)
	if err != nil {
		return err
	}
	_, err = awaitBrowser(parent, "getFileHandle", base)
	switch {
	case isBrowserError(err, "NotFoundError"):
		return nil
	case err == nil, isBrowserError(err, "TypeMismatchError"):
		return fmt.Errorf("storage: %w", fs.ErrExist)
	}
	return opfsError(err)
}

// Moves a file, in one step of the browser's, in place of any file at newName.
func (self *opfsRoot) Rename(oldName string, newName string) error {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.standsWithLock(); err != nil {
		return err
	}
	file, err := self.fileWithLock(oldName)
	if err != nil {
		return err
	}
	if oldName == newName {
		return nil
	}
	parent, base, err := self.parentWithLock(newName)
	if err != nil {
		return err
	}
	if _, err := self.fileWithLock(newName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if replaced := self.nodes[newName]; replaced != nil {
		if err := self.copyAsideWithLock(replaced); err != nil {
			return err
		}
	}
	node := self.nodes[oldName]
	if node == nil {
		_, err := awaitBrowser(file, "move", parent, base)
		return self.nameErrorWithLock(err)
	}
	if err := self.moveOpenWithLock(node, file, parent, base); err != nil {
		return err
	}
	delete(self.nodes, oldName)
	node.name = newName
	self.nodes[newName] = node
	return nil
}

// Moves a file that is open, whose readers wait meanwhile. A file that cannot be opened again where it then is stays
// closed to them, with the error.
func (self *opfsRoot) moveOpenWithLock(node *opfsNode, file js.Value, parent js.Value, base string) error {
	node.handleLock.Lock()
	defer node.handleLock.Unlock()
	if node.failure == nil {
		node.handle.Call("close")
	}
	_, moveErr := awaitBrowser(file, "move", parent, base)
	standing, err := file, error(nil)
	if moveErr == nil {
		standing, err = awaitBrowser(parent, "getFileHandle", base)
	}
	if err == nil {
		node.handle, err = self.openHandle(standing)
	}
	node.failure = opfsError(err)
	return self.nameErrorWithLock(moveErr)
}

// The directory of open files without a name, and a new name in it.
func (self *opfsRoot) asideWithLock() (js.Value, string, error) {
	if self.aside.IsUndefined() {
		aside, err := awaitBrowser(self.above, "getDirectoryHandle", self.directory+opfsOpenSuffix, opfsCreate())
		if err != nil {
			return js.Undefined(), "", opfsError(err)
		}
		self.aside = aside
	}
	self.asideCount += 1
	return self.aside, strconv.Itoa(self.asideCount), nil
}

// Gives the readers of a file about to be replaced a copy of it, so that the file itself is free to go in the one step
// that replaces it.
func (self *opfsRoot) copyAsideWithLock(node *opfsNode) error {
	aside, asideName, err := self.asideWithLock()
	if err != nil {
		return err
	}
	file, err := awaitBrowser(aside, "getFileHandle", asideName, opfsCreate())
	if err != nil {
		return opfsError(err)
	}
	copied, err := self.openHandle(file)
	if err == nil {
		if err = node.copyTo(copied); err != nil {
			copied.Call("close")
		}
	}
	if err != nil {
		awaitBrowser(aside, "removeEntry", asideName)
		return opfsError(err)
	}
	node.handleLock.Lock()
	defer node.handleLock.Unlock()
	if node.failure == nil {
		node.handle.Call("close")
	}
	node.handle, node.failure = copied, nil
	delete(self.nodes, node.name)
	node.name, node.asideName = "", asideName
	return nil
}

// Removes a file. One that is open moves aside, for its readers.
func (self *opfsRoot) Remove(name string) error {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.standsWithLock(); err != nil {
		return err
	}
	file, err := self.fileWithLock(name)
	if err != nil {
		return err
	}
	node := self.nodes[name]
	if node == nil {
		parent, base, err := self.parentWithLock(name)
		if err != nil {
			return err
		}
		_, err = awaitBrowser(parent, "removeEntry", base)
		return self.nameErrorWithLock(err)
	}
	aside, asideName, err := self.asideWithLock()
	if err != nil {
		return err
	}
	if err := self.moveOpenWithLock(node, file, aside, asideName); err != nil {
		return err
	}
	delete(self.nodes, name)
	node.name, node.asideName = "", asideName
	return nil
}

// Removes a directory that holds nothing.
func (self *opfsRoot) RemoveDirectory(name string) error {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.standsWithLock(); err != nil {
		return err
	}
	if _, err := self.openDirectoryWithLock(name); err != nil {
		return err
	}
	parent, base, err := self.parentWithLock(name)
	if err != nil {
		return err
	}
	if _, err := awaitBrowser(parent, "removeEntry", base); err != nil {
		return self.nameErrorWithLock(err)
	}
	self.forgetDirectoryWithLock(name)
	return nil
}

// Makes one directory.
func (self *opfsRoot) MakeDirectory(name string) error {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.freeWithLock(name); err != nil {
		return err
	}
	parent, base, err := self.parentWithLock(name)
	if err != nil {
		return err
	}
	_, err = awaitBrowser(parent, "getDirectoryHandle", base, opfsCreate())
	return self.nameErrorWithLock(err)
}

// Says whether the directory stands: a browser has no call that makes its names durable (the file's comment).
func (self *opfsRoot) SyncDirectory(name string) error {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	_, err := self.standingDirectoryWithLock(name)
	return err
}

// A directory as the browser finds it now, where a file is no directory.
func (self *opfsRoot) standingDirectoryWithLock(name string) (js.Value, error) {
	if err := self.standsWithLock(); err != nil {
		return js.Undefined(), err
	}
	if name == "." {
		return self.store, nil
	}
	handle, err := self.openDirectoryWithLock(name)
	if errors.Is(err, errOpfsKind) {
		err = fmt.Errorf("storage: %w", fs.ErrNotExist)
	}
	return handle, err
}

// A directory open to read its names.
func (self *opfsRoot) OpenDirectory(name string) (sidecar.StorageDirectory, error) {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	handle, err := self.standingDirectoryWithLock(name)
	if err != nil {
		return nil, err
	}
	names, err := callBrowser(handle, "entries")
	if err != nil {
		return nil, opfsError(err)
	}
	return &opfsDirectory{names: names}, nil
}

// Takes the store's lock, and clears away the open files a Worker that ended left without a name.
func (self *opfsRoot) Lock(name string) (io.Closer, error) {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.standsWithLock(); err != nil {
		return nil, err
	}
	parent, base, err := self.parentWithLock(name)
	if err != nil {
		return nil, err
	}
	heldName := self.directory + "/" + name
	if !self.opfs.takeLock(heldName) {
		return nil, fmt.Errorf("%w: in this Worker", sidecar.ErrStorageHeld)
	}
	handle, err := func() (js.Value, error) {
		file, err := awaitBrowser(parent, "getFileHandle", base, opfsCreate())
		if err != nil {
			return js.Undefined(), err
		}
		return self.openHandle(file)
	}()
	if err == nil {
		_, err = awaitBrowser(self.above, "removeEntry", self.directory+opfsOpenSuffix, map[string]any{"recursive": true})
		if isBrowserError(err, "NotFoundError") {
			err = nil
		}
		if err != nil {
			handle.Call("close")
		}
	}
	if err != nil {
		self.opfs.releaseLock(heldName)
		return nil, opfsError(err)
	}
	self.lockName, self.aside = name, js.Undefined()
	return &opfsLock{opfs: self.opfs, name: heldName, handle: handle}, nil
}

// The browser's own File of a file nobody has open. It reads the file's bytes as they are asked for, so it holds only
// while the file stands unchanged.
func (self *opfsRoot) browserFile(name string) (js.Value, error) {
	self.namesLock.Lock()
	defer self.namesLock.Unlock()
	if err := self.standsWithLock(); err != nil {
		return js.Undefined(), err
	}
	handle, err := self.fileWithLock(name)
	if err != nil {
		return js.Undefined(), err
	}
	file, err := awaitBrowser(handle, "getFile")
	return file, self.nameErrorWithLock(err)
}

// The origin's quota and what is left of it, which the browser says for all of the origin's data together.
func (self *opfsRoot) DiskSpace() (*sidecar.StorageDiskSpace, error) {
	estimate, err := awaitBrowser(js.Global().Get("navigator").Get("storage"), "estimate")
	if err != nil {
		return nil, opfsError(err)
	}
	quota, usage := opfsByteCount(estimate.Get("quota")), opfsByteCount(estimate.Get("usage"))
	return &sidecar.StorageDiskSpace{ByteCount: quota, FreeByteCount: max(0, quota-usage)}, nil
}

// Nothing to release: a directory of the browser's needs no closing, and open files stay readable.
func (self *opfsRoot) Close() error {
	return nil
}

// A store's lock while it is held.
type opfsLock struct {
	opfs   *opfsFs
	name   string
	handle js.Value
	once   sync.Once
}

// Lets the lock go.
func (self *opfsLock) Close() error {
	self.once.Do(func() {
		self.handle.Call("close")
		self.opfs.releaseLock(self.name)
	})
	return nil
}

// The memory a store's reads and writes pass through on the browser's side, one of them at a time.
type opfsBuffer struct {
	stateLock sync.Mutex
	array     js.Value
	byteCount int
}

func newOpfsBuffer(byteCount int) *opfsBuffer {
	return &opfsBuffer{array: js.Global().Get("Uint8Array").New(byteCount), byteCount: byteCount}
}

// The buffer's first byteCount bytes.
func (self *opfsBuffer) viewWithLock(byteCount int) js.Value {
	return self.array.Call("subarray", 0, byteCount)
}

// Reads up to p's length, and no more than the buffer's, at offset of the handle's file.
func (self *opfsBuffer) readAt(handle js.Value, p []byte, offset int64) (int, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	view := self.viewWithLock(min(len(p), self.byteCount))
	count, err := callBrowser(handle, "read", view, map[string]any{"at": offset})
	if err != nil {
		return 0, err
	}
	return js.CopyBytesToGo(p[:count.Int()], view), nil
}

// Writes as much of p as the buffer takes at offset of the handle's file.
func (self *opfsBuffer) writeAt(handle js.Value, p []byte, offset int64) (int, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	p = p[:min(len(p), self.byteCount)]
	view := self.viewWithLock(len(p))
	js.CopyBytesToJS(view, p)
	count, err := callBrowser(handle, "write", view, map[string]any{"at": offset})
	if err != nil {
		return 0, err
	}
	if count.Int() < len(p) {
		// a browser that ran out of room in the middle
		return count.Int(), fmt.Errorf("%w: %d of %d bytes written", sidecar.ErrStorageDiskFull, count.Int(), len(p))
	}
	return len(p), nil
}

// A file that is open, by however many.
type opfsNode struct {
	root *opfsRoot

	// held for each use of the handle, and while the file moves
	handleLock sync.Mutex
	handle     js.Value
	// why the file could not be opened again after it moved
	failure error

	// under the root's namesLock: its name, "" once it lost it; then its name aside; and how many have it open
	name      string
	asideName string
	openCount int
}

// Its size, by its handle.
func (self *opfsNode) info() (sidecar.StorageFileInfo, error) {
	self.handleLock.Lock()
	defer self.handleLock.Unlock()
	if self.failure != nil {
		return sidecar.StorageFileInfo{}, self.failure
	}
	size, err := callBrowser(self.handle, "getSize")
	if err != nil {
		return sidecar.StorageFileInfo{}, opfsError(err)
	}
	return sidecar.StorageFileInfo{Kind: sidecar.StorageFileRegular, ByteCount: opfsByteCount(size)}, nil
}

func (self *opfsNode) readAt(p []byte, offset int64) (int, error) {
	self.handleLock.Lock()
	defer self.handleLock.Unlock()
	if self.failure != nil {
		return 0, self.failure
	}
	count := 0
	for count < len(p) {
		readCount, err := self.root.buffer.readAt(self.handle, p[count:], offset+int64(count))
		if err != nil {
			return count, opfsError(err)
		}
		if readCount == 0 {
			return count, io.EOF
		}
		count += readCount
	}
	return count, nil
}

func (self *opfsNode) writeAt(p []byte, offset int64) (int, error) {
	self.handleLock.Lock()
	defer self.handleLock.Unlock()
	if self.failure != nil {
		return 0, self.failure
	}
	count := 0
	for count < len(p) {
		writeCount, err := self.root.buffer.writeAt(self.handle, p[count:], offset+int64(count))
		count += writeCount
		if err != nil {
			return count, opfsError(err)
		}
	}
	return count, nil
}

func (self *opfsNode) sync() error {
	self.handleLock.Lock()
	defer self.handleLock.Unlock()
	if self.failure != nil {
		return self.failure
	}
	_, err := callBrowser(self.handle, "flush")
	return opfsError(err)
}

// Copies the whole file to handle, a piece at a time.
func (self *opfsNode) copyTo(handle js.Value) error {
	piece := make([]byte, self.root.opfs.settings.CopyByteCount)
	for offset := int64(0); ; {
		count, err := self.readAt(piece, offset)
		if err != nil && err != io.EOF {
			return err
		}
		for written := 0; written < count; {
			writeCount, writeErr := self.root.buffer.writeAt(handle, piece[written:count], offset+int64(written))
			if writeErr != nil {
				return writeErr
			}
			written += writeCount
		}
		if err == io.EOF {
			return nil
		}
		offset += int64(count)
	}
}

// One opener fewer. The last closes the handle, and a file without a name goes with it.
func (self *opfsNode) release() error {
	self.root.namesLock.Lock()
	defer self.root.namesLock.Unlock()
	self.openCount -= 1
	if self.openCount != 0 {
		return nil
	}
	func() {
		self.handleLock.Lock()
		defer self.handleLock.Unlock()
		if self.failure == nil {
			self.handle.Call("close")
			self.failure = fs.ErrClosed
		}
	}()
	if self.name != "" {
		delete(self.root.nodes, self.name)
		return nil
	}
	// what will not go is cleared away at the next lock
	awaitBrowser(self.root.aside, "removeEntry", self.asideName)
	return nil
}

// One opening of a file.
type opfsFile struct {
	node       *opfsNode
	isWritable bool
	isClosed   bool
}

// Reads at offset, io.EOF where the file ends before p does.
func (self *opfsFile) ReadAt(p []byte, offset int64) (int, error) {
	if self.isClosed {
		return 0, fs.ErrClosed
	}
	if offset < 0 {
		return 0, errors.New("storage: a read before a file's start")
	}
	return self.node.readAt(p, offset)
}

// Writes at offset.
func (self *opfsFile) WriteAt(p []byte, offset int64) (int, error) {
	if self.isClosed {
		return 0, fs.ErrClosed
	}
	if !self.isWritable || offset < 0 {
		return 0, errors.New("storage: a write to a file open to read, or before its start")
	}
	return self.node.writeAt(p, offset)
}

// The open file's own size, whatever its name stands for since.
func (self *opfsFile) Info() (sidecar.StorageFileInfo, error) {
	if self.isClosed {
		return sidecar.StorageFileInfo{}, fs.ErrClosed
	}
	return self.node.info()
}

// Returns once the browser flushed the file's bytes.
func (self *opfsFile) Sync() error {
	if self.isClosed {
		return fs.ErrClosed
	}
	return self.node.sync()
}

// Closes this opening.
func (self *opfsFile) Close() error {
	if self.isClosed {
		return fs.ErrClosed
	}
	self.isClosed = true
	return self.node.release()
}

// A directory opened as a file, which only says that it is one.
type opfsDirectoryFile struct{}

func (self opfsDirectoryFile) ReadAt(p []byte, offset int64) (int, error) {
	return 0, errOpfsKind
}

func (self opfsDirectoryFile) WriteAt(p []byte, offset int64) (int, error) {
	return 0, errOpfsKind
}

func (self opfsDirectoryFile) Info() (sidecar.StorageFileInfo, error) {
	return sidecar.StorageFileInfo{Kind: sidecar.StorageFileDirectory}, nil
}

func (self opfsDirectoryFile) Sync() error {
	return nil
}

func (self opfsDirectoryFile) Close() error {
	return nil
}

// A directory's names, read from the browser as they are asked for.
type opfsDirectory struct {
	names  js.Value
	isDone bool
}

// Up to count further names. Go wakes once for all of them: each answer's callback asks for the next.
func (self *opfsDirectory) Next(count int) ([]sidecar.StorageDirectoryEntry, error) {
	if count <= 0 {
		return nil, errors.New("storage: a read of no names")
	}
	if self.isDone {
		return nil, io.EOF
	}
	entries := []sidecar.StorageDirectoryEntry{}
	answers := make(chan error, 1)
	var answered, refused js.Func
	ask := func() {
		promise, err := callBrowser(self.names, "next")
		if err != nil {
			answers <- err
			return
		}
		promise.Call("then", answered, refused)
	}
	answered = js.FuncOf(func(this js.Value, args []js.Value) any {
		if args[0].Get("done").Bool() {
			self.isDone = true
			answers <- nil
			return nil
		}
		pair := args[0].Get("value")
		kind := sidecar.StorageFileRegular
		if pair.Index(1).Get("kind").String() == "directory" {
			kind = sidecar.StorageFileDirectory
		}
		entries = append(entries, sidecar.StorageDirectoryEntry{Name: pair.Index(0).String(), Kind: kind})
		if len(entries) == count {
			answers <- nil
			return nil
		}
		ask()
		return nil
	})
	defer answered.Release()
	refused = js.FuncOf(func(this js.Value, args []js.Value) any {
		answers <- browserError(args[0])
		return nil
	})
	defer refused.Release()
	ask()
	if err := <-answers; err != nil {
		return nil, opfsError(err)
	}
	if len(entries) == 0 {
		return nil, io.EOF
	}
	return entries, nil
}

// Nothing to close.
func (self *opfsDirectory) Close() error {
	return nil
}
