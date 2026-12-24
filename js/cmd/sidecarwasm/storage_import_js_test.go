//go:build js && wasm && sidecar_page

// An export that the page gives back (storage_import_js.go): the files the Worker exported read as the same folder,
// from the parts a browser saved and from the folder a person picked. The core's own check of the export is the
// core's test.

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar"
)

func testPageStorageImportBlob(content []byte) js.Value {
	bytes := js.Global().Get("Uint8Array").New(len(content))
	js.CopyBytesToJS(bytes, content)
	return js.Global().Get("Blob").New([]any{bytes})
}

// The page's list of {path, file}, or of saved parts, which have no path.
func testPageStorageImportList(files map[string]js.Value, isParts bool) js.Value {
	list := js.Global().Get("Array").New()
	for path, file := range files {
		entry := map[string]any{"file": file}
		if !isParts {
			entry["path"] = path
		}
		list.Call("push", entry)
	}
	return list
}

// Holds folder to be files, whole and no more.
func testPageStorageImportFolderIs(t *testing.T, folder sidecar.StorageFolder, files map[string][]byte) {
	t.Helper()
	count := 0
	if err := folder.ListFiles("", func(name string, byteCount int64) error {
		count += 1
		if want, ok := files[name]; !ok || byteCount != int64(len(want)) {
			t.Errorf("lists %s of %d bytes", name, byteCount)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != len(files) {
		t.Errorf("lists %d files, want %d", count, len(files))
	}
	for name, want := range files {
		file, byteCount, err := folder.OpenFile(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		content, err := io.ReadAll(file)
		if err != nil || byteCount != int64(len(want)) || !bytes.Equal(content, want) {
			t.Errorf("%s: %d of %d bytes, %v", name, len(content), len(want), err)
		}
		file.Close()
	}
}

func testPageStorageImportFiles(directory string) map[string][]byte {
	return map[string][]byte{
		directory + "/manifest":                                  []byte("a manifest"),
		directory + "/objects/none":                              {},
		directory + "/objects/block":                             bytes.Repeat([]byte("b"), 512),
		directory + "/objects/" + strings.Repeat("d/", 90) + "e": []byte("a name longer than a tar's header"),
		directory + "/objects/long":                              bytes.Repeat([]byte("0123456789"), 60*1024),
	}
}

func TestPageStorageImportReadsTheParts(t *testing.T) {
	files := testPageStorageImportFiles(sidecar.StorageExportDirectoryName(sidecar.NewId(), sidecar.NewId()))
	exports := testPageStorageExports(t, 64*1024, testPageRunIdentity(), func(ctx context.Context, folder sidecar.StorageFolder) error {
		for name, content := range files {
			if err := testPageStorageExportWrite(folder, name, content); err != nil {
				return err
			}
		}
		return nil
	})
	parts := map[string]js.Value{}
	request := &pageStorageExportRequest{Id: "1", Start: true}
	for {
		view, file, err := exports.next(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		if view.Part == 0 {
			break
		}
		// kept as a download keeps it, since the Worker removes a part once the next is asked for
		buffer, err := awaitBrowser(file, "arrayBuffer")
		if err != nil {
			t.Fatal(err)
		}
		parts[fmt.Sprintf("ur-storage-%d.tar", view.Part)] = js.Global().Get("Blob").New([]any{buffer})
		request = &pageStorageExportRequest{Id: "1"}
	}
	if len(parts) < 2 {
		t.Fatalf("%d parts", len(parts))
	}
	folder, err := newPageStorageImportFolder(testPageStorageImportList(parts, true))
	if err != nil {
		t.Fatal(err)
	}
	testPageStorageImportFolderIs(t, folder, files)
}

// The export's directory is found wherever the pick began, and what else lies there is left out.
func TestPageStorageImportReadsAPickedFolder(t *testing.T) {
	directory := sidecar.StorageExportDirectoryName(sidecar.NewId(), sidecar.NewId())
	files := map[string][]byte{directory + "/manifest": []byte("a manifest"), directory + "/objects/a": []byte("sealed")}
	for _, above := range []string{"", "Backups/", "Backups/of ur/"} {
		given := map[string]js.Value{above + "notes.txt": testPageStorageImportBlob([]byte("the person's own"))}
		for name, content := range files {
			given[above+name] = testPageStorageImportBlob(content)
		}
		folder, err := newPageStorageImportFolder(testPageStorageImportList(given, false))
		if err != nil {
			t.Fatal(err)
		}
		testPageStorageImportFolderIs(t, folder, files)
		listed := 0
		if err := folder.ListFiles(directory+"/objects", func(name string, byteCount int64) error {
			listed += 1
			return nil
		}); err != nil || listed != 1 {
			t.Errorf("%d files under objects, %v", listed, err)
		}
		if _, _, err := folder.OpenFile("notes.txt"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a file beside the export: %v", err)
		}
		if _, err := folder.CreateFile(directory + "/b"); err == nil {
			t.Error("the page's files were written to")
		}
	}
}

func TestPageStorageImportRefusesOtherFiles(t *testing.T) {
	directory := sidecar.StorageExportDirectoryName(sidecar.NewId(), sidecar.NewId())
	archive := func(headers ...*tar.Header) []byte {
		output := &bytes.Buffer{}
		writer := tar.NewWriter(output)
		for _, header := range headers {
			if err := writer.WriteHeader(header); err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Write(make([]byte, header.Size)); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return output.Bytes()
	}
	file := &tar.Header{Typeflag: tar.TypeReg, Name: directory + "/a", Size: 1000}
	whole := archive(file)
	for name, content := range map[string][]byte{
		"text":      bytes.Repeat([]byte("no tar "), 200),
		"cut short": whole[:1024],
		"a link":    archive(&tar.Header{Typeflag: tar.TypeSymlink, Name: directory + "/b", Linkname: "/etc/hosts"}),
		"a twin":    archive(file, file),
	} {
		list := testPageStorageImportList(map[string]js.Value{name: testPageStorageImportBlob(content)}, true)
		if _, err := newPageStorageImportFolder(list); !errors.Is(err, errPageStorageImportFiles) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, given := range map[string]js.Value{
		"nothing":       js.Undefined(),
		"an empty pick": js.Global().Get("Array").New(),
		"no file":       testPageStorageImportList(map[string]js.Value{directory + "/a": js.ValueOf("text")}, false),
		"a part among files": testPageStorageImportList(map[string]js.Value{directory + "/a": testPageStorageImportBlob(nil)}, false).
			Call("concat", testPageStorageImportList(map[string]js.Value{"": testPageStorageImportBlob(whole)}, true)),
		"too many parts": js.Global().Get("Array").New(pageStorageImportPartMaxCount+1).Call("fill", map[string]any{"file": testPageStorageImportBlob(whole)}),
		"no list":        js.ValueOf(map[string]any{"length": 1}),
		"a bare name":    js.Global().Get("Array").New("name"),
	} {
		if _, err := newPageStorageImportFolder(given); !errors.Is(err, errPageStorageImportFiles) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
