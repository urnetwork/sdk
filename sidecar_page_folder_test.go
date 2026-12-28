//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The export a person gives back to ur.io's page: whose it is, and when it ends.

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A folder of one file, "a", which counts what was asked of it.
type testPageFolder struct {
	asked int
}

func (self *testPageFolder) CreateFile(name string) (sidecar.StorageFolderWriter, error) {
	self.asked += 1
	return nil, errors.New("withheld")
}

func (self *testPageFolder) OpenFile(name string) (io.ReadCloser, int64, error) {
	self.asked += 1
	return io.NopCloser(strings.NewReader(name)), int64(len(name)), nil
}

func (self *testPageFolder) ListFiles(prefix string, visit func(name string, byteCount int64) error) error {
	self.asked += 1
	return visit("a", 1)
}

// Holds folder to read its files, or to read nothing and ask nothing of what it stands for.
func testPageFolderReads(t *testing.T, folder sidecar.StorageFolder, given *testPageFolder, reads bool) {
	t.Helper()
	asked := given.asked
	_, byteCount, openErr := folder.OpenFile("a")
	listed := 0
	listErr := folder.ListFiles("", func(name string, byteCount int64) error { listed += 1; return nil })
	if reads && (openErr != nil || byteCount != 1 || listErr != nil || listed != 1) {
		t.Fatalf("reads %d bytes, %v, and lists %d, %v", byteCount, openErr, listed, listErr)
	}
	if !reads && (!errors.Is(openErr, errSidecarPageFile) || !errors.Is(listErr, errSidecarPageFile) || given.asked != asked) {
		t.Fatalf("a folder that ended: %v, %v, asked %d times", openErr, listErr, given.asked-asked)
	}
}

func TestSidecarPageFolderIsOneAndOfOneView(t *testing.T) {
	files := newTestPageFiles()
	view, other := files.ofView(), files.ofView()
	first, second := &testPageFolder{}, &testPageFolder{}
	name, err := files.addFolder(first)
	if err != nil || !sidecarPageFileNameFits(name) {
		t.Fatalf("held as %q: %v", name, err)
	}
	for _, unknown := range []string{"", "/etc", sidecarPageFilePrefix + strings.Repeat("0", 32)} {
		if _, err := view.openFolder(unknown); !errors.Is(err, errSidecarPageFile) {
			t.Fatalf("%q was opened: %v", unknown, err)
		}
	}
	folder, err := view.openFolder(name)
	if err != nil {
		t.Fatal(err)
	}
	testPageFolderReads(t, folder, first, true)
	if _, err := folder.CreateFile("b"); !errors.Is(err, errSidecarPageFile) || first.asked != 2 {
		t.Fatalf("written to: %v", err)
	}
	if _, err := other.openFolder(name); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("another view opened it: %v", err)
	}
	if got := readTestPageFile(view, name); got != errSidecarPageFile.Error() {
		t.Fatalf("read as a file: %q", got)
	}
	if again, err := view.openFolder(name); err != nil || again != folder {
		t.Fatalf("its own view opened it again: %v", err)
	}
	// another pick takes its place, for whichever view opens it first
	next, err := files.addFolder(second)
	if err != nil || next == name {
		t.Fatalf("held as %q: %v", next, err)
	}
	testPageFolderReads(t, folder, first, false)
	if folder, err = other.openFolder(next); err != nil {
		t.Fatal(err)
	}
	// a view that had the one before lets nothing else go
	view.close()
	testPageFolderReads(t, folder, second, true)
	other.close()
	testPageFolderReads(t, folder, second, false)
	if _, err := other.openFolder(next); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("opened by a view that closed: %v", err)
	}
}

func TestSidecarPageFolderEndsWithTheFiles(t *testing.T) {
	files := newTestPageFiles()
	view := files.ofView()
	given := &testPageFolder{}
	name, err := files.addFolder(given)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := view.openFolder(name)
	if err != nil {
		t.Fatal(err)
	}
	files.close()
	testPageFolderReads(t, folder, given, false)
	if _, err := files.addFolder(given); !errors.Is(err, errSidecarPageFile) {
		t.Fatalf("held after the end: %v", err)
	}
}
