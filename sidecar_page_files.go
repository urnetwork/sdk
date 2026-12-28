//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_page_files.go -- the files that pass between ur.io's page and its Worker:
// one the person picked, which a controller reads, and one a controller wrote, which
// the page saves. They are bytes in memory. Each has a name made here, which says
// nothing of the file, and which is the only path a page's controller takes.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
)

const (
	sidecarPageFilePrefix    = "page-file-"
	sidecarPageFileNameBytes = 16
)

var (
	// too large by itself, which its size said before a byte was read
	errSidecarPageFileTooLarge = errors.New("the file is too large")
	// there is no room beside the files that are in use
	errSidecarPageFilesFull = errors.New("other files are still open")
	// no such file, or not one for this
	errSidecarPageFile = errors.New("no such file")
)

type sidecarPageFilesSettings struct {
	FileMaxCount int
	// of one file, and of all of them together
	ByteMaxCount int64
}

func defaultSidecarPageFilesSettings() *sidecarPageFilesSettings {
	return &sidecarPageFilesSettings{
		FileMaxCount: 2,
		// the most the core reads of a program's file, and writes
		ByteMaxCount: 64 * 1024 * 1024,
	}
}

// One file. Its fields are guarded by the holder's lock, and its bytes do not
// change once whole.
type sidecarPageFile struct {
	data []byte
	// what is counted for it: a picked file's size before it is read
	byteCount int64
	// it is all here
	whole bool
	// a controller wrote it, for the page to take. Else the person picked it
	written bool
	// the view it goes with, nil for a picked file that no view opened yet
	view *sidecarPageViewFiles
}

// The files of one enrollment's page. They end with it. Safe for concurrent use.
type sidecarPageFiles struct {
	settings *sidecarPageFilesSettings

	stateLock sync.Mutex
	closed    bool
	files     map[string]*sidecarPageFile
	// the names of the picked files that no view opened yet, the first first
	unopened []string
	// the export that the person picked, nil for none (sidecar_page_folder.go)
	folder *sidecarPageFolder
}

func newSidecarPageFiles(settings *sidecarPageFilesSettings) *sidecarPageFiles {
	return &sidecarPageFiles{settings: settings, files: map[string]*sidecarPageFile{}}
}

// Whether name is one that is made here: no path is.
func sidecarPageFileNameFits(name string) bool {
	digits, ok := strings.CutPrefix(name, sidecarPageFilePrefix)
	return ok && len(digits) == 2*sidecarPageFileNameBytes && strings.Trim(digits, "0123456789abcdef") == ""
}

func newSidecarPageFileName() (string, error) {
	random := make([]byte, sidecarPageFileNameBytes)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return sidecarPageFilePrefix + hex.EncodeToString(random), nil
}

// Makes a place for a file of byteCount, before a byte of it is here.
func (self *sidecarPageFiles) reserve(file *sidecarPageFile) (string, error) {
	name, err := newSidecarPageFileName()
	if err != nil {
		return "", err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return "", errSidecarPageFile
	}
	if !self.makeRoomWithLock(1, file.byteCount) {
		return "", errSidecarPageFilesFull
	}
	self.files[name] = file
	if !file.written {
		self.unopened = append(self.unopened, name)
	}
	return name, nil
}

// As fitsWithLock, once the picked files that no view opened gave way.
func (self *sidecarPageFiles) makeRoomWithLock(fileCount int, byteCount int64) bool {
	for 0 < len(self.unopened) && !self.fitsWithLock(fileCount, byteCount) {
		self.dropWithLock(self.unopened[0])
	}
	return self.fitsWithLock(fileCount, byteCount)
}

// Whether that many more files and bytes have room.
func (self *sidecarPageFiles) fitsWithLock(fileCount int, byteCount int64) bool {
	total := byteCount
	for _, file := range self.files {
		total += file.byteCount
	}
	return len(self.files)+fileCount <= self.settings.FileMaxCount && total <= self.settings.ByteMaxCount
}

func (self *sidecarPageFiles) dropWithLock(name string) {
	delete(self.files, name)
	self.openedWithLock(name)
}

func (self *sidecarPageFiles) openedWithLock(name string) {
	self.unopened = slices.DeleteFunc(self.unopened, func(one string) bool { return one == name })
}

