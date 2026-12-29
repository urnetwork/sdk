//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_file.go -- the files a message came with (DESIGN-UI.md B12). A
// stranger chose their names, their types and their bytes.
//
//   - A file is listed under a name that is safe to save, with its size and its
//     format in a few letters. Where its first bytes are another kind of file than
//     its name says, Format is what it is and NameFormat what its name says: the
//     page shows both.
//   - Nothing opens by itself. ReadFile writes one file, once the person asked to
//     save or to open it, into a folder that only this app reads, and gives its
//     path: the app hands it to the system's own dialog, and calls DropFile once it
//     is saved.
//   - CanOpen is false for a file that can run code, and for one that is not what
//     its name says: such a file is saved and no more.
//   - A file is marked as one from outside, so macOS and Windows warn before it
//     runs. The app has the system copy it to where the person chose, and calls
//     MarkSavedSidecarMailFile on that copy. Where a disk holds no such marks the
//     file is kept, and the person is told once.
//   - What was written goes when the message is erased or another is shown, when
//     another file is read, and when the screen closes or its member changes. A
//     screen that is hidden keeps it, since the system's dialogs hide it. An app
//     calls RemoveSidecarMailFiles as it starts, for what a crash left.
//   - ur.io's page has no folder: SaveFile gives it the file in the memory of its
//     Worker, which it takes once and has the browser save. It opens none.

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Why a file could not be read (SidecarMailFileCopy.ErrorId). Keep these untyped
// so gomobile exports them on every app platform.
const (
	// it could not be read or written now
	SidecarMailFileCopyFailed = "file_failed"
	// the device that receives the mail is away, and this one does not have the file
	SidecarMailFileCopyOffline = "file_offline"
	// the message was erased
	SidecarMailFileCopyGone = "file_gone"
)

// The start of the name of every folder a file is written in.
const sidecarMailFileFolderPrefix = "mail-file-"

// A file of a message as it was written for the person. Never logged.
type SidecarMailFileCopy struct {
	Number int `json:"number"`
	// the name to save it under
	Name string `json:"name"`
	// where it is, until DropFile; in a browser the name that file_take takes it by, once
	Path string `json:"path"`
	// This disk could not mark it as a file from outside, so the system does not warn
	// before it runs: the app says so once, as the person opens it
	Unmarked bool `json:"unmarked"`
	// a SidecarMailFileCopy* value, "" for a file
	ErrorId string `json:"error_id"`
	// the name of the device that is away, with SidecarMailFileCopyOffline; "" where
	// it is not known
	Receiver string `json:"receiver"`
}

type SidecarMailFileCallback connect.ApiCallback[*SidecarMailFileCopy]

// Removes what a mail screen wrote into directory and did not remove, as an app
// starts and shows no message yet.
func RemoveSidecarMailFiles(directory string) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), sidecarMailFileFolderPrefix) {
			os.RemoveAll(filepath.Join(directory, entry.Name()))
		}
	}
}

// Marks the copy of a message's file that the system made at path, where the person
// saved it, as one from outside. false where that disk holds no such marks: the
// file stays, and the app tells the person once that they are not warned before it
// runs. A system without such marks is always true.
func MarkSavedSidecarMailFile(path string) bool {
	return sidecar.MarkFileFromInternet(path) == nil
}

// What reads a message's files, for a source that can. The call ends when its ctx
// does.
type sidecarMailFileSource interface {
	// writes the file's bytes to out. A *sidecarReadError, offline where the device
	// that receives the mail is away, or errSidecarMailFileGone
	readSentFile(ctx context.Context, id string, number int, out io.Writer) error
}

var errSidecarMailFileGone = errors.New("the message is gone")

// The formats a person knows by other letters than their media type's, or by none.
var sidecarMailFormats = map[string]string{
	"application/vnd.microsoft.portable-executable": "EXE",
	"application/x-executable":                      "ELF",
	"text/x-shellscript":                            "SH",
	"application/vnd.android.dex":                   "DEX",
	"application/x-ms-shortcut":                     "LNK",
	"application/vnd.debian.binary-package":         "DEB",
	"application/x-rpm":                             "RPM",
	"application/x-xar":                             "PKG",
	"application/x-mach-binary":                     "MACH-O",
	"application/java-archive":                      "JAR",
	"application/vnd.ms-office.macro":               "VBA",
	"application/x-ole-storage":                     "OFFICE",
	"application/vnd.openxmlformats-officedocument": "OFFICE",
	"application/epub+zip":                          "EPUB",
	"application/x-gzip":                            "GZIP",
	"application/x-rar-compressed":                  "RAR",
	"application/x-7z-compressed":                   "7Z",
	"application/ogg":                               "OGG",
	"text/plain":                                    "TXT",
	"text/calendar":                                 "ICS",
	"message/rfc822":                                "EML",
	"image/svg+xml":                                 "SVG",
	"image/x-icon":                                  "ICO",
	"audio/mpeg":                                    "MP3",
	"audio/wave":                                    "WAV",
}

