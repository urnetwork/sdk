//go:build js && wasm && sidecar_page

package main

import (
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A person sees how much each of the others left in this browser and when it was written last, never their own, and is
// told when some of it can't be read. Nothing is changed by looking.
func TestOpfsListsWhatOtherPeopleLeft(t *testing.T) {
	control := testFakeOpfs(t)
	control.Call("clear")
	mine, others := testOpfsFs(t), testOpfsFs(t)
	list := func(want int) *pageLeftStorages {
		t.Helper()
		left, err := mine.LeftStorages()
		if err != nil || len(left.Storages) != want {
			t.Fatalf("%+v, %v, want %d", left, err, want)
		}
		return left
	}
	if list(0).Partial {
		t.Fatal("a browser with no storage has some that can't be read")
	}
	ownByteCount := 0
	for _, person := range []*opfsFs{mine, others} {
		ownByteCount = control.Call("usage").Int()
		backend, err := sidecar.OpenStorageBackend(person, "network", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := testOpfsCluster(t, backend).PutIfNoneMatch(t.Context(), "head/a/b", []byte("a person's"), nil); err != nil {
			t.Fatal(err)
		}
		backend.Close()
	}
	place := opfsStoreDirectoryName + "/" + others.instance
	files := control.Call("files", place)
	byteCount, object := control.Call("usage").Int()-ownByteCount, ""
	for i := range files.Length() {
		name := place + "/" + files.Index(i).String()
		control.Call("setFile", name, 1000+i, false)
		if strings.Contains(name, "/head/") {
			object = name
		}
	}
	if object == "" {
		t.Fatalf("the store has no object: %d files", files.Length())
	}
	first := list(1)
	left := first.Storages[0]
	if first.Partial || left.ByteCount != int64(byteCount) || left.LastUsedAtMillis != int64(1000+files.Length()-1) {
		t.Fatalf("%+v of %d bytes in %d files", left, byteCount, files.Length())
	}
	control.Call("setFile", object, 0, true)
	if again := list(1); !again.Partial || left.ByteCount <= again.Storages[0].ByteCount {
		t.Fatalf("a file that can't be read: %+v", again)
	}
	if now := control.Call("files", place).Length(); now != files.Length() {
		t.Fatalf("%d files are left of %d", now, files.Length())
	}
	control.Call("clear")
	list(0)
}
