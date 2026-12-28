//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_attach.go -- the files a person attaches to the message they write
// (DESIGN-UI.md B12).
//
//   - The app has the person choose a file with the system's own dialog, and names
//     it here by a path that it can read until the snapshot's row is no longer
//     Reading. It is copied beside the draft, sealed, so what goes out is what was
//     chosen, and it goes with the draft: sent, discarded or taken off. A system
//     that gives no path has the app make a copy, which AttachCopy removes. A copy
//     that takes the app a while, of a file in a cloud, is named before it is made
//     (ExpectCopy), so the message knows of it from the start. So does ur.io's page,
//     whose copy is the picked file on its way to the Worker (sidecar_page_files.go).
//   - How much one message takes is on the screen before a file is chosen
//     (FilesMaxByteCount, FileMaxCount). A file past it is not attached, and the
//     snapshot says which one. What a recipient's mail server takes is the check's
//     to say, as for any message (Lines).
//   - Send waits until every file is copied. One that is not when the screen or the
//     app closes is Missing when the message is opened again: the person takes it
//     off or attaches it once more, and until then nothing sends the message.
//   - A device that is paired with the one that has the mail keeps them as that one
//     does, and brings them to it when the message is sent.
//   - The files of a message sent on are attached as the person's own are
//     (sidecar_mail_forward_files.go).
//
// Nothing here is logged.

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"

	"github.com/urnetwork/sidecar"
)

// Why the last file was not attached (SidecarMailComposeSnapshot.AttachErrorId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// with the others it is more than FilesMaxByteCount
	SidecarMailAttachTooLarge = "files_too_large"
	// a message takes FileMaxCount files
	SidecarMailAttachTooMany = "files_too_many"
	// it could not be read, or kept
	SidecarMailAttachFailed = "file_failed"
)

// A file of the message is not on this device as it was attached: nothing was sent (SidecarMailComposeSnapshot.ErrorId).
const SidecarMailErrorFiles = "MAIL_FILES"

// A file that goes with the message. Never logged.
type SidecarMailAttachedFile struct {
	// what RemoveFile takes
	Id string `json:"id"`
	// the name it goes out under
	Name string `json:"name"`
	// a SidecarMailFile* value
	Kind string `json:"kind"`
	// its format in a few letters, "PDF", "" where it has none to show
	Format    string `json:"format"`
	ByteCount int64  `json:"byte_count"`
	// it is still being copied: only Id and Name are known
	Reading bool `json:"reading"`
	// It is not attached: the message was closed while it was being copied, or one of
	// the message sent on could not be copied. Only Id and Name are known, and the
	// message does not go until it is taken off (RemoveFile), a file of its name is
	// attached, or CopyFilesAgain brought it
	Missing bool `json:"missing"`
}

type SidecarMailAttachedFileList struct {
	exportedList[*SidecarMailAttachedFile]
}

func NewSidecarMailAttachedFileList() *SidecarMailAttachedFileList {
	return &SidecarMailAttachedFileList{
		exportedList: *newExportedList[*SidecarMailAttachedFile](),
	}
}

// Where a message's files are kept until it goes, for a source that can send
// them. Each call ends when its ctx does.
type sidecarMailAttachSource interface {
	// Copies the file at path to the draft of key. errSidecarMailFilesTooLarge
	// where the draft takes no more.
	attachFile(ctx context.Context, key string, name string, path string) (*sidecar.MailDraftFile, error)
	detachFile(ctx context.Context, key string, id sidecar.Id) error
}

var errSidecarMailFilesTooLarge = errors.New("the files are more than one message takes")

// The Id of a file that is Missing. It says the name too, so a second tap on a row
// that went does not take the next one off.
func sidecarMailMissingId(at int, name string) string {
	return "missing:" + strconv.Itoa(at) + ":" + name
}

