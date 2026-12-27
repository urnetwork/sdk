//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The room for the files of a readable copy, on the harness's fake private file system: one file waits at a time, the
// page's File of it is whole, the core writes on only once the page saved it, and nothing stays here afterwards.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk"
)

type testPageTakeout struct {
	*pageTakeout
	t       *testing.T
	changes chan struct{}
}

// A Worker's, on a disk that others may share.
func newTestPageTakeout(t *testing.T, disk *opfsFs) *testPageTakeout {
	t.Helper()
	self := &testPageTakeout{t: t, changes: make(chan struct{}, 100)}
	self.pageTakeout = newPageTakeout(t.Context(), &pageTakeoutSettings{PartByteCount: 1000}, disk, "network"+sidecar.StorageTakeoutRoomSuffix)
	t.Cleanup(self.Close)
	t.Cleanup(self.AddCallback(func() { self.changes <- struct{}{} }))
	return self
}

// The files that are in the room, but its lock.
func (self *testPageTakeout) left() string {
	files := testFakeOpfs(self.t).Call("files", "store/"+self.disk.Instance+"/"+self.prefix+self.id)
	left := []string{}
	for i := range files.Length() {
		if name := files.Index(i).String(); name != pageTakeoutLockName {
			left = append(left, name)
		}
	}
	return strings.Join(left, ",")
}

// The next file that waits, or a failure after a while.
func (self *testPageTakeout) next() *sdk.SidecarTakeoutFile {
	self.t.Helper()
	for {
		if waiting := self.Waiting(); waiting != nil {
			return waiting
		}
		select {
		case <-self.changes:
		case <-time.After(10 * time.Second):
			self.t.Fatal("no file waits")
		}
	}
}

// What the page gets for a key, nil for nothing.
func (self *testPageTakeout) taken(key string) []byte {
	self.t.Helper()
	file, waits, err := self.take(key)
	if err != nil {
		self.t.Fatal(err)
	}
	if !waits {
		return nil
	}
	buffer, err := awaitBrowser(file, "arrayBuffer")
	if err != nil {
		self.t.Fatal(err)
	}
	data, ok := bytesFromJs(buffer)
	if !ok {
		self.t.Fatal("a file of no bytes")
	}
	return data
}

func TestPageTakeoutHandsOneFileAtATime(t *testing.T) {
	testFakeOpfs(t)
	takeout := newTestPageTakeout(t, testOpfsFs(t))
	folder, err := takeout.Folder(true)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"ur-takeout/ur-takeout-001.zip", "ur-takeout/ur-takeout-002.zip", "ur-takeout/README.txt"}
	contents := [][]byte{bytes.Repeat([]byte("a"), 900), bytes.Repeat([]byte("b"), 70_000), []byte("read me")}
	written := make(chan error, 1)
	go func() {
		written <- func() error {
			for index, name := range names {
				if err := testPageStorageExportWrite(folder, name, contents[index]); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			}
			return nil
		}()
	}()
	seen := map[string]bool{}
	for index, name := range names {
		file := takeout.next()
		if file.Path != name || file.Number != int64(index+1) || file.ByteCount != int64(len(contents[index])) || !fileNameLike(file.Key) || seen[file.Key] {
			t.Fatalf("%d waits as %+v", index, file)
		}
		seen[file.Key] = true
		// it can be taken again until it is saved, and by its own key alone
		for range 2 {
			if data := takeout.taken(file.Key); !bytes.Equal(data, contents[index]) {
				t.Fatalf("%s has %d bytes, not %d", name, len(data), len(contents[index]))
			}
		}
		if data := takeout.taken("page-file-other"); data != nil {
			t.Fatal("another key got a file")
		}
		takeout.Saved("page-file-other")
		if waiting := takeout.Waiting(); waiting == nil || waiting.Key != file.Key {
			t.Fatalf("after another key's save %+v waits", waiting)
		}
		takeout.Saved(file.Key)
		takeout.Saved(file.Key)
		for waiting := takeout.Waiting(); waiting != nil && waiting.Key == file.Key; waiting = takeout.Waiting() {
			<-takeout.changes
		}
		if data := takeout.taken(file.Key); data != nil {
			t.Fatal("a saved file is given again")
		}
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if left := takeout.left(); left != "" {
		t.Errorf("left %q", left)
	}

	// the core looks at what it wrote by name and size
	listed := map[string]int64{}
	if err := folder.ListFiles("ur-takeout", func(name string, byteCount int64) error { listed[name] = byteCount; return nil }); err != nil || len(listed) != 3 || listed[names[1]] != 70_000 {
		t.Errorf("it lists %v, %v", listed, err)
	}
	if err := folder.ListFiles("ur-take", func(name string, byteCount int64) error { return errors.New(name) }); err != nil {
		t.Errorf("a prefix that is no folder lists %v", err)
	}
	reader, byteCount, err := folder.OpenFile(names[0])
	if err != nil || byteCount != 900 {
		t.Fatalf("it opens with %d bytes, %v", byteCount, err)
	}
	reader.Close()
	if _, _, err := folder.OpenFile("ur-takeout/none"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a file that isn't there: %v", err)
	}
}

func fileNameLike(key string) bool {
	return len(key) == len(pageTakeoutKeyPrefix)+32 && key[:len(pageTakeoutKeyPrefix)] == pageTakeoutKeyPrefix
}

