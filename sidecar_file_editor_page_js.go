//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// The files of the page's own core: an agent's workspace in this browser, and the
// person's repositories. Safe for concurrent calls.
type SidecarFiles struct {
	owner *Sidecar
}

var errSidecarPageFilesNone = errors.New("the page has no files")

func (self *SidecarFiles) call(method string, args *sidecar.FileEditorCall) (*sidecar.FileEditorAnswer, error) {
	core, _ := self.owner.backends()
	if core == nil || self.owner.ctx.Err() != nil {
		return nil, errSidecarPageFilesNone
	}
	answer, err := core.FileEditorCall(self.owner.ctx, method, args)
	if err != nil {
		return nil, err
	}
	if self.owner.ctx.Err() != nil || answer == nil {
		return nil, errSidecarPageFilesNone
	}
	return answer, nil
}

// The file screen (T43 to T46) of the member this browser is enrolled as. It ends with
// Close, or with the Sidecar.
func (self *Sidecar) OpenFileEditorViewController(api *Api) *FileEditorViewController {
	core, _ := self.backends()
	member := newSidecarViewMember(self, api)
	if core == nil || !member.current() {
		return nil
	}
	view := newFileEditorViewController(self.ctx)
	if !view.bindPage(&SidecarFiles{owner: self}, member, self.pageFiles.ofView()) {
		view.Close()
		return nil
	}
	return view
}

// The state now, without the text where the page has it since version.
func (self *FileEditorViewController) GetSnapshotSince(version int64) *fileEditorPageSnapshot {
	return self.pageSnapshotSince(version)
}

// What the page did with the copy of file: share or download, "" for a closed sheet, or failed.
func (self *FileEditorViewController) Copied(file string, kind string) {
	self.pageCopied(file, kind)
}

// GetPageRows for the page, as JSON.
func (self *FileEditorViewController) ReadPageRows(from int, count int) string {
	return filePageJson(self.GetPageRows(from, count))
}

// GetGridRows for the page, as JSON.
func (self *FileEditorViewController) ReadGridRows(from int, count int, fromColumn int, columnCount int) string {
	return filePageJson(self.GetGridRows(from, count, fromColumn, columnCount))
}

// GetPicture as a file for the page to take, once. "" for none.
func (self *FileEditorViewController) TakePicture(key string) string {
	return self.pageFileOf(self.GetPicture(key))
}

// GetFile as a file for the page to take, once. "" for none.
func (self *FileEditorViewController) TakeFile() string {
	return self.pageFileOf(self.GetFile())
}

// PutPicture with a file of the page, "" where the browser can't open the picture.
func (self *FileEditorViewController) PutPagePicture(file string) {
	if file == "" {
		self.PutPicture(nil)
		return
	}
	self.usePageFile(file, self.PutPicture)
}

// PutWords with a file of the page, "" where it couldn't paint them.
func (self *FileEditorViewController) PutPageWords(file string) {
	if file == "" {
		self.PutWords(nil)
		return
	}
	self.usePageFile(file, self.PutWords)
}

// BringBack with the changed file that the person picked in the page.
func (self *FileEditorViewController) BringBackPageFile(file string) {
	self.bringBackPageFile(file)
}
