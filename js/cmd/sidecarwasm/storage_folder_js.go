//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The folders a browser's export is written to and its import reads (sidecar DESIGN §18.8's Islands; D-SDK-36, D-EVS-79),
// each sidecar's StorageFolder. The Worker holds the island, and the page, another origin, holds what the person picked,
// so a sealed file crosses between them and nothing else does:
//
//	pagePort          one MessagePort to the page. The Worker posts {call, op, ...} and the page answers {call, ok, code,
//	                  value}; {cancel: true} from the page, or the act's end, ends every call
//	pagePortFolder    the folder the person picked by showDirectoryPicker(), which the page writes, reads and lists for the
//	                  Worker, so a killed export goes on where it stopped
//	pageTarParts      a browser without that call: tar parts of at most PartByteCount, each made in the origin private file
//	                  system beside the island and deleted once the page said the person saved it. An object is never cut in
//	                  two, so each part unpacks by itself, and all of them into the one export directory
//	pagePickedFiles   what an import reads: the files of a picked folder, or those parts, read in place
//
// Every call waits on the browser or the page, so none may run inside a js.FuncOf callback (async_js.go).

package main

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

var (
	// The page ended the act, or answered what is no answer.
	errPageFolderEnded = errors.New("the page ended the transfer")
	// The page could not do what the Worker asked of the person's folder.
	errPageFolderRefused = errors.New("the browser refused the folder")
	// The person picked more than an import reads, or files that are no export's.
	errPagePickedFiles = errors.New("the picked files are no export")
)

// The bounds of a browser's export and import.
type pageStorageFolderSettings struct {
	// The most bytes of one tar part: 256 MiB (D-SDK-36). Must be past the store's longest object with its headers.
	PartByteCount int64
	// The most bytes one message or one read of a file carries: 1 MiB. Must be positive.
	TransferByteCount int
	// The names one answer of the page's list, or one read of the staging directory, carries at most: 256. Must be
	// positive.
	ListPageCount int
	// The files an import takes, across every part: 1,048,576. Must be positive.
	FileMaxCount int
}

// The values in the settings' comments.
func defaultPageStorageFolderSettings() *pageStorageFolderSettings {
	return &pageStorageFolderSettings{
		PartByteCount:     256 * 1024 * 1024,
		TransferByteCount: 1024 * 1024,
		ListPageCount:     256,
		FileMaxCount:      1024 * 1024,
	}
}

// The Worker's end of one act's MessagePort.
type pagePort struct {
	port      js.Value
	onMessage js.Func
	// closed once the page cancelled or the act ended
	ended     chan struct{}
	endedOnce sync.Once

	stateLock sync.Mutex
	callCount int
	// the calls not answered yet, each with room for its one answer
	calls map[int]chan js.Value
}

// Takes the page's port, or errPageFolderRefused where value is none.
func newPagePort(value js.Value) (*pagePort, error) {
	portType := js.Global().Get("MessagePort")
	if value.Type() != js.TypeObject || portType.Type() != js.TypeFunction || !value.InstanceOf(portType) {
		return nil, errPageFolderRefused
	}
	self := &pagePort{port: value, ended: make(chan struct{}), calls: map[int]chan js.Value{}}
	self.onMessage = js.FuncOf(func(this js.Value, args []js.Value) any {
		if 0 < len(args) {
			self.receive(args[0].Get("data"))
		}
		return nil
	})
	value.Set("onmessage", self.onMessage)
	return self, nil
}

