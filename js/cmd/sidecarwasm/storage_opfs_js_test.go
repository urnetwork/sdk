//go:build js && wasm && sidecar_page

// The browser's disk under the storage service (package pageworker's disk.go), in Node under test/sidecarwasm_harness.mjs on the
// fake origin private file system (test/fake_opfs.mjs): sidecar's own StorageFs suite, what a rename and a removal do
// for a file someone has open, and what a full, a cleared and an older browser answer. test/sidecarwasm_opfs.test.ts
// builds and runs them.

package main

import (
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/sidecartest/storagefssuite"
)

// A store's directory in these tests.
const testOpfsStore = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4b00"

// The instance whose stores these tests open.
const testOpfsInstance = "opfs-test"

// Where the test's store is in the origin, without its last "/".
const testOpfsStorePath = opfsStoreDirectoryName + "/" + testOpfsInstance + "/" + testOpfsStore

// The fake's control (testFakeOpfs) with an origin of the test's own, which holds nothing.
func testEmptyOpfs(t *testing.T) js.Value {
	t.Helper()
	control := testFakeOpfs(t)
	control.Call("restore", map[string]any{})
	quota := control.Get("quota")
	t.Cleanup(func() { control.Set("quota", quota) })
	return control
}

// The origin's file paths, sorted.
func testOpfsPaths(control js.Value) []string {
	keys := js.Global().Get("Object").Call("keys", control.Call("snapshot"))
	paths := []string{}
	for index := 0; index < keys.Length(); index += 1 {
		paths = append(paths, keys.Index(index).String())
	}
	slices.Sort(paths)
	return paths
}

// The test instance's stores, as each Worker opens them: a file that another has is not waited for.
func testOpfsWorkerFs() *opfsFs {
	settings := defaultOpfsSettings()
	settings.HeldTimeout = 0
	return newOpfsFs(testOpfsInstance, settings)
}

// The same with transfers of at most byteCount and directoryCount directories kept open.
func testOpfsSmallFs(byteCount int, directoryCount int) *opfsFs {
	storageFs := testOpfsWorkerFs()
	storageFs.Settings.CopyByteCount, storageFs.Settings.DirectoryCount = byteCount, directoryCount
	return storageFs
}

// The test's store on storageFs, closed with the test.
func testOpfsRoot(t *testing.T, storageFs *opfsFs) sidecar.StorageRoot {
	t.Helper()
	root, err := storageFs.OpenStorageRoot(testOpfsStore)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

// Makes name's file of content, closed.
func testOpfsWrite(t *testing.T, root sidecar.StorageRoot, name string, content string) {
	t.Helper()
	file, err := root.CreateFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte(content), 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		t.Fatal(err)
	}
}

// What an open file holds.
func testOpfsRead(t *testing.T, file sidecar.StorageFile) string {
	t.Helper()
	info, err := file.Info()
	if err != nil {
		t.Fatal(err)
	}
	content := make([]byte, info.ByteCount+1)
	count, err := file.ReadAt(content, 0)
	if err != io.EOF {
		t.Fatalf("a read past the end: %v", err)
	}
	return string(content[:count])
}

// StorageFs's contract, whatever the size of one transfer and however few directories are kept by name.
func TestOpfsKeepsTheStorageFsContract(t *testing.T) {
	testEmptyOpfs(t)
	storagefssuite.RunNamed(t, "browser", testOpfsWorkerFs())
	testEmptyOpfs(t)
	storagefssuite.RunNamed(t, "browser in small steps", testOpfsSmallFs(3, 1))
}

