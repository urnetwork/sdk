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
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"slices"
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
	// the page said that it downloads the copy, and the record has it: the page starts the download now, and says "started"
	Recorded bool `json:"recorded"`
}

// What the page gets that has the snapshot of version, 0 for none.
func (self *FileEditorViewController) pageSnapshotSince(version int64) *fileEditorPageSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || !self.started || self.ctx.Err() != nil {
		return &fileEditorPageSnapshot{Version: self.version, View: &FileEditorView{Version: self.version, Closed: true, Coverage: NewStringList(), TextRevision: self.editor.textRevision}}
	}
	snapshot := &fileEditorPageSnapshot{Version: self.version, View: self.viewNow()}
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

// The page did with the copy of file what kind says: share, and "" for neither. The record
// says of a copy what the page did, so nothing is assumed of it. With download the page says
// what it is about to do, since a browser tells nothing of a download: it starts one, and says
// started, once the copy is Recorded, and none whose copy went away instead.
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

// A share sheet the person closed is no failure, as in the apps (fileViewSidecar.Export).
func (self *fileViewPage) Export(id string, action string) (string, error) {
	reply, err := self.handOut(id, action, self.host)
	if errors.Is(err, errFilePickerClosed) {
		return "", nil
	}
	return reply, err
}

// The record has a download before the page starts it, and one that it didn't take doesn't start (DESIGN-COMPUTE §39.19).
func (self *fileViewPage) handOut(id string, action string, host SidecarFileHost) (string, error) {
	reply, err := self.exportWithHost(id, action, host)
	self.host.end(err == nil)
	return reply, err
}

// A browser has no folder that a page writes to.
func (self *fileViewPage) ExportTo(id string, path string) (string, error) {
	return "", sidecar.ErrFileExportCanceled
}

// The page in the place of a platform's picker: it is given each copy, and says what
// becomes of it. Safe for concurrent use.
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

// Waits until the page answered, or the view ended. A page that did neither with a copy to share had its sheet closed by the
// person, and one that couldn't download failed.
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
	kind, err := self.ask(&fileEditorPageCopy{File: file, Name: sidecarShownText(packet.Name), Share: share})
	if err != nil {
		return "", err
	}
	if kind == "" && share {
		return "", nil
	}
	if kind == "" {
		return "", sidecar.ErrFileExportCanceled
	}
	data, err := json.Marshal(&sidecar.FileDestination{Kind: kind})
	return string(data), err
}

// Shows copy until the page answered, or the view ended. A copy that the page is about to download stays, for end.
func (self *fileEditorPageHost) ask(copy *fileEditorPageCopy) (string, error) {
	answer := make(chan string, 1)
	self.show(copy, answer)
	select {
	case <-self.ctx.Done():
		self.show(nil, nil)
		return "", sidecar.ErrFileExportCanceled
	case kind := <-answer:
		if kind != "download" {
			self.show(nil, nil)
		}
		return kind, nil
	}
}

// The record has the copy that the page is about to download, or couldn't take it, and then the page has none to download.
func (self *fileEditorPageHost) end(isRecorded bool) {
	copy := self.current()
	if copy == nil {
		return
	}
	if !isRecorded {
		self.show(nil, nil)
		return
	}
	recorded := *copy
	recorded.Recorded = true
	// a view that ended has no page to start it
	_, _ = self.ask(&recorded)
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
	if self.copy == nil || self.copy.File != file {
		return
	}
	kinds := []string{"", "share", "download"}
	if self.copy.Recorded {
		kinds = []string{"started"}
	}
	if !slices.Contains(kinds, kind) {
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

// A page downloads the copy for another app, and the person picks the changed file for the way back.
func (self *fileViewPage) hasElsewhere(folder string) bool { return true }

func (self *fileViewPage) openElsewhere(id string, folder string) (*fileViewCopy, error) {
	held := &fileViewCopy{}
	if _, err := self.handOut(id, "open", &fileViewPageElsewhere{host: self.host, held: held}); err != nil {
		return nil, err
	}
	return held, nil
}

// The page's host, which remembers what it handed out.
type fileViewPageElsewhere struct {
	host *fileEditorPageHost
	held *fileViewCopy
}

func (self *fileViewPageElsewhere) Share(fileJson string) (string, error) {
	return "", sidecar.ErrFileExportCanceled
}

func (self *fileViewPageElsewhere) Export(fileJson string) (string, error) {
	var packet sidecar.FileExportData
	if err := json.Unmarshal([]byte(fileJson), &packet); err != nil {
		return "", err
	}
	self.held.sum = sha256.Sum256(packet.Content)
	return self.host.Export(fileJson)
}

// The page's files of this view, nil on any other host.
func (self *FileEditorViewController) pageFiles() *sidecarPageViewFiles {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if source, ok := self.source.(*fileViewPage); ok {
		return source.host.files
	}
	return nil
}

// Hands a file that the page picked or made to use, once.
func (self *FileEditorViewController) usePageFile(file string, use func(content []byte)) {
	files := self.pageFiles()
	if files == nil {
		return
	}
	content, release, err := files.content(file)
	if err != nil {
		return
	}
	defer release()
	use(content)
}

// Holds content as a file for the page to take, "" for none.
func (self *FileEditorViewController) pageFileOf(content []byte) string {
	files := self.pageFiles()
	if files == nil || len(content) == 0 {
		return ""
	}
	name, err := files.hold(content)
	if err != nil {
		return ""
	}
	return name
}

func (self *FileEditorViewController) bringBackPageFile(file string) {
	self.stateLock.Lock()
	held := self.elsewhere
	self.stateLock.Unlock()
	if held != nil {
		self.usePageFile(file, func(content []byte) { self.bringBack(held, content, nil) })
	}
}

// A list as the page reads one.
func filePageJson(list any) string {
	data, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(data)
}
