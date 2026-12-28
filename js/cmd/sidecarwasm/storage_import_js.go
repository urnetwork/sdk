//go:build js && wasm && sidecar_page

// An export that the page gives back (DESIGN §18.8's Islands row, D-SDK-36), as the folder that the core checks it in
// (sidecar's storage_import.go): the files of the folder the person picked, or the parts that their browser saved,
// each a tar (storage_export_js.go). Nothing is unpacked, and nothing is held in memory but the names: a file's bytes
// are read from where the browser has them as the core asks.

package main

import (
	"archive/tar"
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

// What the page gave is no export's files: a name twice, a part that is no tar, or a tar that holds more than files.
var errPageStorageImportFiles = errors.New("storage import: not an export's files")

// How much of a file is read at a time: 256 KiB.
const pageStorageImportReadByteCount = 256 * 1024

// The most files of a picked folder, and the most saved parts.
const (
	pageStorageImportFileMaxCount = 200 * 1000
	pageStorageImportPartMaxCount = 1000
)

// Where one file of the export is: a run of a File's bytes.
type pageStorageImportFile struct {
	blob      js.Value
	offset    int64
	byteCount int64
}

// The export's files by their names from its own directory on. It is written to by nobody. Safe for concurrent use.
type pageStorageImportFolder struct {
	files map[string]*pageStorageImportFile
}

var _ sidecar.StorageFolder = (*pageStorageImportFolder)(nil)

// The folder of given, the page's list of {path, file}, or of saved parts in any order, which have no path. A path is
// the file's from anywhere above the export's directory, and what lies outside of one is left out, since a person may
// pick the folder that holds the export or the export itself.
func newPageStorageImportFolder(given js.Value) (*pageStorageImportFolder, error) {
	if !js.Global().Get("Array").Call("isArray", given).Bool() || given.Length() == 0 {
		return nil, errPageStorageImportFiles
	}
	isParts := given.Index(0).Type() == js.TypeObject && given.Index(0).Get("path").IsUndefined()
	if pageStorageImportFileMaxCount < given.Length() || isParts && pageStorageImportPartMaxCount < given.Length() {
		return nil, errPageStorageImportFiles
	}
	self := &pageStorageImportFolder{files: map[string]*pageStorageImportFile{}}
	blobClass := js.Global().Get("Blob")
	for i := range given.Length() {
		entry := given.Index(i)
		if entry.Type() != js.TypeObject || !entry.Get("file").InstanceOf(blobClass) {
			return nil, errPageStorageImportFiles
		}
		path := entry.Get("path")
		if isParts != path.IsUndefined() || !isParts && path.Type() != js.TypeString {
			return nil, errPageStorageImportFiles
		}
		blob := entry.Get("file")
		byteCount := int64(blob.Get("size").Int())
		if isParts {
			if err := self.addPart(blob, byteCount); err != nil {
				return nil, err
			}
			continue
		}
		if err := self.add(path.String(), &pageStorageImportFile{blob: blob, byteCount: byteCount}); err != nil {
			return nil, err
		}
	}
	return self, nil
}

// Takes file at name, unless it lies outside of every export.
func (self *pageStorageImportFolder) add(name string, file *pageStorageImportFile) error {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if _, _, ok := sidecar.ParseStorageExportDirectoryName(part); !ok {
			continue
		}
		name = strings.Join(parts[i:], "/")
		if self.files[name] != nil {
			return fmt.Errorf("%w: a file twice", errPageStorageImportFiles)
		}
		self.files[name] = file
		return nil
	}
	return nil
}

// Takes the files of a saved part.
func (self *pageStorageImportFolder) addPart(blob js.Value, byteCount int64) error {
	content := io.NewSectionReader(&browserBlobReader{blob: blob, byteCount: byteCount}, 0, byteCount)
	// it seeks past each file's bytes, and leaves content at their start
	archive := tar.NewReader(content)
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if errors.Is(err, errBrowserCall) {
			return err
		}
		if err != nil || header.Typeflag != tar.TypeReg {
			return fmt.Errorf("%w: a part that is no tar of files", errPageStorageImportFiles)
		}
		offset, err := content.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		if byteCount-offset < header.Size {
			return fmt.Errorf("%w: a part cut short", errPageStorageImportFiles)
		}
		file := &pageStorageImportFile{blob: blob, offset: offset, byteCount: header.Size}
		if err := self.add(header.Name, file); err != nil {
			return err
		}
	}
}

// Refused: the page's files are read, never written.
func (self *pageStorageImportFolder) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	return nil, fs.ErrPermission
}

// The file at name and its size; fs.ErrNotExist for none.
func (self *pageStorageImportFolder) OpenFile(name string) (io.ReadCloser, int64, error) {
	file := self.files[name]
	if file == nil {
		return nil, 0, fs.ErrNotExist
	}
	reader := &browserBlobReader{blob: file.blob, byteCount: file.offset + file.byteCount}
	content := io.NewSectionReader(reader, file.offset, file.byteCount)
	return io.NopCloser(bufio.NewReaderSize(content, pageStorageImportReadByteCount)), file.byteCount, nil
}

// Every file under the directory prefix, "" for all of them.
func (self *pageStorageImportFolder) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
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

// The first byteCount bytes of a Blob, from a goroutine and never a callback. Safe for concurrent use.
type browserBlobReader struct {
	blob      js.Value
	byteCount int64
}

// A file that changed or went since the person picked it is an error, never other bytes: the browser refuses it.
func (self *browserBlobReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	if self.byteCount <= offset {
		return 0, io.EOF
	}
	end := min(offset+int64(len(p)), self.byteCount)
	slice, err := callBrowser(self.blob, "slice", offset, end)
	if err != nil {
		return 0, err
	}
	buffer, err := awaitBrowser(slice, "arrayBuffer")
	if err != nil {
		return 0, err
	}
	n := js.CopyBytesToGo(p, js.Global().Get("Uint8Array").New(buffer))
	if int64(n) < end-offset {
		return n, io.ErrUnexpectedEOF
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