// One message of the page's, on the event loop: never waits.
func (self *pagePort) receive(message js.Value) {
	if message.Type() != js.TypeObject {
		return
	}
	if message.Get("cancel").Truthy() {
		self.end()
		return
	}
	call := message.Get("call")
	if call.Type() != js.TypeNumber {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	answers, ok := self.calls[call.Int()]
	if ok {
		delete(self.calls, call.Int())
		answers <- message
	}
}

// Ends every call, now and from here on.
func (self *pagePort) end() {
	self.endedOnce.Do(func() { close(self.ended) })
}

// Whether the page cancelled, or the act ended.
func (self *pagePort) hasEnded() bool {
	select {
	case <-self.ended:
		return true
	default:
		return false
	}
}

// Ends the act: the page hears that no call follows.
func (self *pagePort) Close() {
	self.end()
	self.port.Set("onmessage", js.Null())
	self.port.Call("close")
	self.onMessage.Release()
}

// Tells the page, which answers nothing.
func (self *pagePort) tell(message map[string]any) {
	if !self.hasEnded() {
		self.port.Call("postMessage", js.ValueOf(message))
	}
}

// Asks the page for operation and waits for its answer's value, the values in transfer moving to the page with it.
func (self *pagePort) call(ctx context.Context, operation string, fields map[string]any, transfer ...any) (js.Value, error) {
	answers := make(chan js.Value, 1)
	self.stateLock.Lock()
	self.callCount += 1
	call := self.callCount
	self.calls[call] = answers
	self.stateLock.Unlock()
	defer func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.calls, call)
	}()
	message := map[string]any{"call": call, "op": operation}
	for name, value := range fields {
		message[name] = value
	}
	if _, err := callBrowser(func() js.Value { return self.port.Call("postMessage", js.ValueOf(message), js.ValueOf(transfer)) }); err != nil {
		return js.Undefined(), err
	}
	select {
	case answer := <-answers:
		if ok := answer.Get("ok"); ok.Type() != js.TypeBoolean || !ok.Bool() {
			return js.Undefined(), pageFolderError(operation, answer.Get("code"))
		}
		return answer.Get("value"), nil
	case <-self.ended:
		return js.Undefined(), errPageFolderEnded
	case <-ctx.Done():
		return js.Undefined(), ctx.Err()
	}
}

// What the page's refusal of operation is to the export: a missing file, a full disk, a folder taken back, or a refusal.
func pageFolderError(operation string, code js.Value) error {
	if code.Type() == js.TypeString {
		switch code.String() {
		case "missing":
			return fmt.Errorf("the picked folder: %s: %w", operation, fs.ErrNotExist)
		case "full":
			return fmt.Errorf("the picked folder: %s: %w", operation, syscall.ENOSPC)
		case "denied":
			return fmt.Errorf("the picked folder: %s: %w", operation, fs.ErrPermission)
		}
	}
	return fmt.Errorf("%w: %s", errPageFolderRefused, operation)
}

// The folder the person picked, which the page holds. Safe for concurrent use.
type pagePortFolder struct {
	ctx      context.Context
	port     *pagePort
	settings *pageStorageFolderSettings
}

var _ sidecar.StorageFolder = (*pagePortFolder)(nil)
var _ sidecar.StorageFolderRemover = (*pagePortFolder)(nil)

// A new file, which the page puts under its name at Commit.
func (self *pagePortFolder) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	file, err := self.port.call(self.ctx, "create", map[string]any{"name": name})
	if err != nil {
		return nil, err
	}
	return &pagePortWriter{folder: self, file: file}, nil
}

// The file at name, read from the browser's File of it.
func (self *pagePortFolder) OpenFile(name string) (io.ReadCloser, int64, error) {
	file, err := self.port.call(self.ctx, "open", map[string]any{"name": name})
	if err != nil {
		return nil, 0, err
	}
	if !pageIsBlob(file) {
		return nil, 0, errPageFolderRefused
	}
	return pageBlobFile(file), int64(file.Get("size").Float()), nil
}

// The files under prefix, a page of names at a time.
func (self *pagePortFolder) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	list, err := self.port.call(self.ctx, "list", map[string]any{"prefix": prefix})
	if err != nil {
		return err
	}
	defer self.port.tell(map[string]any{"op": "end_list", "list": list})
	for {
		page, err := self.port.call(self.ctx, "next", map[string]any{"list": list, "count": self.settings.ListPageCount})
		if err != nil {
			return err
		}
		files := page.Get("files")
		if files.Type() != js.TypeObject {
			return errPageFolderRefused
		}
		for i := range files.Length() {
			file := files.Index(i)
			name, byteCount := file.Get("name"), file.Get("size")
			if name.Type() != js.TypeString || byteCount.Type() != js.TypeNumber {
				return errPageFolderRefused
			}
			if err := visit(name.String(), int64(byteCount.Float())); err != nil {
				return err
			}
		}
		if page.Get("done").Truthy() {
			return nil
		}
	}
}

// Removes the file at name.
func (self *pagePortFolder) RemoveFile(name string) error {
	_, err := self.port.call(self.ctx, "remove", map[string]any{"name": name})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// A file the page is writing.
type pagePortWriter struct {
	folder *pagePortFolder
	file   js.Value
	ended  bool
}

// Hands p to the page a transfer at a time, each taken before the next is sent.
func (self *pagePortWriter) Write(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		count := min(len(p)-written, self.folder.settings.TransferByteCount)
		data := bytesToJs(p[written : written+count])
		if _, err := self.folder.port.call(self.folder.ctx, "write", map[string]any{"file": self.file, "data": data}, data.Get("buffer")); err != nil {
			return written, err
		}
		written += count
	}
	return written, nil
}

