//go:build js && wasm && sidecar_page

// The island's disk in the page Worker (store_opfs.go). In Node, under test/sidecarwasm_harness.mjs, these run on the
// fake private file system (test/fake_opfs.mjs), whose control they arm. The conformance tests ask nothing of the fake,
// and run in a Worker of Chromium too, on the browser's own (test/sidecarwasm_opfs_chromium.mjs).

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/sidecartest/blobsuite"
	"github.com/urnetwork/sidecar/sidecartest/storagefssuite"
)

// The fake's control, failing a test run anywhere but the harness.
func testFakeOpfs(t *testing.T) js.Value {
	t.Helper()
	control := js.Global().Get("fakeOpfs")
	if control.Type() != js.TypeObject {
		t.Fatal("no fake private file system: run under test/sidecarwasm_harness.mjs")
	}
	return control
}

// Stores of the test's own, so tests share nothing.
func testOpfsFs(t *testing.T) *opfsFs {
	return newOpfsFs(strings.ToLower(t.Name())+"-"+sidecar.NewId().String(), defaultOpfsSettings())
}

// The store "network" of storageFs, open until the test ends.
func testOpfsBackend(t *testing.T, storageFs sidecar.StorageFs) *sidecar.StorageBackend {
	t.Helper()
	backend, err := sidecar.OpenStorageBackend(storageFs, "network", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { backend.Close() })
	return backend
}

func testOpfsCluster(t *testing.T, backend *sidecar.StorageBackend) sidecar.BlobCluster {
	t.Helper()
	cluster, err := backend.BlobStore().Cluster(sidecar.StorageMetadataClusterId)
	if err != nil {
		t.Fatal(err)
	}
	return cluster
}