// The longest a format's letters are.
const sidecarMailFormatMaxLength = 6

// The format of a media type in a few letters, "" for one that has none.
func sidecarMailFormatOf(contentType string) string {
	contentType, _, _ = strings.Cut(strings.ToLower(contentType), ";")
	contentType = strings.TrimSpace(contentType)
	if format := sidecarMailFormats[contentType]; format != "" {
		return format
	}
	if strings.HasPrefix(contentType, "application/vnd.oasis.opendocument") {
		return "ODF"
	}
	_, format, _ := strings.Cut(contentType, "/")
	return sidecarMailFormatLetters(format)
}

// The format a name's ending says, "" for none.
func sidecarMailNameFormatOf(name string) string {
	return sidecarMailFormatLetters(strings.TrimPrefix(filepath.Ext(name), "."))
}

// format in capitals, where it is a few letters and figures; "" for any other.
func sidecarMailFormatLetters(format string) string {
	format = strings.ToUpper(format)
	letters := 0
	for _, character := range format {
		switch {
		case 'A' <= character && character <= 'Z':
			letters += 1
		case character < '0' || '9' < character:
			return ""
		}
	}
	if letters == 0 || sidecarMailFormatMaxLength < len(format) {
		return ""
	}
	return format
}

// A file as the core judged it.
func sidecarMailFileOf(file *sidecar.MailSentFile) *SidecarMailFile {
	shown := &SidecarMailFile{
		Number: file.Number, Name: file.Name, Type: file.Type, ByteCount: file.ByteCount,
		Disagrees: file.Disagrees, Runs: file.Runs,
		CanSave: true, CanOpen: !file.Runs && !file.Disagrees,
	}
	switch {
	case file.Disagrees:
		shown.Format, shown.NameFormat = sidecarMailFormatOf(file.Content), sidecarMailNameFormatOf(file.Name)
		shown.Kind = sidecarMailFileKindOf(file.Content)
	default:
		shown.Format = sidecarMailNameFormatOf(file.Name)
		for _, contentType := range []string{file.Content, file.Type} {
			if shown.Format == "" {
				shown.Format = sidecarMailFormatOf(contentType)
			}
			if shown.Kind == "" || shown.Kind == SidecarMailFileOther {
				shown.Kind = sidecarMailFileKindOf(contentType)
			}
		}
	}
	return shown
}

// The one file a screen wrote for the person, removed as another takes its place
// or it is dropped. Safe for concurrent use.
type sidecarMailFileSlot struct {
	stateLock sync.Mutex
	drop      context.CancelFunc
}

// Drops the file, and takes what drops the next; nil for none.
func (self *sidecarMailFileSlot) set(drop context.CancelFunc) {
	before := func() context.CancelFunc {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		before := self.drop
		self.drop = drop
		return before
	}()
	if before != nil {
		before()
	}
}

// Writes a file under its name into a folder of its own in directory, which goes
// when ctx ends.
func sidecarMailFileWrite(ctx context.Context, directory string, name string, write func(out io.Writer) error) (path string, err error) {
	if directory == "" || name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return "", os.ErrInvalid
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	folder, err := os.MkdirTemp(directory, sidecarMailFileFolderPrefix)
	if err != nil {
		return "", err
	}
	remove := func() { os.RemoveAll(folder) }
	defer func() {
		if err != nil {
			remove()
		}
	}()
	path = filepath.Join(folder, name)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	err = write(file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return "", err
	}
	context.AfterFunc(ctx, remove)
	return path, nil
}

// Writes one of the shown message's files into directory, a folder only this app
// reads, for the person who asked to save or to open it: by the message's id and
// the file's Number. callback hears once, on a Go thread: the file, or an ErrorId.
// The file read before it is gone. A large file from another device takes
// minutes, and the screen may be hidden meanwhile.
func (self *SidecarMailMessageViewController) ReadFile(id string, number int, directory string, callback SidecarMailFileCallback) {
	self.readFile(id, number, func(ctx context.Context, name string, write func(out io.Writer) error) (*SidecarMailFileCopy, error) {
		path, err := sidecarMailFileWrite(ctx, directory, name, write)
		if err != nil {
			return nil, err
		}
		// as the system marks what a browser fetched, before anyone else hears of it
		return &SidecarMailFileCopy{Path: path, Unmarked: self.settings.MarkFile(path) != nil}, nil
	}, func(file *SidecarMailFileCopy) {
		callback.Result(file, nil)
	})
}

