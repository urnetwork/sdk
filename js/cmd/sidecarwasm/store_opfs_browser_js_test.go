//go:build js && wasm && sidecar_page

// The island's disk across the Workers of a real browser (store_opfs.go): what one writes the next reads. Each test
// here is one Worker's part of a run that test/sidecarwasm_opfs_chromium.mjs directs, naming the store they share in
// testOpfsBrowserStoreEnv, and is skipped in every other run.

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Names the store that the run's Workers share.
const testOpfsBrowserStoreEnv = "OPFS_BROWSER_STORE"

const (
	testOpfsBrowserKey     = "head/a/b"
	testOpfsBrowserLongKey = "seg/long"
	testOpfsBrowserBody    = "written by an earlier Worker"
	// How long a Worker waits for what the run does to its browser.
	testOpfsBrowserTimeout = time.Minute
)

func testOpfsBrowserFs(t *testing.T) *opfsFs {
	t.Helper()
	instance := os.Getenv(testOpfsBrowserStoreEnv)
	if instance == "" {
		t.Skip("a part of test/sidecarwasm_opfs_chromium.mjs")
	}
	return newOpfsFs(instance, defaultOpfsSettings())
}

func testOpfsBrowserLong() string {
	return strings.Repeat("0123456789abcdef", 512*1024) + "end"
}

// Version i of the object that a killed Worker was writing, whole only at its own length.
func testOpfsBrowserVersion(i int) string {
	return fmt.Sprintf("%d:%s", i, strings.Repeat(string(rune('a'+i%26)), 64*1024+i))
}

