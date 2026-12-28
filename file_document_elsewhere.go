//go:build !ios_extension && (!js || sidecar_page)

package sdk

// file_document_elsewhere.go -- a copy of the open file in another app, and the way back. The copy is one that leaves
// Sidecar like an exported one: of the saved version, and in the record. What comes back is a change that isn't saved.

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"github.com/urnetwork/sidecar/filedoc"
)

// The core takes no larger file that isn't text (sidecar.fileDocumentByteCount).
const fileElsewhereByteCount = 16 * 1024 * 1024

// What the folders of copies begin with, so that nothing else in the app's folder is ever removed.
const fileElsewherePrefix = "ur-copy-"

// One copy that another app has.
type fileViewCopy struct {
	// the open file's path, and the version that the copy is of
	of      string
	version string
	// "" on a page, which downloads it
	directory string
	path      string
	// what was handed out, or came back last
	sum [sha256.Size]byte
	// a text came back, and isn't saved
	isBack bool
}

// Files that can be handed to another app. folder is the one that the app gave, "" for none.
type fileViewElsewhere interface {
	hasElsewhere(folder string) bool
	openElsewhere(id string, folder string) (*fileViewCopy, error)
}

// The folders of copies that this process has open, which no other view removes.
var fileElsewhereOpen = struct {
	stateLock   sync.Mutex
	directories map[string]bool
}{directories: map[string]bool{}}

// The private folder that copies for other apps are made in. It must be one that such apps can be given files from.
// Copies that an earlier run left there are removed.
func (self *FileEditorViewController) SetElsewhereFolder(path string) {
	self.stateLock.Lock()
	self.elsewhereFolder = path
	self.publish()
	self.stateLock.Unlock()
	entries, err := os.ReadDir(path)
	if path == "" || err != nil {
		return
	}
	fileElsewhereOpen.stateLock.Lock()
	defer fileElsewhereOpen.stateLock.Unlock()
	for _, entry := range entries {
		directory := filepath.Join(path, entry.Name())
		if entry.IsDir() && strings.HasPrefix(entry.Name(), fileElsewherePrefix) && !fileElsewhereOpen.directories[directory] {
			_ = os.RemoveAll(directory)
		}
	}
}

// Writes the copy into a folder of its own, so that it can have the file's name.
func writeFileElsewhere(folder string, name string, content []byte) (*fileViewCopy, error) {
	directory, err := os.MkdirTemp(folder, fileElsewherePrefix)
	if err != nil {
		return nil, err
	}
	held := &fileViewCopy{directory: directory, path: filepath.Join(directory, fileElsewhereName(name)), sum: sha256.Sum256(content)}
	func() {
		fileElsewhereOpen.stateLock.Lock()
		defer fileElsewhereOpen.stateLock.Unlock()
		fileElsewhereOpen.directories[directory] = true
	}()
	if err := os.WriteFile(held.path, content, 0o600); err != nil {
		held.remove()
		return nil, err
	}
	return held, nil
}

func (self *fileViewCopy) remove() {
	if self.directory == "" {
		return
	}
	_ = os.RemoveAll(self.directory)
	fileElsewhereOpen.stateLock.Lock()
	defer fileElsewhereOpen.stateLock.Unlock()
	delete(fileElsewhereOpen.directories, self.directory)
}

// Files that a system runs, installs, mounts or takes orders from when it is asked to open them. An agent or somebody else
// may have written the file, so none is handed to the system: a person who wants it there exports it.
var fileElsewhereRuns = func() map[string]bool {
	runs := map[string]bool{}
	for _, extension := range strings.Fields(`
		ade adp app appinstaller application appref-ms appx appxbundle bat chm cmd com cpl diagcab dll exe gadget hta img inf
		ins iso isp jar jnlp job js jse library-ms lnk mde msc msh msh1 msh2 msi msix msixbundle msp mst ocx pif ps1 ps1xml ps2
		psc1 psd1 psm1 py pyc pyw pyz rb reg rgs scf scr sct search-ms searchconnector-ms settingcontent-ms shb shs sys theme
		url vb vbe vbs vhd vhdx vxd website ws wsc wsf wsh xbap xll
		action command dmg fileloc inetloc kext mobileconfig mpkg osx pkg prefpane scpt scptd terminal tool webloc workflow
		appimage bash bin csh deb desktop fish flatpak flatpakref ksh out php pl rpm run service sh snap tcsh zsh
		aab apk apkm apks ipa xapk`) {
		runs[extension] = true
	}
	return runs
}()

func isFileElsewhereRun(name string) bool {
	return fileElsewhereRuns[strings.ToLower(strings.TrimPrefix(path.Ext(fileElsewhereName(name)), "."))]
}

// A file's name as every system takes one: no folder, no letter that a system keeps for itself, no end that a system drops,
// not too long.
func fileElsewhereName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(name, " .")
	extension := path.Ext(name)
	stem := strings.TrimRight(strings.TrimSuffix(name, extension), " .")
	first, _, _ := strings.Cut(strings.ToLower(stem), ".")
	for _, taken := range []string{"con", "prn", "aux", "nul", "com", "lpt"} {
		if lower := strings.TrimRight(first, " "); lower == taken || len(taken) == 3 && len(lower) == 4 && strings.HasPrefix(lower, taken) && (taken == "com" || taken == "lpt") {
			stem = "_" + stem
			break
		}
	}
	if stem == "" {
		stem = "file"
	}
	const most = 120
	for len(stem)+len(extension) > most && len(stem) > 1 {
		runes := []rune(stem)
		stem = string(runes[:len(runes)-1])
	}
	if len(extension) > most {
		extension = ""
	}
	return stem + extension
}

