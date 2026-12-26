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
// Close, or with the Sidecar. With nobody enrolled it has ended already, and says so.
func (self *Sidecar) OpenFileEditorViewController(api *Api) *FileEditorViewController {
	core, _ := self.backends()
	member := newSidecarViewMember(self, api)
	view := newFileEditorViewController(self.ctx)
	if core == nil || !member.current() || !view.bindPage(&SidecarFiles{owner: self}, member, self.pageFiles.ofView()) {
		view.revoke()
	}
	return view
}

// The state now, without the text where the page has it since version.
func (self *FileEditorViewController) GetSnapshotSince(version int64) *fileEditorPageSnapshot {
	return self.pageSnapshotSince(version)
}

// What the page did with the copy of file: share or download, "" for neither.
func (self *FileEditorViewController) Copied(file string, kind string) {
	self.pageCopied(file, kind)
}