// A file on its way into the draft. removed and expected are of the view's goroutine.
type sidecarMailAttaching struct {
	id string
	// as the row shows it, and as the app gave it
	name    string
	given   string
	ctx     context.Context
	cancel  context.CancelFunc
	removed bool
	// the app is still copying it (ExpectCopy)
	expected bool
	// it is one of the message sent on, and no word of the person's
	ofMessage bool
}

func sidecarMailFilesEqual(a []*sidecar.MailDraftFile, b []*sidecar.MailDraftFile) bool {
	return slices.EqualFunc(a, b, func(a *sidecar.MailDraftFile, b *sidecar.MailDraftFile) bool { return a.Id == b.Id })
}

// Attaches a file: the name the person knows it by, and where the app can read it.
// It is a row of Files at once. A snapshot that says CanAttach is false takes none.
func (self *SidecarMailComposeViewController) AttachFile(name string, path string) {
	self.attach(name, path, func() {})
}

// As AttachFile, for a copy at path that the app made for this alone. It is removed
// once it is attached, or was not. An app copies no more than one byte past
// FilesMaxByteCount of a file that is longer: that one is refused as it is.
func (self *SidecarMailComposeViewController) AttachCopy(name string, path string) {
	remove := func() { self.removeCopy(path) }
	// also where the screen is closed already
	context.AfterFunc(self.ctx, remove)
	self.attach(name, path, remove)
}

// Names a file that the app is about to copy, before it copies it: a row of Files at
// once, Reading, and Missing where the message closes before the copy is there.
// Answers the row's Id, which AttachExpected takes, and RemoveFile. The app stops
// copying where the row goes. A snapshot that says CanAttach is false takes none.
func (self *SidecarMailComposeViewController) ExpectCopy(name string) string {
	id := self.nextAttachId()
	self.act(func() {
		if attaching := self.expect(id, name); attaching != nil {
			attaching.expected = true
			self.keepNow()
		}
	})
	return id
}

// Attaches the copy at path for the row of ExpectCopy, as AttachCopy does; "" where
// the app could not make it. The copy is removed also where the row is gone.
func (self *SidecarMailComposeViewController) AttachExpected(id string, path string) {
	if source, ok := self.source.(sidecarPageCopySource); ok {
		source.claimCopy(path)
	}
	remove := func() {
		if path != "" {
			self.removeCopy(path)
		}
	}
	// also where the screen is closed already
	context.AfterFunc(self.ctx, remove)
	self.act(func() {
		at := slices.IndexFunc(self.attaching, func(attaching *sidecarMailAttaching) bool { return attaching.id == id && attaching.expected })
		if at < 0 {
			remove()
			return
		}
		attaching := self.attaching[at]
		attaching.expected = false
		if path == "" {
			self.attached(attaching, nil, errSidecarMailCopyFailed)
			return
		}
		self.readAttaching(attaching, path, remove)
	})
}

// For a source whose copies are not on a disk: ur.io's page hands over what the person
// picked by a name that file_put answered. One that something opened already is not
// its to remove.
type sidecarPageCopySource interface {
	// path is asked for from here on, and no other pick takes its room
	claimCopy(path string)
	removeCopy(path string)
}

func (self *SidecarMailComposeViewController) removeCopy(path string) {
	if source, ok := self.source.(sidecarPageCopySource); ok {
		source.removeCopy(path)
		return
	}
	os.Remove(path)
}

var errSidecarMailCopyFailed = errors.New("the app could not copy the file")

func (self *SidecarMailComposeViewController) nextAttachId() string {
	return "reading:" + strconv.FormatInt(self.attachCount.Add(1), 10)
}

// done is called at least once, when path is not read any more.
func (self *SidecarMailComposeViewController) attach(name string, path string, done func()) {
	id := self.nextAttachId()
	self.act(func() {
		attaching := self.expect(id, name)
		if attaching == nil {
			done()
			return
		}
		self.readAttaching(attaching, path, done)
		// from now on, for an app that ends before the file is there
		self.keepNow()
	})
}