// A cancel ends the wait, and what waited goes. The copy goes on here with what the page has, a new one without.
func TestPageTakeoutGoesOnAfterACancel(t *testing.T) {
	testFakeOpfs(t)
	takeout := newTestPageTakeout(t, testOpfsFs(t))
	folder, err := takeout.Folder(true)
	if err != nil {
		t.Fatal(err)
	}
	write := func(folder sidecar.StorageFolder, name string) chan error {
		written := make(chan error, 1)
		go func() { written <- testPageStorageExportWrite(folder, name, []byte(name)) }()
		return written
	}
	first := write(folder, "one.zip")
	takeout.Saved(takeout.next().Key)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	second := write(folder, "two.zip")
	takeout.next()
	folder.(sidecar.TakeoutFolderEnder).CancelCopy()
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Fatalf("the wait ended with %v", err)
	}
	if left := takeout.left(); left != "" || takeout.Waiting() != nil {
		t.Errorf("left %q, and %+v waits", left, takeout.Waiting())
	}
	if _, err := folder.CreateFile("three.zip"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled copy writes on: %v", err)
	}
	// the core says that the copy has ended, and its room goes with it, not only what waited
	folder.(sidecar.TakeoutFolderEnder).EndCopy()
	if names, err := takeout.disk.StorageRoots(); err != nil || len(names) != 0 {
		t.Errorf("after the end there are %q, %v", names, err)
	}

	again, err := takeout.Folder(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, byteCount, err := again.OpenFile("one.zip"); err != nil || byteCount != 7 {
		t.Errorf("what the page has is gone: %d, %v", byteCount, err)
	}
	third := write(again, "two.zip")
	if file := takeout.next(); file.Number != 2 {
		t.Errorf("it goes on with %+v", file)
	}
	takeout.Saved(takeout.next().Key)
	if err := <-third; err != nil {
		t.Fatal(err)
	}
	anew, err := takeout.Folder(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := anew.OpenFile("one.zip"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a new copy has an earlier one's: %v", err)
	}

	// the sign-out ends it for good
	last := write(anew, "last.zip")
	takeout.next()
	takeout.SignedOut()
	if err := <-last; err == nil {
		t.Error("it was saved after the sign-out")
	}
	if names, err := takeout.disk.StorageRoots(); err != nil || len(names) != 0 {
		t.Errorf("left %q, %v", names, err)
	}
	if _, err := takeout.Folder(true); err == nil {
		t.Error("another copy began after the sign-out")
	}
}

// The page takes a waiting file by file_take, as it takes every other, and only while its member is admitted.
func TestPageTakeoutFilesAreTaken(t *testing.T) {
	testFakeOpfs(t)
	takeout := newTestPageTakeout(t, testOpfsFs(t))
	controllers := newTestPageControllers(t)
	controllers.takeout = func() *pageTakeout { return takeout.pageTakeout }
	folder, err := takeout.Folder(true)
	if err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() { written <- testPageStorageExportWrite(folder, "one.zip", []byte("content")) }()
	key := takeout.next().Key
	request := []byte(`{"id":"t1","op":"file_take","file":"` + key + `"}`)
	raw, file := controllers.takeFile(request)
	if reply := testPageFileReply(t, raw); !reply.Ok || reply.File != key || file.Get("size").Int() != 7 {
		t.Fatalf("answered %s", raw)
	}
	controllers.isAdmitted = false
	raw, file = controllers.takeFile(request)
	if reply := testPageFileReply(t, raw); reply.Code != "unavailable" || !file.IsNull() {
		t.Fatalf("with no admission: %s", raw)
	}
	controllers.isAdmitted = true
	takeout.Saved(key)
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	raw, file = controllers.takeFile(request)
	if reply := testPageFileReply(t, raw); reply.Code != "not_found" || !file.IsNull() {
		t.Fatalf("saved: %s", raw)
	}
}

// Two tabs have a room each. What one left that is gone goes as soon as another Worker starts, with no copy asked for, and
// the room of one that lives stays, as do the stores beside them.
func TestPageTakeoutRoomsAreEachWorkersOwn(t *testing.T) {
	testFakeOpfs(t)
	disk := testOpfsFs(t)
	settings := defaultOpfsSettings()
	settings.HeldTimeout = 0
	otherDisk := newOpfsFs(disk.Instance, settings)
	if _, err := disk.OpenStorageRoot("network"); err != nil {
		t.Fatal(err)
	}
	// a tab that was closed with a file waiting: nobody has its lock
	gone, err := disk.OpenStorageRoot("network" + sidecar.StorageTakeoutRoomSuffix + "gone")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gone.CreateFile("file-1")
	if err == nil {
		_, err = plain.WriteAt([]byte("plain"), 0)
		err = errors.Join(err, plain.Close())
	}
	if err != nil {
		t.Fatal(err)
	}

	first := newTestPageTakeout(t, disk)
	first.sweep()
	folder, err := first.Folder(true)
	if err != nil {
		t.Fatal(err)
	}
	// a place that was picked has no room yet
	if names, err := disk.StorageRoots(); err != nil || !slices.Equal(names, []string{"network"}) {
		t.Fatalf("before a file there are %q, %v", names, err)
	}
	written := make(chan error, 1)
	go func() { written <- testPageStorageExportWrite(folder, "one.zip", []byte("content")) }()
	key := first.next().Key
	if names, err := disk.StorageRoots(); err != nil || len(names) != 2 || !slices.Contains(names, "network") || !slices.Contains(names, first.prefix+first.id) {
		t.Fatalf("there are %q, %v", names, err)
	}

	second := newTestPageTakeout(t, otherDisk)
	second.sweep()
	if _, err := second.Folder(true); err != nil {
		t.Fatal(err)
	}
	if data := second.taken(key); data != nil || second.Waiting() != nil {
		t.Error("another tab has the file")
	}
	if data := first.taken(key); string(data) != "content" {
		t.Errorf("the file has %q", data)
	}
	first.Saved(key)
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	second.Close()
	first.Close()
	if names, err := disk.StorageRoots(); err != nil || !slices.Equal(names, []string{"network"}) {
		t.Errorf("left %q, %v", names, err)
	}
}