// With the lock held: whether the open file can be handed to another app now.
func (self *FileEditorViewController) canOpenElsewhere() bool {
	elsewhere, ok := self.source.(fileViewElsewhere)
	return ok && elsewhere.hasElsewhere(self.elsewhereFolder) && self.ready() && self.editor.stateNow().CanExport &&
		self.editor.document != nil && !isFileElsewhereRun(self.editor.document.name)
}

// Makes a copy of the saved file for another app, whose path ElsewherePath is then. The app hands it to the system.
func (self *FileEditorViewController) OpenElsewhere() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.document() == nil || !self.canOpenElsewhere() {
		return
	}
	id, version, of, folder := self.editor.Revision.SessionId, self.editor.Revision.Version, self.editor.Revision.Path, self.elsewhereFolder
	self.queueWork(fileViewWork{run: func(source fileViewAccess) func(*fileViewEditor) {
		held, err := source.(fileViewElsewhere).openElsewhere(id, folder)
		if err != nil {
			return fileViewFailed(FileEditorActExport, err)
		}
		held.of, held.version = of, version
		return func(editor *fileViewEditor) {
			self.dropElsewhere()
			self.elsewhere = held
		}
	}})
}

// With the lock held.
func (self *FileEditorViewController) dropElsewhere() {
	if self.elsewhere != nil {
		self.elsewhere.remove()
		self.elsewhere = nil
	}
}

// Takes what the other app saved into the copy, as a change that isn't saved. Nothing when it saved nothing.
func (self *FileEditorViewController) BringBack() {
	self.stateLock.Lock()
	held := self.elsewhere
	self.stateLock.Unlock()
	if held == nil || held.path == "" {
		return
	}
	content, err := readFileElsewhere(held.path)
	if err != nil && !errors.Is(err, errFileTooLarge) {
		// the other app is writing it, or put it away
		return
	}
	self.bringBack(held, content, err)
}

var errFileTooLarge = &filedoc.Refused{Id: filedoc.RefusedTooLarge}

func readFileElsewhere(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a file")
	}
	if info.Size() > fileElsewhereByteCount {
		return nil, errFileTooLarge
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// another app may put a link to something else there between the two
	if opened, err := file.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("not the same file")
	}
	content, err := io.ReadAll(io.LimitReader(file, fileElsewhereByteCount+1))
	if err == nil && len(content) > fileElsewhereByteCount {
		return nil, errFileTooLarge
	}
	return content, err
}

// Puts content in the place of the open file where it is another than the one that was handed out.
func (self *FileEditorViewController) bringBack(held *fileViewCopy, content []byte, refusal error) {
	sum := sha256.Sum256(content)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil || self.elsewhere != held || !self.ready() || !self.editor.isWritable() || refusal == nil && sum == held.sum {
		return
	}
	document.refusedId = ""
	first := !self.editor.Dirty
	if refusal == nil {
		refusal = self.editor.bring(held, content)
	}
	if refusal != nil {
		document.refuse(refusal)
	} else {
		held.sum = sum
	}
	self.publish()
	if first && self.editor.Dirty {
		self.checkpoint()
	}
}

func (self *fileViewEditor) bring(held *fileViewCopy, content []byte) error {
	document := self.document
	if len(content) > fileElsewhereByteCount {
		return errFileTooLarge
	}
	if document.isText() {
		text, ok := fileViewTextOf(content, self.buffer.text())
		if !ok {
			return errFileValue
		}
		if len(text) > self.Revision.EditByteCount {
			return errFileTooLarge
		}
		if text == self.buffer.text() {
			return nil
		}
		if !self.edit(text, self.Cursor) {
			return &filedoc.Refused{Id: filedoc.RefusedKept}
		}
		self.textRevision += 1
		held.isBack = true
		return nil
	}
	if filedoc.KindOf(document.name, content) != document.kind {
		return errFileValue
	}
	if file := document.now.file; file != nil {
		if document.now.outside == nil && file.IsChanged() && held.version == self.Revision.Version {
			// the person changed it here since, too
			if merged, ok := filedoc.Merge(document.name, document.base, file.Steps(), content, document.limits); ok {
				content = merged
			}
		}
		if _, err := filedoc.Open(document.name, content, document.limits); err != nil && filedoc.ReadOnlyId(err) == filedoc.ReadOnlyDamaged {
			// a file that is half written, or none that can be read again
			return errFileValue
		}
	}
	document.bring(content)
	self.changed()
	return nil
}

// With the lock held: the view of the open document, with where its copy is.
func (self *FileEditorViewController) documentView() *FileDocument {
	view := self.editor.documentView()
	if view == nil {
		return nil
	}
	document := self.editor.document
	view.CanOpenElsewhere = self.canOpenElsewhere()
	if held := self.elsewhere; held != nil {
		view.ElsewherePath = held.path
		if self.editor.isWritable() || self.editor.Conflict != nil {
			view.ElsewhereId = FileElsewhereOut
		}
		if held.isBack && document.isText() && self.editor.Dirty {
			view.ElsewhereId = FileElsewhereBack
		}
	}
	if document.now.outside != nil {
		view.ElsewhereId = FileElsewhereBack
	}
	return view
}