// The row of a file that is to be attached; nil where the message takes none, and the
// snapshot says why.
func (self *SidecarMailComposeViewController) expect(id string, name string) *sidecarMailAttaching {
	if !self.canAttach() {
		return nil
	}
	self.attachErrorId, self.attachErrorName = "", ""
	line := sidecarMailLine(name)
	// the one that was missing, once more
	self.dropMissing(slices.Index(self.form.missing, line))
	if self.settings.Limits.FileMaxCount <= len(self.form.files)+len(self.attaching)+len(self.form.missing) {
		self.attachErrorId, self.attachErrorName = SidecarMailAttachTooMany, line
		return nil
	}
	ctx, cancel := context.WithCancel(self.ctx)
	attaching := &sidecarMailAttaching{id: id, name: line, given: name, ctx: ctx, cancel: cancel}
	self.attaching = append(self.attaching, attaching)
	return attaching
}

// Copies the file at path into the draft. done as attach's.
func (self *SidecarMailComposeViewController) readAttaching(attaching *sidecarMailAttaching, path string, done func()) {
	source, ok := self.source.(sidecarMailAttachSource)
	if !ok {
		done()
		return
	}
	// attached, refused, taken off, or the screen closed
	context.AfterFunc(attaching.ctx, done)
	key := self.key
	self.copyAttaching(attaching, func(ctx context.Context) (*sidecar.MailDraftFile, error) {
		return source.attachFile(ctx, key, attaching.given, path)
	}, done)
}

// Runs attach for the file's row, after those before it. done as attach's.
func (self *SidecarMailComposeViewController) copyAttaching(
	attaching *sidecarMailAttaching, attach func(ctx context.Context) (*sidecar.MailDraftFile, error), done func(),
) {
	self.outbox.holdFiles(self.key)
	sidecarViewSend(self.sidecarView, &self.attaches, func(ctx context.Context) (*sidecar.MailDraftFile, error) {
		ctx, cancel := context.WithTimeout(ctx, self.settings.AttachTimeout)
		// a system removes no file that is still open
		defer done()
		defer cancel()
		defer context.AfterFunc(attaching.ctx, cancel)()
		if err := attaching.ctx.Err(); err != nil {
			return nil, err
		}
		return attach(ctx)
	}, func(file *sidecar.MailDraftFile, err error) {
		self.attached(attaching, file, err)
		self.workOut()
	})
}

// Takes the name at of Missing off, less than 0 for none.
func (self *SidecarMailComposeViewController) dropMissing(at int) {
	if at < 0 || len(self.form.missing) <= at {
		return
	}
	self.edit(func(form *sidecarMailForm) {
		form.missing = slices.Delete(slices.Clone(form.missing), at, at+1)
	})
}

func (self *SidecarMailComposeViewController) attached(attaching *sidecarMailAttaching, file *sidecar.MailDraftFile, err error) {
	attaching.cancel()
	self.attaching = slices.DeleteFunc(self.attaching, func(held *sidecarMailAttaching) bool { return held == attaching })
	switch {
	case attaching.removed || self.form == nil || self.discarded:
		if err == nil {
			self.outbox.detachFile(self.key, file.Id)
		}
	case errors.Is(err, errSidecarViewLeft):
		// the draft has its name
	case err != nil && !self.showing && !attaching.ofMessage:
		// nobody was there to read why: it is missing when the message opens again
		self.edit(func(form *sidecarMailForm) {
			form.missing = append(slices.Clone(form.missing), attaching.name)
		})
		self.keepNow()
	case err != nil:
		if attaching.ofMessage {
			// it does not stay behind without the person's word
			self.missMessageFile(attaching.name)
		}
		self.attachErrorId, self.attachErrorName = SidecarMailAttachFailed, attaching.name
		if errors.Is(err, errSidecarMailFilesTooLarge) {
			self.attachErrorId = SidecarMailAttachTooLarge
		}
		self.keepNow()
	default:
		add := func(form *sidecarMailForm) {
			form.files = append(slices.Clone(form.files), file)
		}
		if attaching.ofMessage {
			self.beginWith(add)
		}
		self.edit(add)
		self.keepNow()
	}
}

