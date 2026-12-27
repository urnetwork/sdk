//go:build !ios_extension && !js

// A view is scoped to the active sign-in and one particular enrollment.
// Every request and reply passes the app's live membership check.
package sdk

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/urnetwork/sidecar"
)

// The application supplies this off-main check together with the file handle.
type FileEditorGuard interface {
	VerifyFileMember() bool
}

// The application may supply an independent system picker for a view.
type fileViewSidecar struct {
	*SidecarFiles
	guard FileEditorGuard
	host  SidecarFileHost
}

// Losing membership is terminal for the view, even on re-enrollment.
func (self *fileViewSidecar) valid() bool {
	return self.owner.ctx.Err() == nil && self.guard.VerifyFileMember() && self.owner.ctx.Err() == nil
}

// A picker belongs to one view. The shared platform host is used only
// by callers who did not supply their own picker. The screen shows no
// failure for a picker the person closed.
func (self *fileViewSidecar) Export(id, action string) (string, error) {
	export := self.SidecarFiles.Export
	if self.host != nil {
		export = func(id, action string) (string, error) { return self.exportWithHost(id, action, self.host) }
	}
	reply, err := export(id, action)
	if errors.Is(err, errFilePickerClosed) {
		return "", nil
	}
	return reply, err
}

// The copy goes where the person said, with no picker of the app's.
func (self *fileViewSidecar) ExportTo(id, path string) (string, error) {
	return self.exportWithHost(id, "export", &fileViewFolder{path: path, valid: self.valid})
}

// A picker whose answer is known: the path that the app's own dialog gave.
type fileViewFolder struct {
	path  string
	valid func() bool
}

func (self *fileViewFolder) Share(fileJson string) (string, error) {
	return "", sidecar.ErrFileExportCanceled
}

func (self *fileViewFolder) Export(fileJson string) (string, error) {
	var file sidecar.FileExportData
	if err := json.Unmarshal([]byte(fileJson), &file); err != nil {
		return "", err
	}
	if !self.valid() {
		return "", sidecar.ErrFileExportCanceled
	}
	if err := writeFileViewCopy(self.path, file.Content); err != nil {
		return "", err
	}
	data, err := json.Marshal(&sidecar.FileDestination{Kind: "folder"})
	return string(data), err
}

// Replaces no folder, link or device, and leaves what stands at path as it is
// until the copy is whole.
func writeFileViewCopy(path string, content []byte) (returnErr error) {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("not a file that can be replaced")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".ur-export-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = temp.Close()
		if returnErr != nil {
			_ = os.Remove(temp.Name())
		}
	}()
	if _, err := temp.Write(content); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// The member that a view opened for, as its guard.
type fileViewMember struct{ member sidecarViewMember }

func (self *fileViewMember) VerifyFileMember() bool {
	return self.member.current()
}

// The file screen (T43 to T46) of the member signed in to api, with this
// Sidecar's files. It ends with Close, or with the Sidecar. nil while no files
// can be read here. An app that shows a system picker binds its own view with
// AttachEditorWithHost instead.
func (self *Sidecar) OpenFileEditorViewController(api *Api) *FileEditorViewController {
	files := self.Files()
	member := newSidecarViewMember(self, api)
	if files == nil || !member.current() {
		return nil
	}
	view := newFileEditorViewController(self.ctx)
	if !files.AttachEditor(view, &fileViewMember{member: member}) {
		view.Close()
		return nil
	}
	return view
}

// Bind a fresh controller from the device manager to these file operations.
func (self *SidecarFiles) AttachEditor(view *FileEditorViewController, guard FileEditorGuard) bool {
	return self.AttachEditorWithHost(view, guard, nil)
}

// Android and Apple callers keep native pickers scoped to the presenting window.
func (self *SidecarFiles) AttachEditorWithHost(view *FileEditorViewController, guard FileEditorGuard, host SidecarFileHost) bool {
	return self != nil && self.owner != nil && self.owner.ctx != nil && self.owner.ctx.Err() == nil && guard != nil && view != nil && view.bind(&fileViewSidecar{SidecarFiles: self, guard: guard, host: host})
}