// A file that is replaced or removed while it is read goes on for its readers aside, is not among the store's names,
// and is gone with its last reader.
func TestOpfsOpenFilesOutliveTheirNames(t *testing.T) {
	control := testEmptyOpfs(t)
	root := testOpfsRoot(t, testOpfsSmallFs(4, 8))
	testOpfsWrite(t, root, "object", "the first body")
	testOpfsWrite(t, root, "next", "the second")
	first, err := root.OpenFile("object")
	if err != nil {
		t.Fatal(err)
	}
	again, err := root.OpenFile("object")
	if err != nil {
		t.Fatal(err)
	}
	moving, err := root.OpenFile("next")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename("next", "object"); err != nil {
		t.Fatal(err)
	}
	if got := []string{testOpfsRead(t, first), testOpfsRead(t, again), testOpfsRead(t, moving)}; !slices.Equal(got, []string{"the first body", "the first body", "the second"}) {
		t.Fatalf("after the rename the open files hold %q", got)
	}
	if err := root.Remove("object"); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat("object"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the removed name: %v", err)
	}
	if got := testOpfsRead(t, moving); got != "the second" {
		t.Fatalf("after the removal its open file holds %q", got)
	}
	for _, path := range testOpfsPaths(control) {
		if strings.HasPrefix(path, testOpfsStorePath+"/") && path != testOpfsStorePath+"/" {
			t.Errorf("%s is still among the store's names", path)
		}
	}
	if err := errors.Join(first.Close(), again.Close(), moving.Close()); err != nil {
		t.Fatal(err)
	}
	if got := testOpfsPaths(control); !slices.Equal(got, []string{testOpfsStorePath + ".open/", testOpfsStorePath + "/"}) {
		t.Errorf("once every reader is done the origin holds %q", got)
	}
	if _, err := first.ReadAt(make([]byte, 1), 0); err == nil || err == io.EOF {
		t.Errorf("a closed file reads: %v", err)
	}
}

// A rename the browser fails leaves both names as they were, for those who have the files open too, so a Worker ended
// between leaves an object whole.
func TestOpfsFailedRenameLeavesBothFiles(t *testing.T) {
	control := testEmptyOpfs(t)
	root := testOpfsRoot(t, testOpfsWorkerFs())
	testOpfsWrite(t, root, "object", "old")
	testOpfsWrite(t, root, "temp", "new")
	reader, err := root.OpenFile("object")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := root.OpenFile("temp")
	if err != nil {
		t.Fatal(err)
	}
	control.Call("failNext", "move", "UnknownError")
	if err := root.Rename("temp", "object"); err == nil {
		t.Fatal("a rename the browser failed went through")
	}
	for name, want := range map[string]string{"object": "old", "temp": "new"} {
		file, err := root.OpenFile(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := testOpfsRead(t, file); got != want {
			t.Errorf("%s holds %q", name, got)
		}
		file.Close()
	}
	if testOpfsRead(t, reader) != "old" || testOpfsRead(t, writer) != "new" {
		t.Error("the open files lost their content")
	}
	if err := errors.Join(root.Rename("temp", "object"), reader.Close(), writer.Close()); err != nil {
		t.Fatalf("the rename again: %v", err)
	}
	// what an ended Worker left aside is cleared as the next one takes the store's lock
	left := control.Call("snapshot")
	left.Set(testOpfsStorePath+".open/7", bytesToJs([]byte("left")))
	control.Call("restore", left)
	next, err := testOpfsWorkerFs().OpenStorageRoot(testOpfsStore)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	lock, err := next.Lock("lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if got := testOpfsPaths(control); !slices.Equal(got, []string{testOpfsStorePath + "/lock", testOpfsStorePath + "/object"}) {
		t.Errorf("the next Worker's store holds %q", got)
	}
}

// Past the origin's quota a write is a full disk, and the room is what the origin's use leaves.
func TestOpfsFullOriginIsAFullDisk(t *testing.T) {
	control := testEmptyOpfs(t)
	control.Set("quota", 10)
	root := testOpfsRoot(t, testOpfsWorkerFs())
	testOpfsWrite(t, root, "object", "123456")
	space, err := root.DiskSpace()
	if err != nil || space.ByteCount != 10 || space.FreeByteCount != 4 {
		t.Fatalf("the room: %+v, %v", space, err)
	}
	file, err := root.CreateFile("more")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteAt([]byte("12345"), 0); !errors.Is(err, sidecar.ErrStorageDiskFull) {
		t.Fatalf("a write past the quota: %v", err)
	}
	// a replaced file someone reads needs a copy's room, and without it the rename changes nothing
	reader, err := root.OpenFile("object")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := root.Rename("more", "object"); !errors.Is(err, sidecar.ErrStorageDiskFull) {
		t.Fatalf("a rename with no room for its reader: %v", err)
	}
	if got := testOpfsRead(t, reader); got != "123456" {
		t.Errorf("the reader holds %q", got)
	}
}

// What the browser cleared under an open store is never read as a name that is not there.
func TestOpfsClearedOriginIsNotAMissingName(t *testing.T) {
	control := testEmptyOpfs(t)
	root := testOpfsRoot(t, testOpfsWorkerFs())
	// the lock file's absence says that the store went, and a store is written under its lock alone
	lock, err := root.Lock("lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := root.MakeDirectory("d"); err != nil {
		t.Fatal(err)
	}
	testOpfsWrite(t, root, "d/object", "body")
	if _, err := root.Lstat("d/other"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a missing name while the store stands: %v", err)
	}
	control.Call("clear")
	_, lstatErr := root.Lstat("d/object")
	_, openErr := root.OpenFile("d/object")
	_, createErr := root.CreateFile("object")
	for what, err := range map[string]error{"lstat": lstatErr, "open": openErr, "remove": root.Remove("d/object")} {
		if !errors.Is(err, errOpfsCleared) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s in a cleared store: %v", what, err)
		}
	}
	if createErr == nil {
		t.Error("a file was made in a cleared store")
	}
}

