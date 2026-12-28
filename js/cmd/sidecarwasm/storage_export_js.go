//go:build js && wasm && sidecar_page

// The export of a Community island from the browser (DESIGN §18.8's Islands row, D-SDK-36; owner decision 816). It is
// the core's export (storage_export.go), sealed files alone, into a folder whose files leave as tar parts: ur.io's page
// gets each part as a File, and saves it as a download or, where the browser lets a page write into a folder the person
// picks, unpacks it there. The unpacked parts are the export's folder as `ur storage import` reads it.
//
//	next     storageExportNext {start} answers {reply, blob}: the reply's JSON with the part's number and size, and the
//	         part. A call with start begins an export and ends any before it. Each call without says that the last part
//	         is saved, which removes it, and waits for the following one; done once there is none
//	parts    whole files alone, so each part is a tar of its own: at most PartByteCount, or one file that is larger. A
//	         part is made in this Worker's private file system, beside the store and never in it, so an export needs
//	         room for one part and the object going into it, which is at most 8 MiB (EVS-FORMAT.md's segments)
//	ends     with the last part, at a cancel, at a sign-out, when another member is enrolled here, and with the Worker.
//	         What an ended Worker left there goes at the next export's start
//	who      a full member device alone, asked again at each call; the manifest is signed by its identity key
//
// The page gets bytes a hosted server would hold: sealed objects, their keys and sizes. No reply names why an export
// failed beyond a code (I-13).

package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strconv"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The part's name in the network's status, and the global's call.
const (
	pageStorageExportComponentName = "storage_export"
	pageStorageExportCallName      = "storageExportNext"
)

// What a store's directory's name takes for its export's parts.
const pageStorageExportSuffix = sidecar.StorageExportRoomSuffix

// What a tar takes beside a file's bytes, at most: its header, a long name's records and the padding, and the end of
// the archive.
const pageStorageExportOverheadByteCount = 8 * 1024

// The reply's codes beside the Worker's own.
const (
	// The browser's quota has no room for a part.
	pageStorageExportCodeNoRoom = "no_room"
	// The browser cleared the store.
	pageStorageExportCodeCleared = "cleared"
)

// Another export of this browser's has the directory for the parts.
var errPageExportRunning = errors.New("an export runs in this browser already")

// The limits of an export from the browser.
type pageStorageExportSettings struct {
	// The largest part, one larger file aside: 256 MB, as the page writes it, under D-SDK-36's 256 MiB. Must be
	// positive.
	PartByteCount int64
}

// Fresh each call.
func defaultPageStorageExportSettings() *pageStorageExportSettings {
	return &pageStorageExportSettings{PartByteCount: 256 * 1000 * 1000}
}

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageStorageExportComponentName, start: startPageStorageExports})
	registerPageCall(pageStorageExportCallName, func(worker *pageWorker, args []js.Value) js.Value {
		requestJson, ok := stringArgument(args)
		return newBrowserPromise(func() (js.Value, error) {
			if !ok {
				return js.Undefined(), errPageCall("storageExportNext takes its request as a JSON string")
			}
			reply, blob := worker.storageExportNext(worker.ctx, []byte(requestJson))
			return js.ValueOf(map[string]any{"reply": string(reply), "blob": blob}), nil
		})
	})
}

// What the page asks.
type pageStorageExportRequest struct {
	Id        string `json:"id"`
	Operation string `json:"op"`
	// A new export; false for the next part of the one under way.
	Start bool `json:"start,omitempty"`
	// Ends the one under way.
	Cancel bool `json:"cancel,omitempty"`
}

// What the page gets.
type pageStorageExportReply struct {
	Id     string                 `json:"id"`
	Ok     bool                   `json:"ok"`
	Code   string                 `json:"code,omitempty"`
	Export *pageStorageExportView `json:"export,omitempty"`
}

// Where an export stands.
type pageStorageExportView struct {
	// The part beside this reply, from 1, and its bytes; 0 for none.
	Part          int   `json:"part,omitempty"`
	PartByteCount int64 `json:"part_byte_count,omitempty"`
	// No part follows this reply, or, with a part, the one beside it.
	Done bool `json:"done,omitempty"`
	// What the store's snapshot has listed so far.
	ObjectCount int64 `json:"object_count"`
	ByteCount   int64 `json:"byte_count"`
	// With Done: how much of the store couldn't be read any more and is missing in the export (StorageExportResult.LeftOut).
	LeftOutCount int64 `json:"left_out_count,omitempty"`
}

