//go:build !ios_extension && !js

// A view is scoped to the active sign-in and one particular enrollment.
// Every request and reply passes the app's live membership check.
package sdk

import "errors"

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

// Bind a fresh controller from the device manager to these file operations.
func (self *SidecarFiles) AttachEditor(view *FileEditorViewController, guard FileEditorGuard) bool {
	return self.AttachEditorWithHost(view, guard, nil)
}

// Android and Apple callers keep native pickers scoped to the presenting window.
func (self *SidecarFiles) AttachEditorWithHost(view *FileEditorViewController, guard FileEditorGuard, host SidecarFileHost) bool {
	return self != nil && self.owner != nil && self.owner.ctx != nil && self.owner.ctx.Err() == nil && guard != nil && view != nil && view.bind(&fileViewSidecar{SidecarFiles: self, guard: guard, host: host})
}
