package sdk

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// The extender directory's streamed save (localStateExtenderStore.SaveStream):
// the envelope goes to a temporary file that replaces `.extenders` only
// whole, so a write that fails, or a process killed mid-write, leaves the
// previous envelope as it was.

// The temporary files a streamed save left in the storage directory.
func testExtenderStoreTempPaths(t *testing.T, localState *LocalState) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(localState.localStorageDir, extenderStoreFileName+".tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// A streamed save replaces the envelope with every byte written, private to
// this user and with no temporary file left; a read-only process writes
// nothing; and an envelope of no bytes removes the file, as Save does.
func TestExtenderStoreSaveStreamReplacesTheEnvelopeWhole(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)
	store := newLocalStateExtenderStore(localState)
	path := filepath.Join(localState.localStorageDir, extenderStoreFileName)
	if err := store.Save([]byte(`{"version":1}`)); err != nil {
		t.Fatal(err)
	}

	pieces := [][]byte{
		bytes.Repeat([]byte{'a'}, 10*1024),
		[]byte("b"),
		bytes.Repeat([]byte{'c'}, 64*1024),
	}
	if err := store.SaveStream(func(writer io.Writer) error {
		for _, piece := range pieces {
			if _, err := writer.Write(piece); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stateBytes, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stateBytes, bytes.Join(pieces, nil)) {
		t.Fatalf("stored %d bytes, expected the %d streamed", len(stateBytes), len(bytes.Join(pieces, nil)))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != LocalStorageFilePermissions {
			t.Fatalf("the envelope's mode = %v, expected %v", info.Mode().Perm(), os.FileMode(LocalStorageFilePermissions))
		}
	}
	if tempPaths := testExtenderStoreTempPaths(t, localState); len(tempPaths) != 0 {
		t.Fatalf("the save left %q", tempPaths)
	}

	// a read-only process (K5) writes nothing and asks for nothing
	SetExtenderStoreReadOnly(true)
	t.Cleanup(func() { SetExtenderStoreReadOnly(false) })
	called := false
	if err := store.SaveStream(func(writer io.Writer) error {
		called = true
		return nil
	}); err != nil || called {
		t.Fatalf("a read-only save returned %v and called write = %t", err, called)
	}
	if stateBytes, err := store.Load(); err != nil || !bytes.Equal(stateBytes, bytes.Join(pieces, nil)) {
		t.Fatalf("a read-only save changed the envelope (err = %v)", err)
	}
	SetExtenderStoreReadOnly(false)

	if err := store.SaveStream(func(writer io.Writer) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an empty envelope left the file: %v", err)
	}
	if tempPaths := testExtenderStoreTempPaths(t, localState); len(tempPaths) != 0 {
		t.Fatalf("the empty save left %q", tempPaths)
	}
}

// A streamed save that fails part way leaves the previous envelope as it was
// and no temporary file behind. Written in place, as os.WriteFile writes, the
// file was truncated before the first byte, so the next start loaded nothing:
// the case of the iOS packet tunnel extension killed by jetsam mid-save.
func TestExtenderStoreFailedSaveStreamKeepsThePreviousEnvelope(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)
	store := newLocalStateExtenderStore(localState)
	previous := []byte(`{"version":1,"records":[],"addresses":[{"ip":"192.0.2.1","source":"manual"}]}`)
	if err := store.Save(previous); err != nil {
		t.Fatal(err)
	}

	writeErr := errors.New("the encoding failed part way")
	err := store.SaveStream(func(writer io.Writer) error {
		if _, err := writer.Write(bytes.Repeat([]byte{'x'}, 8*1024)); err != nil {
			return err
		}
		return writeErr
	})
	if !errors.Is(err, writeErr) {
		t.Fatalf("the failed save returned %v, expected the write's error", err)
	}
	stateBytes, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stateBytes, previous) {
		t.Fatalf("the envelope is %d bytes after the failed save, expected the previous %d", len(stateBytes), len(previous))
	}
	if tempPaths := testExtenderStoreTempPaths(t, localState); len(tempPaths) != 0 {
		t.Fatalf("the failed save left %q", tempPaths)
	}
}

// A temporary file a killed save left behind is removed by the next save once
// it is older than StaleTempTimeout, and one younger -- a save in flight in
// another directory over the same storage -- is left alone.
func TestExtenderStoreSaveStreamRemovesTheTempsOfAKilledSave(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)
	store := newLocalStateExtenderStore(localState)
	stalePath := filepath.Join(localState.localStorageDir, extenderStoreFileName+".tmp-stale")
	freshPath := filepath.Join(localState.localStorageDir, extenderStoreFileName+".tmp-fresh")
	for _, tempPath := range []string{stalePath, freshPath} {
		if err := os.WriteFile(tempPath, []byte(`{"vers`), LocalStorageFilePermissions); err != nil {
			t.Fatal(err)
		}
	}
	// written a year ago, far past StaleTempTimeout
	staleTime := time.Now().Add(-365 * 24 * time.Hour)
	if err := os.Chtimes(stalePath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	if err := store.SaveStream(func(writer io.Writer) error {
		_, err := writer.Write([]byte(`{"version":1}`))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stalePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the stale temporary file is still there: %v", err)
	}
	if _, err := os.Lstat(freshPath); err != nil {
		t.Fatalf("the fresh temporary file was removed: %v", err)
	}
	if stateBytes, err := store.Load(); err != nil || string(stateBytes) != `{"version":1}` {
		t.Fatalf("stored %q, %v", stateBytes, err)
	}
}