// Takes a file off the message, by its Id in Files; one still being copied too.
func (self *SidecarMailComposeViewController) RemoveFile(id string) {
	self.act(func() {
		if self.form == nil || self.locked() {
			return
		}
		self.attachErrorId, self.attachErrorName = "", ""
		for _, attaching := range self.attaching {
			if attaching.id == id {
				attaching.removed = true
				attaching.cancel()
				self.attaching = slices.DeleteFunc(slices.Clone(self.attaching), func(held *sidecarMailAttaching) bool { return held == attaching })
				self.keepNow()
				return
			}
		}
		for at, name := range self.form.missing {
			if sidecarMailMissingId(at, name) == id {
				self.dropMissing(at)
				self.keepNow()
				return
			}
		}
		at := slices.IndexFunc(self.form.files, func(file *sidecar.MailDraftFile) bool { return file.Id.String() == id })
		if at < 0 {
			return
		}
		file := self.form.files[at]
		self.edit(func(form *sidecarMailForm) {
			form.files = slices.Delete(slices.Clone(form.files), at, at+1)
		})
		// the draft first: it names no file that is gone
		self.keepNow()
		self.outbox.detachFile(self.key, file.Id)
	})
}

func (self *SidecarMailComposeViewController) canAttach() bool {
	_, ok := self.source.(sidecarMailAttachSource)
	return ok && self.form != nil && !self.locked()
}

func (self *SidecarMailComposeViewController) showFiles(snapshot *SidecarMailComposeSnapshot) {
	limits := self.settings.Limits
	for _, file := range self.form.files {
		format := sidecarMailNameFormatOf(file.Name)
		if format == "" {
			format = sidecarMailFormatOf(file.Type)
		}
		snapshot.Files.Add(&SidecarMailAttachedFile{
			Id: file.Id.String(), Name: file.Name, Kind: sidecarMailFileKindOf(file.Type), Format: format, ByteCount: file.ByteCount,
		})
		snapshot.FilesByteCount += file.ByteCount
	}
	for _, attaching := range self.attaching {
		snapshot.Files.Add(&SidecarMailAttachedFile{Id: attaching.id, Name: attaching.name, Kind: SidecarMailFileOther, Reading: true})
	}
	for at, name := range self.form.missing {
		snapshot.Files.Add(&SidecarMailAttachedFile{Id: sidecarMailMissingId(at, name), Name: name, Kind: SidecarMailFileOther, Missing: true})
	}
	snapshot.CanAttach = self.canAttach()
	snapshot.CanCopyFilesAgain = self.canCopyFilesAgain()
	snapshot.FileMaxCount = limits.FileMaxCount
	snapshot.FilesMaxByteCount = limits.FilesMaxByteCount
	snapshot.AttachErrorId, snapshot.AttachErrorName = self.attachErrorId, self.attachErrorName
}

// A draft of key has files, or will: letting it go lets go of them, also where the
// draft itself was never kept.
func (self *sidecarMailOutbox) holdFiles(key string) {
	self.do(func() {
		self.filed[key] = true
	})
}

// Removes a file that no draft names any more, after what was to be kept before it.
// Where that fails, the core removes it with the draft.
func (self *sidecarMailOutbox) detachFile(key string, id sidecar.Id) {
	self.do(func() {
		source, ok := self.source.(sidecarMailAttachSource)
		if !ok {
			return
		}
		sidecarViewSend(self.sidecarView, &self.keeps, func(ctx context.Context) (bool, error) {
			ctx, cancel := context.WithTimeout(ctx, self.settings.KeepTimeout)
			defer cancel()
			return true, source.detachFile(ctx, key, id)
		}, func(bool, error) {})
	})
}