// Puts the file under its name.
func (self *pagePortWriter) Commit() error {
	self.ended = true
	_, err := self.folder.port.call(self.folder.ctx, "commit", map[string]any{"file": self.file})
	return err
}

// Discards the file, unless it was put.
func (self *pagePortWriter) Abort() {
	if !self.ended {
		self.ended = true
		self.folder.port.tell(map[string]any{"op": "abort", "file": self.file})
	}
}

// What a tar entry takes beside its bytes at most: its header, a longer name's own entry, and the padding of both.
const pageTarEntryByteCount = 5 * 512

// What ends a tar file.
const pageTarEndByteCount = 2 * 512

// The tar parts of an export, made one at a time in staging. Safe for concurrent use.
type pageTarParts struct {
	ctx      context.Context
	port     *pagePort
	settings *pageStorageFolderSettings
	staging  *opfsRoot

	stateLock sync.Mutex
	// the part being made, nil between parts, its name in staging and how much of it is written
	part          sidecar.StorageFile
	partName      string
	partByteCount int64
	partCount     int
	// the files names were given, and those free again
	spoolCount int
	spools     []*pageTarSpool
	err        error
}

var _ sidecar.StorageFolder = (*pageTarParts)(nil)

// The parts of an export whose files are staged in staging, which holds nothing yet (clearPageStaging).
func newPageTarParts(ctx context.Context, port *pagePort, staging *opfsRoot, settings *pageStorageFolderSettings) *pageTarParts {
	return &pageTarParts{ctx: ctx, port: port, settings: settings, staging: staging}
}

// Removes every file of staging: what an export that ended, or was killed, left there. Its names are read count at a
// time.
func clearPageStaging(staging *opfsRoot, count int) error {
	directory, err := staging.OpenDirectory(".")
	if err != nil {
		return err
	}
	names := []string{}
	for {
		entries, err := directory.Next(count)
		for _, entry := range entries {
			names = append(names, entry.Name)
		}
		if err != nil {
			directory.Close()
			if !errors.Is(err, io.EOF) {
				return err
			}
			break
		}
	}
	for _, name := range names {
		if err := staging.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

// A file of staging one object is written to before its size is known. It is used again by later objects.
type pageTarSpool struct {
	file sidecar.StorageFile
}

// A new file, spooled in staging until its Commit puts it in a part.
func (self *pageTarParts) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return nil, self.err
	}
	if count := len(self.spools); 0 < count {
		spool := self.spools[count-1]
		self.spools = self.spools[:count-1]
		return &pageTarWriter{parts: self, name: name, spool: spool}, nil
	}
	self.spoolCount += 1
	file, err := self.staging.CreateFile("spool-" + strconv.Itoa(self.spoolCount))
	if err != nil {
		return nil, err
	}
	return &pageTarWriter{parts: self, name: name, spool: &pageTarSpool{file: file}}, nil
}

// None: a part is the person's once made, and each export starts anew.
func (self *pageTarParts) OpenFile(name string) (io.ReadCloser, int64, error) {
	return nil, 0, fs.ErrNotExist
}

// None: see OpenFile.
func (self *pageTarParts) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	return nil
}

// Puts a spooled file in the part being made, or where it holds no more room, in the next. The caller holds stateLock.
func (self *pageTarParts) addWithLock(name string, spool *pageTarSpool, byteCount int64) error {
	entryByteCount := pageTarEntryByteCount + byteCount
	if self.settings.PartByteCount < entryByteCount+pageTarEndByteCount {
		return fmt.Errorf("%w: a file of %d bytes fits no part", errPageFolderRefused, byteCount)
	}
	if self.part != nil && self.settings.PartByteCount < self.partByteCount+entryByteCount+pageTarEndByteCount {
		if err := self.saveWithLock(false); err != nil {
			return err
		}
	}
	if self.part == nil {
		self.partCount += 1
		directory, _, _ := strings.Cut(name, "/")
		self.partName = fmt.Sprintf("%s.part-%d.tar", directory, self.partCount)
		part, err := self.staging.CreateFile(self.partName)
		if err != nil {
			return err
		}
		self.part, self.partByteCount = part, 0
	}
	writer := tar.NewWriter(pageTarPartWriter{parts: self})
	if err := writer.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: byteCount, Mode: 0600}); err != nil {
		return err
	}
	if _, err := io.CopyBuffer(struct{ io.Writer }{Writer: writer}, io.NewSectionReader(spool.file, 0, byteCount), make([]byte, self.settings.TransferByteCount)); err != nil {
		return err
	}
	// the entry's padding, and never the archive's end, which saveWithLock writes
	return writer.Flush()
}

