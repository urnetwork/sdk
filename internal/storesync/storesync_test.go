// Member and Sync on the host's platform: what a sync opens, and a store that is not there.

package storesync

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// A file handed to the drive and a store synced: Sync opens each directory directly under the store's and then its own
// where the platform flushes directories one by one, only the store's where one syncfs takes the filesystem, and none
// on Windows.
func TestSyncTakesTheStoreAndEachDirectoryUnderIt(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(directory, "keys", "record"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("a batched record")); err != nil {
		t.Fatal(err)
	}
	if err := Member(file); err != nil {
		t.Fatalf("the file was not handed to the drive: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "compiled"), []byte("a record at the top"), 0600); err != nil {
		t.Fatal(err)
	}
	opened := []string{}
	open := func(name string) (*os.File, error) {
		opened = append(opened, name)
		return os.Open(name)
	}
	if err := Sync(open, os.ReadDir, directory); err != nil {
		t.Fatalf("the store did not sync: %v", err)
	}
	var want []string
	switch runtime.GOOS {
	case "linux", "android":
		want = []string{directory}
	case "windows":
		want = []string{}
	default:
		want = []string{filepath.Join(directory, "keys"), directory}
	}
	if !slices.Equal(opened, want) {
		t.Errorf("the sync opened %v, not %v", opened, want)
	}
}

// A store whose directory is not there does not sync, where the platform syncs directories at all.
func TestSyncOfAStoreThatIsNotThereFails(t *testing.T) {
	err := Sync(os.Open, os.ReadDir, filepath.Join(t.TempDir(), "absent"))
	if runtime.GOOS == "windows" {
		if err != nil {
			t.Errorf("Windows syncs no directory, yet: %v", err)
		}
		return
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an absent store synced: %v", err)
	}
}