func TestOpfsBrowserWrite(t *testing.T) {
	cluster := testOpfsCluster(t, testOpfsBackend(t, testOpfsBrowserFs(t)))
	for key, body := range map[string]string{
		testOpfsBrowserKey: testOpfsBrowserBody, testOpfsBrowserLongKey: testOpfsBrowserLong(),
	} {
		if _, err := cluster.PutIfNoneMatch(t.Context(), key, []byte(body), nil); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
}

func TestOpfsBrowserRead(t *testing.T) {
	cluster := testOpfsCluster(t, testOpfsBackend(t, testOpfsBrowserFs(t)))
	for key, want := range map[string]string{
		testOpfsBrowserKey: testOpfsBrowserBody, testOpfsBrowserLongKey: testOpfsBrowserLong(),
	} {
		if body, err := testOpfsObject(t.Context(), cluster, key); err != nil || body != want {
			t.Errorf("%s holds %d bytes, %v, want %d", key, len(body), err, len(want))
		}
	}
}

// A store that nothing was written to, or whose site was cleared.
func TestOpfsBrowserEmpty(t *testing.T) {
	objects, more, err := testOpfsBackend(t, testOpfsBrowserFs(t)).ListObjects(t.Context(), "", 10)
	if err != nil || more || len(objects) != 0 {
		t.Errorf("%d objects, more %t, %v", len(objects), more, err)
	}
}

// Writes one version after another until the run closes the tab. Each line says a version that the store has taken.
func TestOpfsBrowserWriteForever(t *testing.T) {
	cluster := testOpfsCluster(t, testOpfsBackend(t, testOpfsBrowserFs(t)))
	etag, err := cluster.PutIfNoneMatch(t.Context(), testOpfsBrowserKey, []byte(testOpfsBrowserVersion(0)), nil)
	for i := 1; err == nil; i += 1 {
		fmt.Printf("version %d\n", i-1)
		etag, err = cluster.PutIfMatch(t.Context(), testOpfsBrowserKey, etag, []byte(testOpfsBrowserVersion(i)), nil)
	}
	t.Fatal(err)
}

// After it: one whole version stands, the last the store said it took or the one it was writing, and it takes another.
func TestOpfsBrowserAfterTheEnd(t *testing.T) {
	cluster := testOpfsCluster(t, testOpfsBackend(t, testOpfsBrowserFs(t)))
	taken, err := strconv.Atoi(os.Getenv("OPFS_BROWSER_VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	object, err := cluster.Get(t.Context(), testOpfsBrowserKey)
	if err != nil {
		t.Fatal(err)
	}
	object.Body.Close()
	body, err := testOpfsObject(t.Context(), cluster, testOpfsBrowserKey)
	if err != nil {
		t.Fatal(err)
	}
	number, _, _ := strings.Cut(body, ":")
	version, err := strconv.Atoi(number)
	if err != nil || body != testOpfsBrowserVersion(version) || version < taken {
		t.Fatalf("version %q in %d bytes, %v, after version %d was taken", number, len(body), err, taken)
	}
	fmt.Printf("stands at %d, taken %d\n", version, taken)
	if _, err := cluster.PutIfMatch(t.Context(), testOpfsBrowserKey, object.Etag, []byte("next"), nil); err != nil {
		t.Errorf("the next write: %v", err)
	}
}

// Has the store until its tab closes.
func TestOpfsBrowserHolds(t *testing.T) {
	testOpfsBackend(t, testOpfsBrowserFs(t))
	fmt.Println("holds")
	<-t.Context().Done()
}

// Another tab's store is refused, never opened twice.
func TestOpfsBrowserIsHeld(t *testing.T) {
	storageFs := testOpfsBrowserFs(t)
	storageFs.settings.HeldTimeout = time.Second
	backend, err := sidecar.OpenStorageBackend(storageFs, "network", nil, nil)
	if err == nil {
		backend.Close()
	}
	if !errors.Is(err, sidecar.ErrStorageHeld) {
		t.Errorf("another tab's store: %v", err)
	}
}

// Fills the quota that the run set: what stood stays whole, and once objects go there is room again.
func TestOpfsBrowserFillsTheQuota(t *testing.T) {
	storageFs := testOpfsBrowserFs(t)
	backend := testOpfsBackend(t, storageFs)
	cluster := testOpfsCluster(t, backend)
	if _, err := cluster.PutIfNoneMatch(t.Context(), testOpfsBrowserKey, []byte(testOpfsBrowserBody), nil); err != nil {
		t.Fatal(err)
	}
	part := bytes.Repeat([]byte("x"), 1024*1024)
	count := 0
	var full error
	for ; full == nil && count < 256; count += 1 {
		_, full = cluster.PutIfNoneMatch(t.Context(), fmt.Sprintf("seg/%d", count), part, nil)
	}
	if !errors.Is(full, sidecar.ErrStorageDiskFull) {
		t.Fatalf("after %d writes of 1 MiB: %v", count, full)
	}
	fmt.Printf("full after %d writes of 1 MiB: %v\n", count, full)
	if body, err := testOpfsObject(t.Context(), cluster, testOpfsBrowserKey); err != nil || body != testOpfsBrowserBody {
		t.Errorf("what stood holds %d bytes, %v", len(body), err)
	}
	for i := range count - 1 {
		if err := cluster.Delete(t.Context(), fmt.Sprintf("seg/%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cluster.PutIfNoneMatch(t.Context(), "seg/after", part, nil); err != nil {
		t.Errorf("once there is room: %v", err)
	}
}

// Reads until the run clears the site's data, which is an error and never an empty store.
func TestOpfsBrowserIsCleared(t *testing.T) {
	storageFs := testOpfsBrowserFs(t)
	root, err := storageFs.OpenStorageRoot("network")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lock("lock"); err != nil {
		t.Fatal(err)
	}
	fmt.Println("open")
	for deadline := time.Now().Add(testOpfsBrowserTimeout); ; {
		// another name each time, so that nothing the store remembers answers for the browser
		_, err := root.OpenFile(sidecar.NewId().String())
		if errors.Is(err, errOpfsCleared) {
			fmt.Printf("cleared: %v\n", err)
			return
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("the site was cleared, and a missing name still says: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