// Ends the part being made, hands it to the page, and deletes it once the person saved it. The caller holds stateLock.
func (self *pageTarParts) saveWithLock(last bool) error {
	if self.part == nil {
		return nil
	}
	if err := tar.NewWriter(pageTarPartWriter{parts: self}).Close(); err != nil {
		return err
	}
	if err := self.part.Close(); err != nil {
		return err
	}
	self.part = nil
	file, err := self.staging.browserFile(self.partName)
	if err != nil {
		return err
	}
	if _, err := self.port.call(self.ctx, "save", map[string]any{"name": self.partName, "file": file, "last": last}); err != nil {
		return err
	}
	return self.staging.Remove(self.partName)
}

// Hands over the last part, once the export is written, and lets go of staging.
func (self *pageTarParts) finish() error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return self.err
	}
	return self.saveWithLock(true)
}

// Closes and clears staging, whatever became of the export.
func (self *pageTarParts) Close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.part != nil {
		self.part.Close()
		self.part = nil
	}
	for _, spool := range self.spools {
		spool.file.Close()
	}
	self.spools = nil
	self.err = errPageFolderEnded
	clearPageStaging(self.staging, self.settings.ListPageCount)
	self.staging.Close()
}

// The end of the part being made.
type pageTarPartWriter struct {
	parts *pageTarParts
}

// Appends p to the part. The caller of the tar writer holds stateLock.
func (self pageTarPartWriter) Write(p []byte) (int, error) {
	n, err := self.parts.part.WriteAt(p, self.parts.partByteCount)
	self.parts.partByteCount += int64(n)
	return n, err
}

// One file of an export on its way into a part.
type pageTarWriter struct {
	parts     *pageTarParts
	name      string
	spool     *pageTarSpool
	byteCount int64
}

// Appends p to the file's spool.
func (self *pageTarWriter) Write(p []byte) (int, error) {
	if self.spool == nil {
		return 0, errPageFolderEnded
	}
	n, err := self.spool.file.WriteAt(p, self.byteCount)
	self.byteCount += int64(n)
	return n, err
}

// Puts the file in a part, which may wait until the person saved the one before.
func (self *pageTarWriter) Commit() error {
	if self.spool == nil {
		return errPageFolderEnded
	}
	self.parts.stateLock.Lock()
	defer self.parts.stateLock.Unlock()
	spool := self.spool
	self.spool = nil
	if self.parts.err != nil {
		spool.file.Close()
		return self.parts.err
	}
	self.parts.spools = append(self.parts.spools, spool)
	if err := self.parts.addWithLock(self.name, spool, self.byteCount); err != nil {
		// a part cut short is no archive: the export ends here
		self.parts.err = err
		return err
	}
	return nil
}

// Discards the file.
func (self *pageTarWriter) Abort() {
	if self.spool == nil {
		return
	}
	self.parts.stateLock.Lock()
	defer self.parts.stateLock.Unlock()
	if self.parts.err != nil {
		self.spool.file.Close()
	} else {
		self.parts.spools = append(self.parts.spools, self.spool)
	}
	self.spool = nil
}

// Whether value is one of the browser's files.
func pageIsBlob(value js.Value) bool {
	return value.Type() == js.TypeObject && value.InstanceOf(js.Global().Get("Blob"))
}

// A browser file open to read from its start.
type pageOpenBlob struct {
	*pageBlobReader
}

// A reader of blob.
func pageBlobFile(blob js.Value) io.ReadCloser {
	return pageOpenBlob{pageBlobReader: newPageBlobReader(blob)}
}

// See pageBlobReader.
func (self pageOpenBlob) Close() error {
	self.pageBlobReader.Close()
	return nil
}

// A browser file read from any place in it, a read at a time.
type pageBlobSeeker struct {
	blob      js.Value
	byteCount int64
	offset    int64
}