// Copies a picked file of byteCount from input, and answers its name. One that is
// too large is refused before a byte of it is read, and one that is not of
// byteCount is refused whole.
func (self *sidecarPageFiles) add(byteCount int64, input io.Reader) (string, error) {
	if byteCount < 0 || self.settings.ByteMaxCount < byteCount {
		return "", errSidecarPageFileTooLarge
	}
	file := &sidecarPageFile{byteCount: byteCount}
	name, err := self.reserve(file)
	if err != nil {
		return "", err
	}
	data := make([]byte, byteCount)
	_, err = io.ReadFull(input, data)
	if err == nil {
		// nothing may follow
		if n, _ := io.ReadFull(input, make([]byte, 1)); n != 0 {
			err = errSidecarPageFile
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err != nil {
		self.dropWithLock(name)
		return "", errSidecarPageFile
	}
	if self.files[name] != file {
		return "", errSidecarPageFile
	}
	file.data = data
	file.whole = true
	return name, nil
}

// Hands over a file that a controller wrote, once. A picked file is never handed
// back.
func (self *sidecarPageFiles) take(name string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	file := self.files[name]
	if file == nil || !file.written || !file.whole {
		return nil, errSidecarPageFile
	}
	self.dropWithLock(name)
	return file.data, nil
}

// Opens a picked file for whoever copies it on. It is theirs alone from then on, and
// goes as they close it.
func (self *sidecarPageFiles) open(name string) (io.ReadCloser, error) {
	view := self.ofView()
	input, err := view.read(name)
	if err != nil {
		return nil, err
	}
	return &sidecarPageFileInput{Reader: input, view: view}, nil
}

type sidecarPageFileInput struct {
	io.Reader
	view *sidecarPageViewFiles
}

func (self *sidecarPageFileInput) Close() error {
	self.view.close()
	return nil
}

// Holds a picked file for what is about to open it: no other takes its room.
func (self *sidecarPageFiles) claim(name string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.openedWithLock(name)
}

// Drops a picked file that nothing opened, and that nothing will.
func (self *sidecarPageFiles) drop(name string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if file := self.files[name]; file != nil && !file.written && file.view == nil {
		self.dropWithLock(name)
	}
}

// Drops every file, and holds no more.
func (self *sidecarPageFiles) close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	clear(self.files)
	self.unopened = nil
	self.folder = nil
}

// The files of one view, which go when it closes. Safe for concurrent use.
type sidecarPageViewFiles struct {
	files *sidecarPageFiles
	// guarded by the holder's lock
	closed bool
}

func (self *sidecarPageFiles) ofView() *sidecarPageViewFiles {
	return &sidecarPageViewFiles{files: self}
}

// The picked file of name, which is this view's from then on. The view may read it
// again.
func (self *sidecarPageViewFiles) read(name string) (io.Reader, error) {
	self.files.stateLock.Lock()
	defer self.files.stateLock.Unlock()
	file := self.files.files[name]
	if self.closed || file == nil || file.written || !file.whole || file.view != nil && file.view != self {
		return nil, errSidecarPageFile
	}
	file.view = self
	self.files.openedWithLock(name)
	return bytes.NewReader(file.data), nil
}

// The bytes of the picked file of name, which never change, for what outlives this view. release lets go of the file
// here once they are held there.
func (self *sidecarPageViewFiles) content(name string) (data []byte, release func(), err error) {
	if _, err := self.read(name); err != nil {
		return nil, nil, err
	}
	self.files.stateLock.Lock()
	defer self.files.stateLock.Unlock()
	file := self.files.files[name]
	if file == nil {
		return nil, nil, errSidecarPageFile
	}
	return file.data, func() {
		self.files.stateLock.Lock()
		defer self.files.stateLock.Unlock()
		if self.files.files[name] == file {
			self.files.dropWithLock(name)
		}
	}, nil
}

// Holds data as a file that this view wrote, and answers its name.
func (self *sidecarPageViewFiles) hold(data []byte) (string, error) {
	name, err := self.files.reserve(&sidecarPageFile{data: data, byteCount: int64(len(data)), whole: true, written: true, view: self})
	if err != nil {
		return "", err
	}
	self.files.stateLock.Lock()
	defer self.files.stateLock.Unlock()
	if self.closed {
		self.files.dropWithLock(name)
		return "", errSidecarPageFile
	}
	return name, nil
}

// Has write fill a new file, and answers its name. Nothing of one that failed is
// kept.
func (self *sidecarPageViewFiles) write(write func(output io.Writer) error) (string, error) {
	file := &sidecarPageFile{written: true, view: self}
	name, err := self.files.reserve(file)
	if err != nil {
		return "", err
	}
	output := &sidecarPageFileOutput{files: self.files, name: name, file: file}
	err = write(output)
	self.files.stateLock.Lock()
	defer self.files.stateLock.Unlock()
	if err == nil && (self.closed || self.files.files[name] != file) {
		err = errSidecarPageFile
	}
	if err != nil {
		self.files.dropWithLock(name)
		return "", err
	}
	file.data = output.buffer.Bytes()
	file.whole = true
	return name, nil
}

// The view closed: what it had is dropped, and what it still writes is too.
func (self *sidecarPageViewFiles) close() {
	self.files.stateLock.Lock()
	defer self.files.stateLock.Unlock()
	self.closed = true
	if folder := self.files.folder; folder != nil && folder.view == self {
		self.files.folder = nil
	}
	for name, file := range self.files.files {
		if file.view == self {
			self.files.dropWithLock(name)
		}
	}
}

// What a controller writes, refused past the room there is.
type sidecarPageFileOutput struct {
	files  *sidecarPageFiles
	name   string
	file   *sidecarPageFile
	buffer bytes.Buffer
}

func (self *sidecarPageFileOutput) Write(data []byte) (int, error) {
	err := func() error {
		self.files.stateLock.Lock()
		defer self.files.stateLock.Unlock()
		if self.files.files[self.name] != self.file {
			return errSidecarPageFile
		}
		if !self.files.makeRoomWithLock(0, int64(len(data))) {
			return errSidecarPageFileTooLarge
		}
		self.file.byteCount += int64(len(data))
		return nil
	}()
	if err != nil {
		return 0, err
	}
	return self.buffer.Write(data)
}
