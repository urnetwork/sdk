//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_file_editor_page.go -- the file screen on ur.io (DESIGN-UI.md T43 to T46),
// whose controller runs in the page's Worker: what the page gets of it, and the copy
// that the page shares or downloads.
//
// It is apart from the page's opener (sidecar_file_editor_page_js.go), which no
// native test builds.

import (
	"context"
	"encoding/json"
	"io"
	"sync"

	"github.com/urnetwork/sidecar"
)

// The screen's state, with the text only where the page has another. The page holds it
// in memory alone.
type fileEditorPageSnapshot struct {
	Version int64           `json:"version"`
	View    *FileEditorView `json:"view"`
	// the text of View.TextRevision, left out where the page has it: KeepText
	Text     string `json:"text"`
	KeepText bool   `json:"keep_text"`
	// a copy that the page shares or downloads now, nil for none
	Copy *fileEditorPageCopy `json:"copy"`
}

// A copy of the saved file, which waits for the page to say what became of it.
type fileEditorPageCopy struct {
	// for the page to take, once
	File string `json:"file"`
	// untrusted
	Name  string `json:"name"`
	Share bool   `json:"share"`
}

// What the page gets that has the snapshot of version, 0 for none.
func (self *FileEditorViewController) pageSnapshotSince(version int64) *fileEditorPageSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.started || self.ctx.Err() != nil {
		return &fileEditorPageSnapshot{Version: self.version, View: &FileEditorView{Version: self.version, Closed: true, Coverage: NewStringList(), TextRevision: self.editor.textRevision}}
	}
	snapshot := &fileEditorPageSnapshot{Version: self.version, View: self.editor.view(self.version)}
	if 0 < version && self.textVersion <= version {
		snapshot.KeepText = true
	} else {
		snapshot.Text = self.editor.buffer.text()
	}
	if source, ok := self.source.(*fileViewPage); ok {
		snapshot.Copy = source.host.current()
	}
	return snapshot
}

// The page did with the copy of file what kind says: share or download, and "" for
// neither. The record says of a copy what the page did, so nothing is assumed of it.
func (self *FileEditorViewController) pageCopied(file string, kind string) {
	self.stateLock.Lock()
	source, ok := self.source.(*fileViewPage)
	self.stateLock.Unlock()
	if ok {
		source.host.copied(file, kind)
	}
}

// The page's files as the editor reads and saves them, for one member.
type fileViewPage struct {
	*SidecarFiles
	member sidecarViewMember
	host   *fileEditorPageHost
}

func (self *fileViewPage) valid() bool {
	return self.owner.ctx.Err() == nil && self.member.current()
}

func (self *fileViewPage) Export(id string, action string) (string, error) {
	return self.exportWithHost(id, action, self.host)
}

// A browser has no folder that a page writes to.
func (self *fileViewPage) ExportTo(id string, path string) (string, error) {
	return "", sidecar.ErrFileExportCanceled
}

// The page in the place of a platform's picker: it is given each copy, and says what
// became of it. Safe for concurrent use.
type fileEditorPageHost struct {
	// the view's
	ctx   context.Context
	files *sidecarPageViewFiles
	// the view has something else to show
	changed func()

	stateLock sync.Mutex
	copy      *fileEditorPageCopy
	// of copy, for one answer
	answer chan string
}

func newFileEditorPageHost(ctx context.Context, files *sidecarPageViewFiles, changed func()) *fileEditorPageHost {
	context.AfterFunc(ctx, files.close)
	return &fileEditorPageHost{ctx: ctx, files: files, changed: changed}
}

func (self *fileEditorPageHost) Share(fileJson string) (string, error) {
	return self.give(fileJson, true)
}

func (self *fileEditorPageHost) Export(fileJson string) (string, error) {
	return self.give(fileJson, false)
}

// Waits until the page answered, or the view ended.
func (self *fileEditorPageHost) give(fileJson string, share bool) (string, error) {
	var packet sidecar.FileExportData
	if err := json.Unmarshal([]byte(fileJson), &packet); err != nil {
		return "", err
	}
	file, err := self.files.write(func(output io.Writer) error {
		_, err := output.Write(packet.Content)
		return err
	})
	if err != nil {
		return "", err
	}
	answer := make(chan string, 1)
	self.show(&fileEditorPageCopy{File: file, Name: sidecarShownText(packet.Name), Share: share}, answer)
	defer self.show(nil, nil)
	select {
	case <-self.ctx.Done():
		return "", sidecar.ErrFileExportCanceled
	case kind := <-answer:
		if kind == "" {
			return "", sidecar.ErrFileExportCanceled
		}
		data, err := json.Marshal(&sidecar.FileDestination{Kind: kind})
		return string(data), err
	}
}

func (self *fileEditorPageHost) show(copy *fileEditorPageCopy, answer chan string) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.copy, self.answer = copy, answer
	}()
	self.changed()
}

func (self *fileEditorPageHost) current() *fileEditorPageCopy {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.copy
}

func (self *fileEditorPageHost) copied(file string, kind string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.copy == nil || self.copy.File != file || kind != "" && kind != "share" && kind != "download" {
		return
	}
	select {
	case self.answer <- kind:
	default:
		// it was answered
	}
}

// Has the view read and save through files, as member.
func (self *FileEditorViewController) bindPage(files *SidecarFiles, member sidecarViewMember, written *sidecarPageViewFiles) bool {
	return self.bind(&fileViewPage{SidecarFiles: files, member: member, host: newFileEditorPageHost(self.ctx, written, func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.publish()
	})})
}