// The network's exports, one at a time. Safe for concurrent use.
type pageStorageExports struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *pageStorageExportSettings
	// the enrolled full member now, or the one whose browser was removed and still keeps the storage, and false when there
	// is none
	current func(ctx context.Context) (pageRunIdentity, bool)
	// the directory the parts are made in
	openStaging func() (*opfsRoot, error)
	// held by whichever export has that directory, one into a folder or as parts of the storage screen's
	// (storage_acts_js.go) too
	roomLock *sync.Mutex
	// the core's export into a folder
	export func(ctx context.Context, folder sidecar.StorageFolder, progress func(sidecar.StorageExportProgress)) (*sidecar.StorageExportResult, error)

	// held through a call, so that parts are answered in order
	callLock sync.Mutex

	stateLock sync.Mutex
	// the export under way, nil for none, changed under both locks
	running *pageStorageExportRun
}

func startPageStorageExports(network *pageNetwork) (pageComponent, error) {
	if network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	ctx, cancel := context.WithCancel(network.ctx)
	disk := newOpfsFs(sidecar.SidecarInstanceForMember(network.networkId, network.memberId), defaultOpfsSettings())
	return &pageStorageExports{
		ctx:      ctx,
		cancel:   cancel,
		settings: defaultPageStorageExportSettings(),
		current:  network.exportingMember,
		openStaging: func() (*opfsRoot, error) {
			root, err := disk.OpenStorageRoot(network.networkId.String() + pageStorageExportSuffix)
			if err != nil {
				return nil, err
			}
			return root.(*opfsRoot), nil
		},
		roomLock: &network.exportRoomLock,
		export:   network.local.StorageExport,
	}, nil
}

// The opened network's exports, nil where none started or a quick burner is open.
func (self *pageWorker) storageExports() *pageStorageExports {
	network := self.current()
	if network == nil || network.burner != nil {
		return nil
	}
	for _, entry := range network.components {
		if entry.name == pageStorageExportComponentName {
			exports, _ := entry.component.(*pageStorageExports)
			return exports
		}
	}
	return nil
}

// storageExportNext: the reply's JSON and, where it names a part, the part as a File; null otherwise.
func (self *pageWorker) storageExportNext(ctx context.Context, requestJson []byte) ([]byte, js.Value) {
	request := &pageStorageExportRequest{}
	reply := &pageStorageExportReply{}
	part := js.Null()
	if err := json.Unmarshal(requestJson, request); err != nil || !pageRequestIdReadable(request.Id) || request.Start && request.Cancel {
		reply.Code = sidecarworker.CodeInvalid
	} else if exports := self.storageExports(); exports == nil {
		reply.Id, reply.Code = request.Id, sidecarworker.CodeUnavailable
	} else {
		reply.Id = request.Id
		view, file, err := exports.next(ctx, request)
		reply.Ok, reply.Code, reply.Export = err == nil, pageStorageExportCode(err), view
		if err == nil && view.Part != 0 {
			part = file
		}
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		return []byte(`{"ok":false,"code":"failed"}`), js.Null()
	}
	return encoded, part
}

// Ends the export under way, as a sign-out does.
func (self *pageStorageExports) SignedOut() {
	self.Close()
}

// Ends the export under way and takes no other, and returns once nothing of it is left: the Worker may end right after.
func (self *pageStorageExports) Close() {
	// a call that waits for a part answers now
	self.cancel()
	self.callLock.Lock()
	defer self.callLock.Unlock()
	if run := self.underWay(); run != nil {
		self.end(run)
	}
}

// The code of err, "" for nil.
func pageStorageExportCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errPageView), errors.Is(err, errPageExportRunning), errors.Is(err, sidecar.ErrStorageExportIncomplete),
		errors.Is(err, sidecar.ErrStorageUnsupported):
		return sidecarworker.CodeUnavailable
	case errors.Is(err, context.Canceled):
		return sidecarworker.CodeCancelled
	case errors.Is(err, sidecar.ErrStorageDiskFull):
		return pageStorageExportCodeNoRoom
	case errors.Is(err, errOpfsCleared):
		return pageStorageExportCodeCleared
	}
	return sidecarworker.CodeFailed
}

// Answers one request: see the file header.
func (self *pageStorageExports) next(ctx context.Context, request *pageStorageExportRequest) (*pageStorageExportView, js.Value, error) {
	if run := self.underWay(); run != nil && (request.Start || request.Cancel) {
		// a call that waits for a part answers now, and lets this one in
		run.cancel()
	}
	self.callLock.Lock()
	defer self.callLock.Unlock()
	identity, admitted := self.current(ctx)
	run := self.underWay()
	if run != nil && (request.Start || request.Cancel || !admitted || run.identity != identity) {
		self.end(run)
		run = nil
	}
	if !admitted || self.ctx.Err() != nil {
		return nil, js.Null(), errPageView
	}
	if request.Cancel {
		return &pageStorageExportView{Done: true}, js.Null(), nil
	}
	if request.Start {
		var err error
		if run, err = self.start(identity); err != nil {
			return nil, js.Null(), err
		}
	}
	if run == nil {
		return nil, js.Null(), context.Canceled
	}
	view, file, err := run.next(ctx)
	if err != nil || view.Part == 0 {
		self.end(run)
	}
	return view, file, err
}

