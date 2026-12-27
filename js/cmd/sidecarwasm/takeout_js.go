//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The room for the files of a readable copy that ur.io's page saves (sidecar's takeout.go; sdk's
// sidecar_takeout_source_js.go). The core writes a copy as ZIP files into a folder, and no page has one that it could write
// to. So each file is made in a room of this Worker's own in the browser's private file system, beside the store and never
// in it, and waits there:
//
//	waits   one at a time, in the controller's snapshot (waiting_file). The page takes it with file_take, writes it into
//	        the folder that the person picked or saves it as a download, and says so (the action fileSaved), which removes
//	        it. The core writes on only then
//	sealed  as long as it is here, with a key that nothing but this Worker's memory has (takeout_seal_js.go)
//	room    for one file, and what the core is making beside it. It is there from a copy's first file until the copy ends
//	own     another tab's Worker has another room, and nobody takes this one's files. A Web Lock of its name says that its
//	        Worker lives
//	ends    with the copy, however that ends: whole, cancelled, at a sign-out or a lock, which the core tells the folder
//	        (sidecar's TakeoutFolderEnder), and with the Worker. What a Worker left that ended without a word, as with its
//	        tab, goes at the next start of ur.io's frame, whoever is signed in (loader.js's clearLeftCopies)
//	goes on in this Worker alone: the names and sizes of what the page saved are in its memory, and nowhere else
//
// The page gets each file plain. Nothing is written here before the person said yes in the key origin's own sheet
// (sidecar's takeout_page.go).

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"strconv"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/js/pageworker"
)

const pageTakeoutComponentName = "takeout"

// The Web Lock that a Worker holds for as long as its room is there, before the room's name. loader.js's clearLeftCopies knows
// it by this.
const pageTakeoutLockPrefix = "urnetwork-takeout-"

// How the frame has the name of a file that leaves (the loader's fileNamePattern).
const pageTakeoutKeyPrefix = "page-file-"

type pageTakeoutSettings struct {
	// The largest ZIP file: a browser's download, and what waits here at a time.
	PartByteCount int64
}

// Fresh each call.
func defaultPageTakeoutSettings() *pageTakeoutSettings {
	return &pageTakeoutSettings{PartByteCount: 256 * 1000 * 1000}
}

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageTakeoutComponentName, start: startPageTakeout})
}

// The files of the network's copy. Safe for concurrent use.
type pageTakeout struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *pageTakeoutSettings
	id       string
	// the browser's private files of this member, and what the names of the network's rooms begin with
	disk      *opfsFs
	prefix    string
	callbacks *sidecar.CallbackList[func()]

	// held while the room is opened and while it goes
	roomLock sync.Mutex
	// nil where no copy runs, or none has a file yet
	room *opfsRoot
	// lets go of the room's lock, nil once the room is gone
	release func()

	stateLock sync.Mutex
	// the copy's folder, nil before the first one
	folder *pageTakeoutFolder
	// the files that this Worker made, for names of their own here
	fileCount int
}

var _ sdk.SidecarPageTakeout = (*pageTakeout)(nil)

func startPageTakeout(network *pageNetwork) (pageComponent, error) {
	if network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	disk := newOpfsFs(sidecar.SidecarInstanceForMember(network.networkId, network.memberId), defaultOpfsSettings())
	return newPageTakeout(network.ctx, defaultPageTakeoutSettings(), disk, network.networkId.String()+sidecar.StorageTakeoutRoomSuffix), nil
}

func newPageTakeout(ctx context.Context, settings *pageTakeoutSettings, disk *opfsFs, prefix string) *pageTakeout {
	takeoutCtx, cancel := context.WithCancel(ctx)
	return &pageTakeout{
		ctx: takeoutCtx, cancel: cancel, settings: settings, id: sidecar.NewId().String(), disk: disk, prefix: prefix,
		callbacks: sidecar.NewCallbackList[func()](),
	}
}

// This Worker's room, made for a copy's first file.
func (self *pageTakeout) openRoom() (*opfsRoot, error) {
	self.roomLock.Lock()
	defer self.roomLock.Unlock()
	if err := self.ctx.Err(); err != nil {
		return nil, err
	}
	if self.room != nil {
		return self.room, nil
	}
	if self.release == nil {
		// before the room is there: another tab's start may look at any time
		release, held, err := pageworker.HoldLock(pageTakeoutLockPrefix + self.prefix + self.id)
		if err != nil {
			return nil, err
		}
		if !held {
			return nil, sidecar.ErrStorageHeld
		}
		self.release = release
	}
	root, err := self.disk.OpenStorageRoot(self.prefix + self.id)
	if err != nil {
		return nil, err
	}
	room := root.(*opfsRoot)
	// of a copy whose room couldn't go
	if err := clearPageStorageExportParts(room); err != nil {
		return nil, err
	}
	self.room = room
	return room, nil
}