// The object at key, "" for none.
func testOpfsObject(ctx context.Context, cluster sidecar.BlobCluster, key string) (string, error) {
	object, err := cluster.Get(ctx, key)
	if errors.Is(err, sidecar.ErrBlobNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer object.Body.Close()
	body, err := io.ReadAll(object.Body)
	return string(body), err
}

// What every disk under a store promises.
func TestOpfsConformsAsADisk(t *testing.T) {
	storagefssuite.Run(t, func() sidecar.StorageFs { return testOpfsFs(t) })
}

// The hosted store's own suite, on evs's local backend over this disk (D-TEST-19).
func TestOpfsHoldsTheLocalBackend(t *testing.T) {
	backend := testOpfsBackend(t, testOpfsFs(t))
	blobsuite.RunStore(t, backend.BlobStore())
	cluster := testOpfsCluster(t, backend)
	clock := sidecar.RealClock{}
	settle := blobsuite.DefaultSettle()
	settle.Now, settle.Delayed = clock.Now, cluster
	blobsuite.Run(t, &blobsuite.Target{Cluster: cluster, Now: clock.Now, ClockTolerance: time.Millisecond, Settle: settle})
	objects, more, err := backend.ListObjects(t.Context(), "", 10)
	if err != nil || more || len(objects) != 0 {
		t.Errorf("after the suite: %d objects, more %t, %v", len(objects), more, err)
	}
}

// What was written stands for the next open, bodies longer than one copy included.
func TestOpfsStoreOpensAgain(t *testing.T) {
	storageFs := testOpfsFs(t)
	long := strings.Repeat("0123456789abcdef", 64*1024) + "end"
	func() {
		backend, err := sidecar.OpenStorageBackend(storageFs, "network", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer backend.Close()
		cluster := testOpfsCluster(t, backend)
		for key, body := range map[string]string{"head/a/b": "v1", "seg/long": long} {
			if _, err := cluster.PutIfNoneMatch(t.Context(), key, []byte(body), nil); err != nil {
				t.Fatalf("%s: %v", key, err)
			}
		}
	}()
	// another opener, as the next Worker is
	cluster := testOpfsCluster(t, testOpfsBackend(t, newOpfsFs(storageFs.instance, defaultOpfsSettings())))
	for key, want := range map[string]string{"head/a/b": "v1", "seg/long": long} {
		if body, err := testOpfsObject(t.Context(), cluster, key); err != nil || body != want {
			t.Errorf("%s holds %d bytes, %v, want %d", key, len(body), err, len(want))
		}
	}
}

// Two people of one network in one browser have a store each.
func TestOpfsKeepsPeopleApart(t *testing.T) {
	networkId := sidecar.NewId()
	first := newOpfsFs(sidecar.SidecarInstanceForMember(networkId, sidecar.NewId()), defaultOpfsSettings())
	second := newOpfsFs(sidecar.SidecarInstanceForMember(networkId, sidecar.NewId()), defaultOpfsSettings())
	if _, err := testOpfsCluster(t, testOpfsBackend(t, first)).PutIfNoneMatch(t.Context(), "head/a/b", []byte("first's"), nil); err != nil {
		t.Fatal(err)
	}
	// both are open at once, and neither sees the other's
	if body, err := testOpfsObject(t.Context(), testOpfsCluster(t, testOpfsBackend(t, second)), "head/a/b"); err != nil || body != "" {
		t.Errorf("the second person reads %q, %v", body, err)
	}
}

// A sign-out that removes this browser takes the person's store with all it holds, never one that is open or another
// person's, and asks again without harm where the last try was cut short.
func TestOpfsRemovesAStore(t *testing.T) {
	networkId := sidecar.NewId()
	mine := newOpfsFs(sidecar.SidecarInstanceForMember(networkId, sidecar.NewId()), defaultOpfsSettings())
	others := newOpfsFs(sidecar.SidecarInstanceForMember(networkId, sidecar.NewId()), defaultOpfsSettings())
	roots := func(storageFs *opfsFs, want ...string) {
		t.Helper()
		names, err := storageFs.StorageRoots()
		slices.Sort(names)
		if err != nil || !slices.Equal(names, want) {
			t.Fatalf("holds %q, %v, want %q", names, err, want)
		}
	}
	roots(mine)
	if err := mine.RemoveStorageRoot("network"); err != nil {
		t.Fatalf("a store that never was: %v", err)
	}
	write := func(storageFs *opfsFs, name string) *sidecar.StorageBackend {
		t.Helper()
		backend, err := sidecar.OpenStorageBackend(storageFs, name, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := testOpfsCluster(t, backend).PutIfNoneMatch(t.Context(), "head/a/b", []byte("v1"), nil); err != nil {
			t.Fatal(err)
		}
		return backend
	}
	write(others, "network").Close()
	write(mine, "network-2").Close()
	open := write(mine, "network")
	roots(mine, "network", "network-2")
	mine.settings.HeldTimeout = 100 * time.Millisecond
	if err := mine.RemoveStorageRoot("network"); !errors.Is(err, sidecar.ErrStorageHeld) {
		t.Fatalf("an open store: %v", err)
	}
	if body, err := testOpfsObject(t.Context(), testOpfsCluster(t, open), "head/a/b"); err != nil || body != "v1" {
		t.Fatalf("the open store holds %q, %v", body, err)
	}
	open.Close()
	for range 2 {
		if err := mine.RemoveStorageRoot("network"); err != nil {
			t.Fatal(err)
		}
		roots(mine, "network-2")
	}
	roots(others, "network")
	for _, name := range []string{"", ".", "..", "a/b", "network-2" + opfsOpenSuffix} {
		if err := mine.RemoveStorageRoot(name); err == nil {
			t.Errorf("%q was removed", name)
		}
	}
	// written as a store of that name that never was
	write(mine, "network").Close()
	roots(mine, "network", "network-2")
}

// A browser, or a window of one, without what a store needs says so, and is no failure of the store's.
func TestOpfsUnsupported(t *testing.T) {
	testFakeOpfs(t)
	prototype := js.Global().Get("FileSystemFileHandle").Get("prototype")
	object := js.Global().Get("Object")
	for _, method := range []string{"move", "createSyncAccessHandle"} {
		had := object.Call("getOwnPropertyDescriptor", prototype, method)
		prototype.Delete(method)
		_, err := testOpfsFs(t).OpenStorageRoot("network")
		object.Call("defineProperty", prototype, method, had)
		if !errors.Is(err, sidecar.ErrStorageUnsupported) {
			t.Errorf("a store opened without %s: %v", method, err)
		}
	}
	// Firefox refuses getDirectory in a private window
	navigatorStorage := js.Global().Get("navigator").Get("storage")
	had := navigatorStorage.Get("getDirectory")
	refuse := js.FuncOf(func(this js.Value, args []js.Value) any {
		refused := js.Global().Get("Error").New("refused")
		refused.Set("name", "SecurityError")
		return js.Global().Get("Promise").Call("reject", refused)
	})
	defer refuse.Release()
	navigatorStorage.Set("getDirectory", refuse)
	defer navigatorStorage.Set("getDirectory", had)
	if _, err := testOpfsFs(t).OpenStorageRoot("network"); !errors.Is(err, sidecar.ErrStorageUnsupported) {
		t.Errorf("a store opened where the browser refuses one: %v", err)
	}
	if names, err := testOpfsFs(t).StorageRoots(); err != nil || len(names) != 0 {
		t.Errorf("a window that can hold no store holds %q, %v", names, err)
	}
}

// Where the browser's private files can't be read just now, nobody can say that no store is in them.
func TestOpfsDoesNotCallAFailureEmpty(t *testing.T) {
	testFakeOpfs(t)
	storageFs := testOpfsFs(t)
	testOpfsBackend(t, storageFs).Close()
	navigatorStorage := js.Global().Get("navigator").Get("storage")
	had := navigatorStorage.Get("getDirectory")
	fail := js.FuncOf(func(this js.Value, args []js.Value) any {
		failed := js.Global().Get("Error").New("failed")
		failed.Set("name", "UnknownError")
		return js.Global().Get("Promise").Call("reject", failed)
	})
	defer fail.Release()
	navigatorStorage.Set("getDirectory", fail)
	names, err := storageFs.StorageRoots()
	removed := storageFs.RemoveStorageRoot("network")
	navigatorStorage.Set("getDirectory", had)
	if err == nil || removed == nil {
		t.Fatalf("it answers %q, %v, and removes with %v", names, err, removed)
	}
	if names, err := storageFs.StorageRoots(); err != nil || !slices.Equal(names, []string{"network"}) {
		t.Fatalf("read again it answers %q, %v", names, err)
	}
}

// A store another Worker has is refused, and one whose Worker is only now ending is waited for.
func TestOpfsHeldByAnotherWorker(t *testing.T) {
	control := testFakeOpfs(t)
	storageFs := testOpfsFs(t)
	storageFs.settings.HeldTimeout = 200 * time.Millisecond
	root, err := storageFs.OpenStorageRoot("network")
	if err != nil {
		t.Fatal(err)
	}
	storagefssuite.WriteFile(t, root, "lock", "")
	path := "store/" + storageFs.instance + "/network/lock"
	control.Call("hold", path)
	if _, err := root.Lock("lock"); !errors.Is(err, sidecar.ErrStorageHeld) {
		t.Fatalf("a store another Worker has: %v", err)
	}
	storageFs.settings.HeldTimeout = time.Minute
	time.AfterFunc(50*time.Millisecond, func() { control.Call("release", path) })
	lock, err := root.Lock("lock")
	if err != nil {
		t.Fatalf("a store whose Worker ended: %v", err)
	}
	lock.Close()
}

// A full quota refuses what does not fit, keeps what stood, and takes writes again once there is room.
func TestOpfsQuotaSpent(t *testing.T) {
	control := testFakeOpfs(t)
	defer control.Call("setQuota", 1024*1024*1024)
	storageFs := testOpfsFs(t)
	cluster := testOpfsCluster(t, testOpfsBackend(t, storageFs))
	etag, err := cluster.PutIfNoneMatch(t.Context(), "head/a/b", []byte("v1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	usage := control.Call("usage").Int()
	control.Call("setQuota", usage+8*1024)
	large := bytes.Repeat([]byte("x"), 64*1024)
	if _, err := cluster.PutIfMatch(t.Context(), "head/a/b", etag, large, nil); err == nil {
		t.Fatal("a write past the quota went through")
	}
	if body, err := testOpfsObject(t.Context(), cluster, "head/a/b"); err != nil || body != "v1" {
		t.Errorf("the object holds %d bytes, %v", len(body), err)
	}
	root, err := storageFs.OpenStorageRoot("network")
	if err != nil {
		t.Fatal(err)
	}
	file, err := root.CreateFile("large")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(large, 0); !errors.Is(err, sidecar.ErrStorageDiskFull) {
		t.Errorf("a write past the quota: %v", err)
	}
	if err := errors.Join(file.Close(), root.Remove("large")); err != nil {
		t.Error(err)
	}
	space, err := root.DiskSpace()
	if err != nil || space.ByteCount != int64(usage+8*1024) || space.FreeByteCount < 0 || space.ByteCount < space.FreeByteCount {
		t.Errorf("room %+v, %v", space, err)
	}
	control.Call("setQuota", 1024*1024*1024)
	if _, err := cluster.PutIfMatch(t.Context(), "head/a/b", etag, large, nil); err != nil {
		t.Errorf("once there is room: %v", err)
	}
}

// A person who clears the site's data under an open store gets errors, never an empty store.
func TestOpfsClearedWhileOpen(t *testing.T) {
	control := testFakeOpfs(t)
	storageFs := testOpfsFs(t)
	root, err := storageFs.OpenStorageRoot("network")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := root.Lock("lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	storagefssuite.WriteFile(t, root, "file", "content")
	if _, err := root.Lstat("none"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a missing name of a store that stands: %v", err)
	}
	control.Call("clear")
	_, lstatErr := root.Lstat("file")
	_, openErr := root.OpenFile("other")
	_, createErr := root.CreateFile("other")
	_, listErr := root.OpenDirectory(".")
	for what, err := range map[string]error{"lstat": lstatErr, "open": openErr, "create": createErr, "list": listErr} {
		if !errors.Is(err, errOpfsCleared) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s of a cleared store: %v", what, err)
		}
	}
}

// What a Worker that ended left of open files without a name goes when the next one takes the lock.
func TestOpfsClearsWhatAnEndedWorkerHadOpen(t *testing.T) {
	control := testFakeOpfs(t)
	storageFs := testOpfsFs(t)
	root, err := storageFs.OpenStorageRoot("network")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lock("lock"); err != nil {
		t.Fatal(err)
	}
	storagefssuite.WriteFile(t, root, "file", "content")
	if _, err := root.OpenFile("file"); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove("file"); err != nil {
		t.Fatal(err)
	}
	directory := "store/" + storageFs.instance
	if left := control.Call("files", directory).Call("join", ",").String(); left != "network.open/1,network/lock" {
		t.Fatalf("while a reader has it open: %s", left)
	}
	control.Call("restart")
	root, err = newOpfsFs(storageFs.instance, defaultOpfsSettings()).OpenStorageRoot("network")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lock("lock"); err != nil {
		t.Fatal(err)
	}
	if left := control.Call("files", directory).Call("join", ",").String(); left != "network/lock" {
		t.Errorf("after the next lock: %s", left)
	}
}

// A Worker that ends anywhere in a write or a delete leaves the old object or the new one, whole, and a store the next
// Worker opens and goes on writing: every step of each is tried. A reader has the object open meanwhile, so that the
// steps that keep its bytes for it are among them.
func TestOpfsWorkerEndsAnywhereInAWrite(t *testing.T) {
	control := testFakeOpfs(t)
	defer control.Call("restart")
	const key, before, after = "head/a/b", "the old object", "the new object, a little longer"
	works := map[string]func(ctx context.Context, cluster sidecar.BlobCluster, etag string) error{
		"replace": func(ctx context.Context, cluster sidecar.BlobCluster, etag string) error {
			_, err := cluster.PutIfMatch(ctx, key, etag, []byte(after), nil)
			return err
		},
		"delete": func(ctx context.Context, cluster sidecar.BlobCluster, etag string) error {
			return cluster.Delete(ctx, key)
		},
	}
	for name, work := range works {
		want := map[string]string{"replace": after, "delete": ""}[name]
		seen := map[string]bool{}
		isWhole := false
		for step := 0; !isWhole; step += 1 {
			if 100 < step {
				t.Fatalf("%s: no end after %d steps", name, step)
			}
			storageFs := testOpfsFs(t)
			backend, err := sidecar.OpenStorageBackend(storageFs, "network", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			cluster := testOpfsCluster(t, backend)
			etag, err := cluster.PutIfNoneMatch(t.Context(), key, []byte(before), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cluster.Get(t.Context(), key); err != nil {
				t.Fatal(err)
			}
			stopped := control.Call("stopAfter", step)
			worked := make(chan error, 1)
			go func() { worked <- work(context.Background(), cluster, etag) }()
			ended := make(chan struct{})
			go func() {
				awaitPromise(stopped)
				close(ended)
			}()
			select {
			case err := <-worked:
				if err != nil {
					t.Fatalf("%s ended after %d steps: %v", name, step, err)
				}
				isWhole = true
			case <-ended:
				// that Worker's goroutines wait for the browser forever, as an ended Worker's do
			}
			steps := control.Call("stepNames").String()
			control.Call("restart")
			next, err := sidecar.OpenStorageBackend(newOpfsFs(storageFs.instance, defaultOpfsSettings()), "network", nil, nil)
			if err != nil {
				t.Fatalf("%s after %s: the store does not open: %v", name, steps, err)
			}
			nextCluster := testOpfsCluster(t, next)
			body, err := testOpfsObject(t.Context(), nextCluster, key)
			if err != nil || (body != before && body != want) || (isWhole && body != want) {
				t.Fatalf("%s after %s: the object is %q, %v", name, steps, body, err)
			}
			seen[body] = true
			if _, err := nextCluster.PutIfNoneMatch(t.Context(), "head/a/later", []byte("later"), nil); err != nil {
				t.Fatalf("%s after %s: the store takes no write: %v", name, steps, err)
			}
			if err := next.Close(); err != nil {
				t.Fatal(err)
			}
			if left := control.Call("files", "store/"+storageFs.instance).Call("join", ",").String(); strings.Contains(left, ".open/") || strings.Contains(left, ".tmp/head") {
				t.Errorf("%s after %s: left behind %s", name, steps, left)
			}
		}
		if !seen[before] || !seen[want] {
			t.Errorf("%s: both ends were not seen: %s", name, fmt.Sprint(seen))
		}
	}
}