func (self *pageStorageExports) underWay() *pageStorageExportRun {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.running
}

// Ends run, the one under way, and returns once nothing of it is left.
func (self *pageStorageExports) end(run *pageStorageExportRun) {
	run.cancel()
	<-run.done
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.running = nil
}

// Begins an export for identity, in a directory cleared of what an earlier one left.
func (self *pageStorageExports) start(identity pageRunIdentity) (*pageStorageExportRun, error) {
	if !self.roomLock.TryLock() {
		return nil, errPageExportRunning
	}
	staging, err := self.openStaging()
	if err == nil {
		err = clearPageStorageExportParts(staging)
	}
	if err != nil {
		self.roomLock.Unlock()
		return nil, err
	}
	ctx, cancel := context.WithCancel(self.ctx)
	run := &pageStorageExportRun{
		identity: identity,
		ctx:      ctx,
		cancel:   cancel,
		staging:  staging,
		parts:    make(chan *pageStorageExportPart),
		saved:    make(chan struct{}),
		done:     make(chan struct{}),
	}
	folder := &pageStorageExportFolder{staging: staging, partByteCount: self.settings.PartByteCount, handOver: run.handOver}
	go func() {
		defer close(run.done)
		defer self.roomLock.Unlock()
		result, err := self.export(ctx, folder, run.progressed)
		if err == nil {
			run.exported(result)
			err = folder.finish()
		}
		folder.abandon()
		// the last part went when the page asked for one more, and what a failure left goes here
		run.err = errors.Join(err, clearPageStorageExportParts(staging))
	}()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.running = run
	return run, nil
}

// Removes every file of a directory of parts.
func clearPageStorageExportParts(staging *opfsRoot) error {
	return clearPageStaging(staging, defaultPageStorageFolderSettings().ListPageCount)
}

// One export under way.
type pageStorageExportRun struct {
	identity pageRunIdentity
	ctx      context.Context
	cancel   context.CancelFunc
	staging  *opfsRoot
	// each part once it is whole, and the page's word that it saved the last
	parts chan *pageStorageExportPart
	saved chan struct{}
	// closed once the export ended, err being why, nil for all of it
	done chan struct{}
	err  error
	// a part is with the page. The callers' own, under the exports' callLock
	isOut bool

	stateLock sync.Mutex
	progress  sidecar.StorageExportProgress
	// once the store is read to its end
	leftOutCount int64
}

func (self *pageStorageExportRun) exported(result *sidecar.StorageExportResult) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if result != nil {
		self.leftOutCount = int64(min(result.Manifest.GetLeftOutCount(), uint64(1)<<62))
	}
}

func (self *pageStorageExportRun) progressed(progress sidecar.StorageExportProgress) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.progress = progress
}

// Gives part to the page's next call, and returns once the page saved it.
func (self *pageStorageExportRun) handOver(part *pageStorageExportPart) error {
	select {
	case self.parts <- part:
	case <-self.ctx.Done():
		return self.ctx.Err()
	}
	select {
	case <-self.saved:
		return nil
	case <-self.ctx.Done():
		return self.ctx.Err()
	}
}

// The next part, or the end.
func (self *pageStorageExportRun) next(ctx context.Context) (*pageStorageExportView, js.Value, error) {
	if self.isOut {
		self.isOut = false
		select {
		case self.saved <- struct{}{}:
		case <-self.done:
		case <-ctx.Done():
			return nil, js.Null(), ctx.Err()
		}
	}
	select {
	case part := <-self.parts:
		file, err := self.staging.BrowserFile(part.name)
		if err != nil {
			return nil, js.Null(), err
		}
		self.isOut = true
		view := self.view()
		view.Part, view.PartByteCount, view.Done = part.number, part.byteCount, part.isLast
		if view.Done {
			view.LeftOutCount = self.leftOut()
		}
		return view, file, nil
	case <-self.done:
		if self.err != nil {
			return nil, js.Null(), self.err
		}
		view := self.view()
		view.Done, view.LeftOutCount = true, self.leftOut()
		return view, js.Null(), nil
	case <-ctx.Done():
		return nil, js.Null(), ctx.Err()
	}
}

func (self *pageStorageExportRun) leftOut() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.leftOutCount
}

func (self *pageStorageExportRun) view() *pageStorageExportView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &pageStorageExportView{ObjectCount: self.progress.ObjectCount, ByteCount: self.progress.ByteCount}
}

// A part once it is whole.
type pageStorageExportPart struct {
	name      string
	number    int
	byteCount int64
	isLast    bool
}