// Removes this Worker's room with all that is in it. One with a file still open goes at the next call, as the copy ends.
func (self *pageTakeout) closeRoom() {
	self.roomLock.Lock()
	defer self.roomLock.Unlock()
	self.room = nil
	if self.release != nil && self.disk.RemoveStorageRoot(self.prefix+self.id) == nil {
		self.release()
		self.release = nil
	}
}

// The opened network's, nil where none started.
func pageTakeoutOf(network *pageNetwork) *pageTakeout {
	for _, entry := range network.components {
		if takeout, ok := entry.component.(*pageTakeout); ok {
			return takeout
		}
	}
	return nil
}

// Nil for controllers that have none.
func (self *pageControllers) pageTakeout() *pageTakeout {
	if self == nil || self.takeout == nil {
		return nil
	}
	return self.takeout()
}

func (self *pageTakeout) Id() string {
	return self.id
}

func (self *pageTakeout) PartByteCount() int64 {
	return self.settings.PartByteCount
}

func (self *pageTakeout) AddCallback(changed func()) (remove func()) {
	callbackId := self.callbacks.Add(changed)
	return func() { self.callbacks.Remove(callbackId) }
}

func (self *pageTakeout) changed() {
	for _, callback := range self.callbacks.Get() {
		callback()
	}
}

// See sdk.SidecarPageTakeout.
func (self *pageTakeout) Folder(anew bool) (sidecar.StorageFolder, error) {
	if err := self.ctx.Err(); err != nil {
		return nil, err
	}
	last := self.current()
	if last != nil && !anew && last.ctx.Err() == nil {
		return last, nil
	}
	if last != nil {
		last.cancel()
	}
	// what waited is made again, also by a copy that goes on
	ctx, cancel := context.WithCancel(self.ctx)
	folder := &pageTakeoutFolder{takeout: self, ctx: ctx, cancel: cancel, handing: make(chan struct{}, 1), given: map[string]*pageTakeoutGiven{}}
	if last != nil && !anew {
		folder.given = last.givenFiles()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.folder = folder
	return folder, nil
}

func (self *pageTakeout) current() *pageTakeoutFolder {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.folder
}

// A name in this Worker's room that no other file of it has.
func (self *pageTakeout) stagedName() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.fileCount += 1
	return "file-" + strconv.Itoa(self.fileCount)
}

// See sdk.SidecarPageTakeout.
func (self *pageTakeout) Waiting() *sdk.SidecarTakeoutFile {
	folder := self.current()
	if folder == nil {
		return nil
	}
	folder.stateLock.Lock()
	defer folder.stateLock.Unlock()
	if folder.waiting == nil {
		return nil
	}
	file := folder.waiting.file
	return &file
}

// See sdk.SidecarPageTakeout. Nothing for a key that doesn't wait.
func (self *pageTakeout) Saved(key string) {
	folder := self.current()
	if folder == nil {
		return
	}
	folder.stateLock.Lock()
	defer folder.stateLock.Unlock()
	if waiting := folder.waiting; waiting != nil && waiting.file.Key == key && !waiting.isSaved {
		waiting.isSaved = true
		close(waiting.saved)
	}
}

// The file that waits under key, opened, as a Blob. It can be taken again until it is saved.
func (self *pageTakeout) take(key string) (js.Value, bool, error) {
	folder := self.current()
	if folder == nil {
		return js.Null(), false, nil
	}
	waiting := func() *pageTakeoutWaiting {
		folder.stateLock.Lock()
		defer folder.stateLock.Unlock()
		if folder.waiting == nil || folder.waiting.file.Key != key {
			return nil
		}
		return folder.waiting
	}()
	if waiting == nil {
		return js.Null(), false, nil
	}
	sealed, err := waiting.staging.BrowserFile(waiting.stagedName)
	if err != nil {
		return js.Null(), true, err
	}
	file, err := waiting.seal.open(sealed, waiting.file.ByteCount)
	return file, true, err
}

// Ends the copy's wait, as a sign-out does.
func (self *pageTakeout) SignedOut() {
	self.Close()
}

// Ends the wait, takes no other copy and leaves nothing here.
func (self *pageTakeout) Close() {
	self.cancel()
	if folder := self.current(); folder != nil {
		// the file that waited goes first
		folder.handing <- struct{}{}
		defer func() { <-folder.handing }()
	}
	self.closeRoom()
}

// A file that waits for the page.
type pageTakeoutWaiting struct {
	file       sdk.SidecarTakeoutFile
	staging    *opfsRoot
	stagedName string
	seal       *pageTakeoutSeal
	saved      chan struct{}
	isSaved    bool
}

// A file that the page has.
type pageTakeoutGiven struct {
	number    int64
	byteCount int64
}

// The folder that the core writes one copy into. It removes nothing: what it took is the page's.
type pageTakeoutFolder struct {
	takeout *pageTakeout
	ctx     context.Context
	cancel  context.CancelFunc
	// held while a file waits: one at a time
	handing chan struct{}

	stateLock sync.Mutex
	waiting   *pageTakeoutWaiting
	// by the names that the core gave them
	given map[string]*pageTakeoutGiven
}