// A browser without the calls holds no island, and says so before it makes anything.
func TestOpfsNeedsTheBrowsersCalls(t *testing.T) {
	control := testEmptyOpfs(t)
	prototype := js.Global().Get("FileSystemFileHandle").Get("prototype")
	for _, name := range []string{"move", "createSyncAccessHandle"} {
		call := prototype.Get(name)
		prototype.Set(name, js.Undefined())
		_, err := testOpfsWorkerFs().OpenStorageRoot(testOpfsStore)
		prototype.Set(name, call)
		if !errors.Is(err, sidecar.ErrStorageUnsupported) {
			t.Errorf("without %s: %v", name, err)
		}
	}
	if got := testOpfsPaths(control); len(got) != 0 {
		t.Errorf("a refused open left %q", got)
	}
}

// A browser that can keep no store is told apart from one whose store only does not open now, and no longer once it can. It
// is the browser's, so it holds for every network of a member's device alike. A quick burner, which holds no island either
// way, says nothing.
func TestOpfsTellsABrowserThatKeepsNoStore(t *testing.T) {
	testEmptyOpfs(t)
	networkId := sidecar.NewId()
	member, other := &pageNetwork{networkId: networkId, memberDevice: true}, &pageNetwork{networkId: sidecar.NewId(), memberDevice: true}
	burner := &pageNetwork{networkId: networkId, memberDevice: true, ephemeral: true}
	directory := networkId.String()
	refuse := func(name string) js.Value {
		return js.Global().Get("Function").New("return Promise.reject(new DOMException('no', '" + name + "'))")
	}
	for _, refusal := range []struct {
		object     js.Value
		name       string
		with       js.Value
		keepsNone  bool
		openFailed error
	}{
		{js.Global().Get("FileSystemFileHandle").Get("prototype"), "move", js.Undefined(), true, sidecar.ErrStorageUnsupported},
		// a private window that gives a page no files
		{js.Global().Get("navigator").Get("storage"), "getDirectory", refuse("SecurityError"), true, sidecar.ErrStorageUnsupported},
		// files that only can't be reached now
		{js.Global().Get("navigator").Get("storage"), "getDirectory", refuse("UnknownError"), false, errBrowserCall},
	} {
		if member.lacksIsland() {
			t.Fatalf("a browser that keeps stores says it keeps none (%s)", refusal.name)
		}
		call := refusal.object.Get(refusal.name)
		refusal.object.Set(refusal.name, refusal.with)
		_, err := testOpfsWorkerFs().OpenStorageRoot(directory)
		memberLacks, otherLacks, burnerLacks := member.lacksIsland(), other.lacksIsland(), burner.lacksIsland()
		refusal.object.Set(refusal.name, call)
		if !errors.Is(err, refusal.openFailed) || memberLacks != refusal.keepsNone || otherLacks != refusal.keepsNone || burnerLacks {
			t.Errorf("with %s refused: %v; the browser keeps no store %t, for another network %t, a burner's %t",
				refusal.name, err, memberLacks, otherLacks, burnerLacks)
		}
		root, err := testOpfsWorkerFs().OpenStorageRoot(directory)
		if err != nil {
			t.Fatal(err)
		}
		if err := root.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if member.lacksIsland() {
		t.Error("a browser whose store opened keeps none")
	}
}

// The storage backend itself on the browser's disk: objects written, replaced under a reader, listed, and read back by
// the next Worker once this one ended.
func TestOpfsCarriesTheStorageBackend(t *testing.T) {
	control := testEmptyOpfs(t)
	backend, err := sidecar.OpenStorageBackend(testOpfsWorkerFs(), testOpfsStore, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := backend.BlobStore().FirstCluster()
	if err != nil {
		t.Fatal(err)
	}
	etag, err := cluster.PutIfNoneMatch(t.Context(), "head/a/b", []byte("v1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cluster.PutIfNoneMatch(t.Context(), "head/a/b", []byte("other"), nil); !errors.Is(err, sidecar.ErrBlobPrecondition) {
		t.Fatalf("a second create: %v", err)
	}
	reader, err := cluster.Get(t.Context(), "head/a/b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cluster.PutIfMatch(t.Context(), "head/a/b", etag, []byte("v2"), nil); err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(reader.Body); err != nil || string(body) != "v1" {
		t.Fatalf("the open reader's body: %q, %v", body, err)
	}
	reader.Body.Close()
	if _, err := sidecar.OpenStorageBackend(testOpfsWorkerFs(), testOpfsStore, nil, nil); !errors.Is(err, sidecar.ErrStorageHeld) {
		t.Fatalf("a second Worker's open: %v", err)
	}
	if err := backend.Close(); err != nil {
		t.Fatal(err)
	}
	control.Call("restore", control.Call("snapshot"))

	next, err := sidecar.OpenStorageBackend(testOpfsWorkerFs(), testOpfsStore, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if cluster, err = next.BlobStore().FirstCluster(); err != nil {
		t.Fatal(err)
	}
	if reader, err = cluster.Get(t.Context(), "head/a/b"); err != nil {
		t.Fatal(err)
	}
	defer reader.Body.Close()
	if body, err := io.ReadAll(reader.Body); err != nil || string(body) != "v2" {
		t.Fatalf("the next Worker reads %q, %v", body, err)
	}
	objects, more, err := next.ListObjects(t.Context(), "", 10)
	if err != nil || more || len(objects) != 1 || objects[0].Key != "head/a/b" {
		t.Fatalf("the next Worker lists %d objects, %t, %v", len(objects), more, err)
	}
}

// A job's scratch file on the island's disk, which an epoch copy's index grows in instead of the Worker's memory
// (sidecar's storage_scratch.go, DESIGN 11.13.1): it reads back what was written at any offset, zeros where nothing was
// and io.EOF past its end, a full origin is a full disk, and closing it leaves nothing.
func TestOpfsCarriesAJobsScratchFile(t *testing.T) {
	control := testEmptyOpfs(t)
	backend, err := sidecar.OpenStorageBackend(testOpfsWorkerFs(), testOpfsStore, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	before := testOpfsPaths(control)
	store, ok := backend.BlobStore().(sidecar.BlobScratchStore)
	if !ok {
		t.Fatal("the island's store keeps no scratch files, so its jobs grow in the Worker's memory")
	}
	scratch, err := store.OpenScratchFile()
	if err != nil {
		t.Fatal(err)
	}
	if paths := testOpfsPaths(control); len(paths) != len(before)+1 {
		t.Fatalf("an open scratch file leaves %q on the disk, which held %q", paths, before)
	}
	for _, write := range []struct {
		offset int64
		bytes  string
	}{{200000, "tail"}, {0, "head"}, {2, "AD"}} {
		if count, err := scratch.WriteAt([]byte(write.bytes), write.offset); err != nil || count != len(write.bytes) {
			t.Fatalf("a write at %d: %d, %v", write.offset, count, err)
		}
	}
	for _, read := range []struct {
		offset int64
		count  int
		want   string
		err    error
	}{
		{0, 6, "heAD\x00\x00", nil}, {199998, 6, "\x00\x00tail", nil}, {200002, 8, "il", io.EOF}, {200004, 1, "", io.EOF}, {300000, 1, "", io.EOF},
	} {
		body := make([]byte, read.count)
		if count, err := scratch.ReadAt(body, read.offset); string(body[:count]) != read.want || !errors.Is(err, read.err) {
			t.Fatalf("a read of %d at %d: %q, %v", read.count, read.offset, body[:count], err)
		}
	}
	control.Set("quota", 1)
	if _, err := scratch.WriteAt([]byte("more"), 400000); !errors.Is(err, sidecar.ErrStorageDiskFull) {
		t.Fatalf("a write to a full origin: %v", err)
	}
	if err := scratch.Close(); err != nil {
		t.Fatal(err)
	}
	if paths := testOpfsPaths(control); !slices.Equal(paths, before) {
		t.Fatalf("a closed scratch file leaves %q, which was %q", paths, before)
	}
}
