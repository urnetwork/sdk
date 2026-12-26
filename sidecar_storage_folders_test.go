//go:build !ios_extension && !js && !windows

package sdk

// The app's folder seam as the core's folder (sidecar_storage_folders.go; QD-1870), over a fake seam that hands out
// raw descriptors of a temporary directory as a document picker's would: a file appears under its own name whole or
// not at all, an abort leaves nothing, the listing names each file under a directory with its size, removal works, and
// a seam's refusal is the folder's, which the act answers STORAGE_FOLDER. Synthetic values only.

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"

	"github.com/urnetwork/sidecar"
)

var (
	_ sidecar.StorageFolder        = (*sidecarStorageSeamFolder)(nil)
	_ sidecar.StorageFolderRemover = (*sidecarStorageSeamFolder)(nil)
)

// A seam over root, the folder each dir names, handing out raw descriptors the core owns, as an app's would.
type testStorageSeam struct {
	root   string
	refuse bool
}

func (self *testStorageSeam) path(dir string, name string) string {
	return filepath.Join(self.root, dir, filepath.FromSlash(name))
}

func (self *testStorageSeam) CreateFile(dir string, name string) int32 {
	target := self.path(dir, name)
	if self.refuse || os.MkdirAll(filepath.Dir(target), 0o700) != nil {
		return -1
	}
	descriptor, err := syscall.Open(target, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL, 0o600)
	if err != nil {
		return -1
	}
	return int32(descriptor)
}

func (self *testStorageSeam) OpenFile(dir string, name string) int32 {
	descriptor, err := syscall.Open(self.path(dir, name), syscall.O_RDONLY, 0)
	if self.refuse || err != nil {
		return -1
	}
	return int32(descriptor)
}

func (self *testStorageSeam) ListFiles(dir string) *StringList {
	list := NewStringList()
	base := filepath.Join(self.root, dir)
	filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			relative, _ := filepath.Rel(base, path)
			list.Add(filepath.ToSlash(relative))
		}
		return nil
	})
	return list
}

func (self *testStorageSeam) RenameFile(dir string, from string, to string) int32 {
	if self.refuse || os.Rename(self.path(dir, from), self.path(dir, to)) != nil {
		return -1
	}
	return 0
}

func (self *testStorageSeam) RemoveFile(dir string, name string) int32 {
	if err := os.Remove(self.path(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return -1
	}
	return 0
}

// The folder's files with their sizes, as the core's listing visits them.
func testStorageListed(t *testing.T, folder sidecar.StorageFolder, prefix string) []string {
	t.Helper()
	listed := []string{}
	if err := folder.ListFiles(prefix, func(name string, byteCount int64) error {
		listed = append(listed, name+":"+strings.Repeat("x", int(byteCount)))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(listed)
	return listed
}

func TestSidecarStorageFolderSeamCommitsWholeAndRemoves(t *testing.T) {
	seam := &testStorageSeam{root: t.TempDir()}
	folder := newSidecarStorageSeamFolder(seam, "picked")

	// a file being written is under another name until its Commit
	writer, err := folder.CreateFile("export-1/objects/a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := folder.OpenFile("export-1/objects/a"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a file before its Commit: %v", err)
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	file, byteCount, err := folder.OpenFile("export-1/objects/a")
	if err != nil || byteCount != 3 {
		t.Fatalf("the committed file: %d %v", byteCount, err)
	}
	content, _ := io.ReadAll(file)
	file.Close()
	if string(content) != "abc" {
		t.Fatalf("its content %q", content)
	}
	// an abort leaves nothing, not even its part
	aborted, err := folder.CreateFile("export-1/objects/b")
	if err != nil {
		t.Fatal(err)
	}
	aborted.Write([]byte("half"))
	aborted.Abort()
	if listed := testStorageListed(t, folder, ""); strings.Join(listed, ",") != "export-1/objects/a:xxx" {
		t.Fatalf("after an abort: %v", listed)
	}
	// the listing under a directory, and removal
	other, _ := folder.CreateFile("export-2/manifest")
	other.Write([]byte("m"))
	if err := other.Commit(); err != nil {
		t.Fatal(err)
	}
	if listed := testStorageListed(t, folder, "export-2"); strings.Join(listed, ",") != "export-2/manifest:x" {
		t.Fatalf("under export-2: %v", listed)
	}
	if err := folder.RemoveFile("export-2/manifest"); err != nil {
		t.Fatal(err)
	}
	if err := folder.RemoveFile("export-2/manifest"); err != nil {
		t.Fatalf("none there: %v", err)
	}
	// a name no folder holds, and a seam that refuses
	for _, name := range []string{"", "../a", "a//b", "a\\b"} {
		if _, err := folder.CreateFile(name); !errors.Is(err, sidecar.ErrStorageFolderName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	seam.refuse = true
	_, err = folder.CreateFile("export-3/a")
	if refusal := sidecar.StorageActRefusal(err); refusal == nil || refusal.Code != sidecar.StorageRefusalFolder {
		t.Fatalf("a refused file: %v", err)
	}
}

// A restore that stopped keeps this device's store closed, so there is no Storage() to hold the app's seam: "Restore from an
// export" opens the picked folder through the Sidecar's own all the same, and through a path where the app set none. With an
// open store it is Storage()'s seam too, and an app that set only that one is read as before.
func TestARestoreOpensThePickedFolderWhileTheStoreIsClosed(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "picked"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "picked", "manifest"), []byte("xyz"), 0o600); err != nil {
		t.Fatal(err)
	}
	seam := &testStorageSeam{root: root}
	picked := func(owner *Sidecar, dir string) (sidecar.StorageFolder, error) {
		source, isCore := owner.storageRestoreSource().(*sidecarStorageRestoreCoreSource)
		if !isCore {
			t.Fatal("the restore isn't this process's")
		}
		return source.folderOf(dir)
	}
	reads := func(when string, owner *Sidecar, dir string) {
		t.Helper()
		folder, err := picked(owner, dir)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if listed := testStorageListed(t, folder, ""); len(listed) != 1 || listed[0] != "manifest:xxx" {
			t.Fatalf("%s the folder holds %v", when, listed)
		}
	}

	closed := &Sidecar{}
	if closed.Storage() != nil {
		t.Fatal("a store is open")
	}
	if _, err := picked(closed, "picked"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("a folder's name with no seam: %v", err)
	}
	reads("by its path", closed, filepath.Join(root, "picked"))
	closed.SetStorageFolders(seam)
	reads("through the Sidecar's seam", closed, "picked")
	closed.SetStorageFolders(nil)
	reads("by its path again", closed, filepath.Join(root, "picked"))

	open := &Sidecar{storage: &SidecarStorage{}}
	open.Storage().SetFolders(seam)
	reads("through Storage()'s seam alone", open, "picked")
	open.Storage().SetFolders(nil)
	open.SetStorageFolders(seam)
	reads("through both", open, "picked")
	if open.storage.folders != SidecarStorageFolders(seam) {
		t.Fatal("the Export doesn't take the Sidecar's seam")
	}
}