var (
	_ sidecar.StorageFolder      = (*pageTakeoutFolder)(nil)
	_ sidecar.TakeoutFolderEnder = (*pageTakeoutFolder)(nil)
)

// See sidecar.TakeoutFolderEnder.
func (self *pageTakeoutFolder) CancelCopy() {
	self.cancel()
}

// See sidecar.TakeoutFolderEnder. What the page has is still known, for a copy that goes on.
func (self *pageTakeoutFolder) EndCopy() {
	self.cancel()
	self.takeout.closeRoom()
}

func (self *pageTakeoutFolder) givenFiles() map[string]*pageTakeoutGiven {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	given := map[string]*pageTakeoutGiven{}
	for name, file := range self.given {
		given[name] = file
	}
	return given
}

// A new file, which the page gets at its Commit.
func (self *pageTakeoutFolder) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	if err := self.ctx.Err(); err != nil {
		return nil, err
	}
	staging, err := self.takeout.openRoom()
	if err != nil {
		return nil, err
	}
	seal, err := newPageTakeoutSeal()
	if err != nil {
		return nil, err
	}
	stagedName := self.takeout.stagedName()
	file, err := staging.CreateFile(stagedName)
	if err != nil {
		return nil, err
	}
	return &pageTakeoutWriter{folder: self, name: name, staging: staging, stagedName: stagedName, file: file, sealer: &pageTakeoutSealer{seal: seal, file: file}}, nil
}

// What the page has, by its size alone: its bytes are nowhere here any more.
func (self *pageTakeoutFolder) OpenFile(name string) (io.ReadCloser, int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	given := self.given[name]
	if given == nil {
		return nil, 0, fs.ErrNotExist
	}
	return pageTakeoutGone{}, given.byteCount, nil
}

// What the page has, below the directory prefix.
func (self *pageTakeoutFolder) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	for name, given := range self.givenFiles() {
		if prefix == "" || len(prefix) < len(name) && name[:len(prefix)] == prefix && name[len(prefix)] == '/' {
			if err := visit(name, given.byteCount); err != nil {
				return err
			}
		}
	}
	return nil
}

// Gives a whole file to the page, and returns once the page saved it, or once the copy is cancelled.
func (self *pageTakeoutFolder) handOver(writer *pageTakeoutWriter) error {
	select {
	case self.handing <- struct{}{}:
	case <-self.ctx.Done():
		return self.ctx.Err()
	}
	defer func() { <-self.handing }()
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	waiting := func() *pageTakeoutWaiting {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		number := int64(len(self.given)) + 1
		if given := self.given[writer.name]; given != nil {
			// written again
			number = given.number
		}
		self.waiting = &pageTakeoutWaiting{
			file:       sdk.SidecarTakeoutFile{Key: pageTakeoutKeyPrefix + hex.EncodeToString(key), Path: writer.name, Number: number, ByteCount: writer.byteCount},
			staging:    writer.staging,
			stagedName: writer.stagedName,
			seal:       writer.sealer.seal,
			saved:      make(chan struct{}),
		}
		return self.waiting
	}()
	self.takeout.changed()
	var err error
	select {
	case <-waiting.saved:
	case <-self.ctx.Done():
		err = self.ctx.Err()
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.waiting = nil
		if err == nil {
			self.given[writer.name] = &pageTakeoutGiven{number: waiting.file.Number, byteCount: writer.byteCount}
		}
	}()
	self.takeout.changed()
	return err
}

// A file whose bytes are with the page.
type pageTakeoutGone struct{}

func (self pageTakeoutGone) Read(p []byte) (int, error) {
	return 0, fs.ErrNotExist
}

func (self pageTakeoutGone) Close() error {
	return nil
}

// A file on its way to the page.
type pageTakeoutWriter struct {
	folder     *pageTakeoutFolder
	name       string
	staging    *opfsRoot
	stagedName string
	file       sidecar.StorageFile
	sealer     *pageTakeoutSealer
	// of what is plain
	byteCount int64
	isEnded   bool
}

func (self *pageTakeoutWriter) Write(p []byte) (int, error) {
	if self.isEnded {
		return 0, fs.ErrClosed
	}
	if err := self.folder.ctx.Err(); err != nil {
		return 0, err
	}
	count, err := self.sealer.Write(p)
	self.byteCount += int64(count)
	return count, err
}

// Gives the file to the page whole, and returns once it is saved.
func (self *pageTakeoutWriter) Commit() error {
	if self.isEnded {
		return fs.ErrClosed
	}
	self.isEnded = true
	err := self.sealer.end()
	err = errors.Join(err, self.file.Close())
	if err == nil {
		err = self.folder.handOver(self)
	}
	return errors.Join(err, self.staging.Remove(self.stagedName))
}

// Discards the file. After Commit it does nothing.
func (self *pageTakeoutWriter) Abort() {
	if !self.isEnded {
		self.isEnded = true
		self.file.Close()
		self.staging.Remove(self.stagedName)
	}
}