// The next bytes from where the last read or Seek ended.
func (self *pageBlobSeeker) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if self.byteCount <= self.offset {
		return 0, io.EOF
	}
	end := min(self.byteCount, self.offset+int64(len(p)))
	buffer, err := awaitBrowserCall(func() js.Value {
		return self.blob.Call("slice", float64(self.offset), float64(end)).Call("arrayBuffer")
	})
	if err != nil {
		return 0, err
	}
	n := js.CopyBytesToGo(p, js.Global().Get("Uint8Array").New(buffer))
	if n == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	self.offset += int64(n)
	return n, nil
}

// Moves the next read.
func (self *pageBlobSeeker) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += self.offset
	case io.SeekEnd:
		offset += self.byteCount
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	self.offset = offset
	return offset, nil
}

// One file an import reads: the whole of blob, or a part's entry of it.
type pagePickedFile struct {
	blob      js.Value
	byteCount int64
}

// What the person picked for an import, by its name in the export's folder. It is never written. Safe for concurrent
// use.
type pagePickedFiles struct {
	files map[string]pagePickedFile
}

var _ sidecar.StorageFolder = (*pagePickedFiles)(nil)

// The files of picked, an array of {name, file}: name the file's path under what the person picked, whose first part is
// the picked folder's own name unless that is the export's, or a part's file name.
func newPagePickedFiles(ctx context.Context, picked js.Value, settings *pageStorageFolderSettings) (*pagePickedFiles, error) {
	if picked.Type() != js.TypeObject || !picked.InstanceOf(js.Global().Get("Array")) || settings.FileMaxCount < picked.Length() {
		return nil, errPagePickedFiles
	}
	self := &pagePickedFiles{files: map[string]pagePickedFile{}}
	for i := range picked.Length() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entry := picked.Index(i)
		if entry.Type() != js.TypeObject {
			return nil, errPagePickedFiles
		}
		name, file := entry.Get("name"), entry.Get("file")
		if name.Type() != js.TypeString || !pageIsBlob(file) {
			return nil, errPagePickedFiles
		}
		if base := name.String()[strings.LastIndex(name.String(), "/")+1:]; strings.HasSuffix(base, ".tar") {
			if err := self.addPart(ctx, file, settings); err != nil {
				return nil, err
			}
			continue
		}
		if err := self.add(name.String(), pagePickedFile{blob: file, byteCount: int64(file.Get("size").Float())}, settings); err != nil {
			return nil, err
		}
	}
	return self, nil
}

// Adds one file, by its name under the folder that holds the export.
func (self *pagePickedFiles) add(name string, file pagePickedFile, settings *pageStorageFolderSettings) error {
	directory, rest, ok := strings.Cut(name, "/")
	if _, _, isExport := sidecar.ParseStorageExportDirectoryName(directory); ok && !isExport {
		name = rest
	}
	if !fs.ValidPath(name) || name == "." {
		return errPagePickedFiles
	}
	if _, taken := self.files[name]; taken || settings.FileMaxCount <= len(self.files) {
		// two files of one name say two things of one object, so neither is read
		return errPagePickedFiles
	}
	self.files[name] = file
	return nil
}

// Adds the files of one tar part, each read in place.
func (self *pagePickedFiles) addPart(ctx context.Context, part js.Value, settings *pageStorageFolderSettings) error {
	seeker := &pageBlobSeeker{blob: part, byteCount: int64(part.Get("size").Float())}
	reader := tar.NewReader(seeker)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", errPagePickedFiles, err)
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg || seeker.byteCount-seeker.offset < header.Size {
			return errPagePickedFiles
		}
		start, end := float64(seeker.offset), float64(seeker.offset+header.Size)
		if err := self.add(header.Name, pagePickedFile{blob: part.Call("slice", start, end), byteCount: header.Size}, settings); err != nil {
			return err
		}
	}
}

// Refuses: an import writes nothing to what it reads.
func (self *pagePickedFiles) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	return nil, fs.ErrPermission
}

// The file at name.
func (self *pagePickedFiles) OpenFile(name string) (io.ReadCloser, int64, error) {
	file, ok := self.files[name]
	if !ok {
		return nil, 0, fs.ErrNotExist
	}
	return pageBlobFile(file.blob), file.byteCount, nil
}

// Every file under prefix.
func (self *pagePickedFiles) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	for name, file := range self.files {
		if prefix != "" && !strings.HasPrefix(name, prefix+"/") {
			continue
		}
		if err := visit(name, file.byteCount); err != nil {
			return err
		}
	}
	return nil
}