// ReadFile for ur.io's page, which has no folder: into one of files, and the snapshot
// says what came of it (SavedFile). The browser marks what it saves as one from
// outside by itself.
func (self *SidecarMailMessageViewController) savePageFile(id string, number int, files *sidecarPageFiles) {
	asked := &SidecarMailFileCopy{Number: number}
	self.do(func() {
		self.change(func(state *sidecarMailMessageState) {
			if state.id == id {
				state.savedFile = asked
			}
		})
	})
	self.readFile(id, number, func(ctx context.Context, name string, write func(out io.Writer) error) (*SidecarMailFileCopy, error) {
		view := files.ofView()
		path, err := view.write(write)
		if err != nil {
			view.close()
			return nil, err
		}
		context.AfterFunc(ctx, view.close)
		return &SidecarMailFileCopy{Path: path}, nil
	}, func(file *SidecarMailFileCopy) {
		self.do(func() {
			self.change(func(state *sidecarMailMessageState) {
				// another may be asked for by now
				if state.savedFile == asked {
					state.savedFile = file
				}
			})
		})
	})
}

type sidecarMailPagePicture chan *SidecarMailPictureCopy

func (self sidecarMailPagePicture) Result(picture *SidecarMailPictureCopy, err error) {
	self <- picture
}

// ReadPicture for ur.io's page, which waits for it: into one of files, whose name it answers, "" for none. The file goes
// with the screen where nobody takes it.
func (self *SidecarMailMessageViewController) takePagePicture(id string, number int, files *sidecarPageFiles) string {
	read := make(sidecarMailPagePicture, 1)
	self.ReadPicture(id, number, read)
	// it answers in every case, once the screen closed too
	picture := <-read
	if picture == nil || picture.ErrorId != "" || len(picture.Data) == 0 {
		return ""
	}
	view := files.ofView()
	name, err := view.hold(picture.Data)
	if err != nil {
		view.close()
		return ""
	}
	context.AfterFunc(self.ctx, view.close)
	return name
}

// Has write take the file's bytes from the mail and put them where the app reads
// them, until ctx ends. answer hears once, on a Go thread.
func (self *SidecarMailMessageViewController) readFile(
	id string,
	number int,
	write func(ctx context.Context, name string, write func(out io.Writer) error) (*SidecarMailFileCopy, error),
	answer func(file *SidecarMailFileCopy),
) {
	failed := func(errorId string) {
		go answer(&SidecarMailFileCopy{Number: number, ErrorId: errorId})
	}
	self.doOrClosed(func() {
		self.file.set(nil)
		state := self.current()
		source, ok := self.source.(sidecarMailFileSource)
		file := state.message.file(number)
		if !ok || state.id != id || file == nil || !self.checkMember() {
			failed(SidecarMailFileCopyFailed)
			return
		}
		name, receiver := file.Name, ""
		if state.book != nil && state.book.place != nil {
			receiver = sidecarMailLine(state.book.place.receiver)
		}
		ctx, drop := context.WithCancel(self.ctx)
		self.file.set(drop)
		go func() {
			written, err := sidecarViewCall(ctx, func(ctx context.Context) (*SidecarMailFileCopy, error) {
				written, err := write(ctx, name, func(out io.Writer) error {
					return source.readSentFile(ctx, id, number, out)
				})
				if err != nil {
					return nil, err
				}
				written.Number, written.Name = number, name
				return written, nil
			})
			var readError *sidecarReadError
			switch {
			case err == nil && ctx.Err() == nil:
				answer(written)
				return
			case errors.Is(err, errSidecarMailFileGone):
				failed(SidecarMailFileCopyGone)
			case errors.As(err, &readError) && readError.offline:
				go answer(&SidecarMailFileCopy{Number: number, ErrorId: SidecarMailFileCopyOffline, Receiver: receiver})
			default:
				failed(SidecarMailFileCopyFailed)
			}
			drop()
		}()
	}, func() {
		failed(SidecarMailFileCopyFailed)
	})
}

// Queues action as do does, and calls closed in its place where the screen closes
// before it runs: a callback hears once, whatever happens.
func (self *SidecarMailMessageViewController) doOrClosed(action func(), closed func()) {
	stop := context.AfterFunc(self.ctx, closed)
	self.do(func() {
		if stop() {
			action()
		}
	})
}

// Removes the file ReadFile wrote, once it is saved where the person chose, and
// ends the reading of one under way.
func (self *SidecarMailMessageViewController) DropFile() {
	self.file.set(nil)
}

// The message's file that can be read, by its number; nil for none.
func (self *sidecarDeskMessage) file(number int) *SidecarMailFile {
	if self == nil {
		return nil
	}
	for _, file := range self.files {
		if file.CanSave && file.Number == number {
			return file
		}
	}
	return nil
}
