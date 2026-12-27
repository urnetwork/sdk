//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Folders held in memory, and what the next change answers.
type testGivenFoldersSource struct {
	folders []sidecarGivenFolder
	stands  map[string]string
	err     error
}

func (self *testGivenFoldersSource) read(ctx context.Context) ([]sidecarGivenFolder, error) {
	return slices.Clone(self.folders), nil
}

func (self *testGivenFoldersSource) states(ctx context.Context) (map[string]string, error) {
	return self.stands, nil
}

func (self *testGivenFoldersSource) give(key string, name string, place string, bookmark []byte) error {
	if self.err != nil {
		return self.err
	}
	if key == "" {
		self.folders = append(self.folders, sidecarGivenFolder{key: string(bookmark), name: name, place: place})
	}
	self.stands = map[string]string{"a": SidecarGivenFolderReady, "b": SidecarGivenFolderErrorAway}
	return nil
}

func (self *testGivenFoldersSource) setCanWrite(key string, canWrite bool) error {
	if self.err == nil {
		self.folders[0].canWrite = canWrite
	}
	return self.err
}

func (self *testGivenFoldersSource) remove(key string) error {
	self.folders = slices.DeleteFunc(self.folders, func(folder sidecarGivenFolder) bool { return folder.key == key })
	return self.err
}

// The page shows each folder and how it stands, a change at once, and the truth again where a change isn't kept.
func TestSidecarGivenFoldersPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testGivenFoldersSource{folders: []sidecarGivenFolder{{key: "a", name: "Taxes", place: "iCloud Drive"}}, stands: map[string]string{"a": SidecarGivenFolderErrorRight}}
		page := newSidecarGivenFoldersViewController(ownerCtx, source, nil, defaultSidecarViewSettings())
		defer page.Close()
		shown := func() string {
			sidecarViewSettle()
			lines := []string{}
			for _, row := range page.GetSnapshot().Rows.getAll() {
				line := row.Key + " " + row.StateId
				if row.CanWrite {
					line += " writes"
				}
				lines = append(lines, line)
			}
			return strings.Join(lines, ", ") + page.GetSnapshot().ErrorId
		}
		page.Start()
		connect.AssertEqual(t, shown(), "a right_lost")
		page.ChooseAgain("a", "Taxes", "", []byte("a"))
		page.Add("Notes", "", []byte("b"))
		connect.AssertEqual(t, shown(), "a ready, b away")
		page.SetCanWrite("a", true)
		connect.AssertEqual(t, shown(), "a ready writes, b away")
		source.err = sidecar.ErrGivenFolderMany
		page.Add("Third", "", []byte("c"))
		connect.AssertEqual(t, shown(), "a ready writes, b awaymany")
		source.err = errors.New("no room")
		page.SetCanWrite("a", false)
		connect.AssertEqual(t, shown(), "a ready writes, b awaynot_saved")
		source.err = nil
		page.Remove("b")
		connect.AssertEqual(t, shown(), "a ready writes")
		connect.AssertEqual(t, page.GetSnapshot().IsBusy, false)
	})
}

// An app whose folder is a directory of the test.
type testGivenFolderApp struct {
	root string
	// holds each call until it is closed, nil for nothing
	hold chan struct{}
	// a file's own descriptor for the sdk, nil for none
	dup func(file *os.File) (int, error)
}

func (self *testGivenFolderApp) CheckFolder(bookmark []byte) *SidecarGivenFolderCheck {
	return NewSidecarGivenFolderCheck()
}

func (self *testGivenFolderApp) ListFolder(bookmark []byte, directory string) *SidecarGivenFolderFiles {
	files := NewSidecarGivenFolderFiles()
	files.AddFolder("2026")
	files.AddFile("a.txt", 3, 1)
	return files
}

func (self *testGivenFolderApp) OpenFile(bookmark []byte, path string) *SidecarGivenFolderFile {
	if self.hold != nil {
		<-self.hold
	}
	answer := NewSidecarGivenFolderFile()
	file, err := os.Open(self.root + "/" + path)
	if err != nil {
		answer.ErrorId = SidecarGivenFolderErrorNoFile
		return answer
	}
	defer file.Close()
	descriptor, err := -1, errors.ErrUnsupported
	if self.dup != nil {
		descriptor, err = self.dup(file)
	}
	if err != nil {
		answer.ErrorId = SidecarGivenFolderErrorFailed
		return answer
	}
	answer.Descriptor = int32(descriptor)
	return answer
}

func (self *testGivenFolderApp) WriteFile(bookmark []byte, path string, data []byte, replaces bool) string {
	if _, err := os.Stat(self.root + "/" + path); err == nil && !replaces {
		return SidecarGivenFolderErrorExists
	}
	if os.WriteFile(self.root+"/"+path, data, 0o600) != nil {
		return SidecarGivenFolderErrorFailed
	}
	return ""
}

func (self *testGivenFolderApp) RemoveFile(bookmark []byte, path string) string {
	panic("the app fails")
}

func (self *testGivenFolderApp) DropFolder(bookmark []byte) {}