// A folder whose files leave as the files of tar parts: the core's export writes each once and reads none back, so it
// holds none. Each file is written beside the parts first, since a tar names a file's size before its bytes.
type pageStorageExportFolder struct {
	staging       *opfsRoot
	partByteCount int64
	// takes a whole part, and returns once it may be removed
	handOver func(part *pageStorageExportPart) error

	stateLock sync.Mutex
	fileCount int
	partCount int
	// the part being written, nil for none
	part *pageStorageExportOpenPart
}

var _ sidecar.StorageFolder = (*pageStorageExportFolder)(nil)

// The part being written.
type pageStorageExportOpenPart struct {
	name      string
	file      sidecar.StorageFile
	output    *io.OffsetWriter
	archive   *tar.Writer
	byteCount int64
}

// A new file, which goes into a part at its Commit.
func (self *pageStorageExportFolder) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	stagedName := func() string {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.fileCount += 1
		return "file-" + strconv.Itoa(self.fileCount)
	}()
	file, err := self.staging.CreateFile(stagedName)
	if err != nil {
		return nil, err
	}
	return &pageStorageExportWriter{folder: self, name: name, stagedName: stagedName, file: file}, nil
}

// None: what this folder took is with the page.
func (self *pageStorageExportFolder) OpenFile(name string) (io.ReadCloser, int64, error) {
	return nil, 0, fs.ErrNotExist
}

// None, as OpenFile.
func (self *pageStorageExportFolder) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	return nil
}

// Copies a staged file into the part being written, after giving that part away where it has no room for it.
func (self *pageStorageExportFolder) add(name string, file sidecar.StorageFile, byteCount int64) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.part != nil && self.partByteCount < self.part.byteCount+byteCount+pageStorageExportOverheadByteCount {
		if err := self.finishPartWithLock(false); err != nil {
			return err
		}
	}
	if self.part == nil {
		self.partCount += 1
		partName := "part-" + strconv.Itoa(self.partCount)
		partFile, err := self.staging.CreateFile(partName)
		if err != nil {
			return err
		}
		output := io.NewOffsetWriter(partFile, 0)
		self.part = &pageStorageExportOpenPart{name: partName, file: partFile, output: output, archive: tar.NewWriter(output)}
	}
	if err := self.part.archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: byteCount, Mode: 0o600, Format: tar.FormatPAX}); err != nil {
		return err
	}
	if _, err := io.Copy(self.part.archive, io.NewSectionReader(file, 0, byteCount)); err != nil {
		return err
	}
	if err := self.part.archive.Flush(); err != nil {
		return err
	}
	written, err := self.part.output.Seek(0, io.SeekCurrent)
	self.part.byteCount = written
	return err
}

// Ends the part being written, gives it away, and removes it once the page saved it.
func (self *pageStorageExportFolder) finishPartWithLock(isLast bool) error {
	part := self.part
	if err := part.archive.Close(); err != nil {
		return err
	}
	byteCount, err := part.output.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if err := part.file.Sync(); err != nil {
		return err
	}
	self.part = nil
	if err := part.file.Close(); err != nil {
		return err
	}
	if err := self.handOver(&pageStorageExportPart{name: part.name, number: self.partCount, byteCount: byteCount, isLast: isLast}); err != nil {
		return err
	}
	return self.staging.Remove(part.name)
}

// Gives the last part away, once the export is whole.
func (self *pageStorageExportFolder) finish() error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.part == nil {
		return nil
	}
	return self.finishPartWithLock(true)
}

// Closes the part a failed export was writing.
func (self *pageStorageExportFolder) abandon() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.part != nil {
		self.part.file.Close()
		self.part = nil
	}
}

// A file on its way into a part.
type pageStorageExportWriter struct {
	folder     *pageStorageExportFolder
	name       string
	stagedName string
	file       sidecar.StorageFile
	byteCount  int64
	isEnded    bool
}

func (self *pageStorageExportWriter) Write(p []byte) (int, error) {
	if self.isEnded {
		return 0, fs.ErrClosed
	}
	count, err := self.file.WriteAt(p, self.byteCount)
	self.byteCount += int64(count)
	return count, err
}

// Puts the file into a part whole.
func (self *pageStorageExportWriter) Commit() error {
	if self.isEnded {
		return fs.ErrClosed
	}
	err := self.folder.add(self.name, self.file, self.byteCount)
	return errors.Join(err, self.close())
}

// Discards the file.
func (self *pageStorageExportWriter) Abort() {
	if !self.isEnded {
		self.close()
	}
}

func (self *pageStorageExportWriter) close() error {
	self.isEnded = true
	return errors.Join(self.file.Close(), self.folder.staging.Remove(self.stagedName))
}
