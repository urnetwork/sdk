//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A message with a lease, a program under a document's name, a script and a file
// with no more than a type.
func testMailFileMessage() *sidecar.MailSentMessage {
	return &sidecar.MailSentMessage{
		Files: []*sidecar.MailSentFile{
			{Number: 1, Name: "lease.pdf", Type: "application/pdf", ByteCount: 40, Content: "application/pdf"},
			{Number: 2, Name: "invoice.pdf", Type: "application/pdf", ByteCount: 14, Content: "application/vnd.microsoft.portable-executable", Disagrees: true, Runs: true},
			{Number: 3, Name: "run.sh", Type: "text/plain", ByteCount: 3, Content: "text/plain", Runs: true},
			{Number: 4, Name: "plan", Type: "application/octet-stream", ByteCount: 9, Content: "image/png"},
		},
		FileCount: 4,
	}
}

func TestMailFileFormat(t *testing.T) {
	for _, vector := range []struct {
		file   sidecar.MailSentFile
		format string
		name   string
		kind   string
		open   bool
	}{
		{sidecar.MailSentFile{Name: "lease.pdf", Type: "application/pdf", Content: "application/pdf"}, "PDF", "", SidecarMailFileDocument, true},
		{sidecar.MailSentFile{Name: "lease.pdf", Content: "application/x-mach-binary", Disagrees: true, Runs: true}, "MACH-O", "PDF", SidecarMailFileOther, false},
		{sidecar.MailSentFile{Name: "photo.jpg", Type: "image/jpeg", Content: "application/pdf", Disagrees: true}, "PDF", "JPG", SidecarMailFileDocument, false},
		{sidecar.MailSentFile{Name: "deck.pptx", Type: "application/octet-stream", Content: "application/vnd.openxmlformats-officedocument"}, "PPTX", "", SidecarMailFileDocument, true},
		{sidecar.MailSentFile{Name: "macros.docm", Type: "application/vnd.ms-word", Content: "application/vnd.ms-office.macro", Runs: true}, "DOCM", "", SidecarMailFileDocument, false},
		{sidecar.MailSentFile{Name: "song", Type: "audio/mpeg"}, "MP3", "", SidecarMailFileAudio, true},
		{sidecar.MailSentFile{Name: "picture", Type: "application/octet-stream", Content: "image/png"}, "PNG", "", SidecarMailFileImage, true},
		// an ending that is no format, and one longer than a format's letters
		{sidecar.MailSentFile{Name: "Report v1.2", Type: "application/x-something-else"}, "", "", SidecarMailFileOther, true},
		{sidecar.MailSentFile{Name: "notes.unusual", Type: "text/plain", Content: "text/plain"}, "TXT", "", SidecarMailFileDocument, true},
		{sidecar.MailSentFile{Name: "book.7z", Type: "x", Content: "application/x-7z-compressed"}, "7Z", "", SidecarMailFileArchive, true},
	} {
		file := sidecarMailFileOf(&vector.file)
		if file.Format != vector.format || file.NameFormat != vector.name || file.Kind != vector.kind || file.CanOpen != vector.open || !file.CanSave {
			t.Errorf("%s is %+v", vector.file.Name, file)
		}
	}
}

type testMailFileCopies struct {
	files chan *SidecarMailFileCopy
}

func (self *testMailFileCopies) Result(file *SidecarMailFileCopy, err error) {
	self.files <- file
}

func (self *testMailFileCopies) take(t *testing.T) *SidecarMailFileCopy {
	t.Helper()
	select {
	case file := <-self.files:
		return file
	case <-time.After(time.Minute):
		t.Fatal("no answer")
		return nil
	}
}

func testMailFolders(t *testing.T, directory string) int {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return len(entries)
}

// A message's files show with what they are, and one is written for the person as
// they ask, under its own name, where no other user of the computer reads it.
func TestMailMessageReadsAFile(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
			// as the text's read tells of them: sizes as they were sent, and no more
			return &sidecarDeskMessage{mail: mail, text: "Hi", files: []*SidecarMailFile{{Name: "lease.pdf", Type: "application/pdf", ByteCount: 56}}}
		}
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailFileMessage(), nil }
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		now := message.act(message.show(2), message.Start)
		if now.FileCount != 4 || now.FileByteCount != 66 || len(message.files.rows) != 4 || now.CanShowAsText || message.text() != "Hi" {
			t.Fatalf("it is %+v with %d files", now, len(message.files.rows))
		}
		if lease := message.files.rows[0]; lease.Number != 1 || lease.Format != "PDF" || !lease.CanOpen || lease.Disagrees {
			t.Errorf("the lease is %+v", lease)
		}
		if invoice := message.files.rows[1]; invoice.Format != "EXE" || invoice.NameFormat != "PDF" || !invoice.Disagrees || !invoice.Runs || invoice.CanOpen || !invoice.CanSave {
			t.Errorf("the invoice is %+v", invoice)
		}
		if len(testMailHeld(box, &box.fileReads)) != 0 {
			t.Error("a file was read that nobody asked for")
		}

		directory := filepath.Join(t.TempDir(), "files")
		files := &testMailFileCopies{files: make(chan *SidecarMailFileCopy, 8)}
		message.ReadFile(testMailId(2), 1, directory, files)
		first := files.take(t)
		data, err := os.ReadFile(first.Path)
		if first.ErrorId != "" || first.Number != 1 || first.Name != "lease.pdf" || filepath.Base(first.Path) != "lease.pdf" || err != nil || string(data) != testMailId(2)+" 1" {
			t.Fatalf("it is %+v with %q: %v", first, data, err)
		}
		if first.Unmarked || !MarkSavedSidecarMailFile(first.Path) {
			t.Error("this system has marks to miss")
		}
		info, err := os.Stat(first.Path)
		if err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
			t.Errorf("others can read it: %v, %v", info, err)
		}
		// the system's own dialog hides the screen, and the file waits for it
		message.act(message.Stop, message.Start)
		if _, err := os.Stat(first.Path); err != nil {
			t.Errorf("it went as the screen was hidden: %v", err)
		}
		// one at a time
		message.ReadFile(testMailId(2), 2, directory, files)
		second := files.take(t)
		sidecarViewSettle()
		if _, err := os.Stat(first.Path); err == nil || second.ErrorId != "" || testMailFolders(t, directory) != 1 {
			t.Errorf("the second is %+v beside %d folders", second, testMailFolders(t, directory))
		}
		message.act(message.DropFile)
		if testMailFolders(t, directory) != 0 {
			t.Error("a saved file stays")
		}
		// a disk that holds no marks: the file is there, and says so
		message.settings.MarkFile = func(path string) error { return os.ErrInvalid }
		message.ReadFile(testMailId(2), 1, directory, files)
		if file := files.take(t); !file.Unmarked || file.ErrorId != "" || testMailFolders(t, directory) != 1 {
			t.Errorf("where it can't be marked it is %+v", file)
		}
		message.act(message.DropFile)
		// a file it has not, another message's, and no folder of the app's
		for _, ask := range []func(){
			func() { message.ReadFile(testMailId(2), 5, directory, files) }, func() { message.ReadFile(testMailId(2), 0, directory, files) },
			func() { message.ReadFile(testMailId(1), 1, directory, files) }, func() { message.ReadFile(testMailId(2), 1, "", files) },
		} {
			ask()
			if file := files.take(t); file.ErrorId != SidecarMailFileCopyFailed || file.Path != "" {
				t.Errorf("it is %+v", file)
			}
		}
		if !slices.Equal(testMailHeld(box, &box.fileReads), []int{1, 2, 1}) || testMailFolders(t, directory) != 0 {
			t.Errorf("it read %v and left %d folders", testMailHeld(box, &box.fileReads), testMailFolders(t, directory))
		}
	})
}

// What was written goes with the message, the screen and the member, and one that
// could not be read says why and leaves nothing.
func TestMailMessageKeepsNoFile(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailFileMessage(), nil }
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		directory := t.TempDir()
		files := &testMailFileCopies{files: make(chan *SidecarMailFileCopy, 8)}
		box.do(func() { box.book.place = &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "sam-laptop"} })
		message.act(message.Start)
		for errorId, err := range map[string]error{
			SidecarMailFileCopyFailed: &sidecarReadError{}, SidecarMailFileCopyOffline: &sidecarReadError{offline: true}, SidecarMailFileCopyGone: errSidecarMailFileGone,
		} {
			box.do(func() { box.fileErr = err })
			message.act(message.show(2))
			message.ReadFile(testMailId(2), 1, directory, files)
			if file := files.take(t); file.ErrorId != errorId || file.Path != "" || (file.Receiver == "sam-laptop") != (errorId == SidecarMailFileCopyOffline) || testMailFolders(t, directory) != 0 {
				t.Errorf("%s: it is %+v beside %d folders", errorId, file, testMailFolders(t, directory))
			}
		}
		box.do(func() { box.fileErr = nil })
		for name, leave := range map[string]func(){
			"another message": func() { message.ShowMessage(testMailId(1)) },
			"it was erased": func() {
				box.do(func() { box.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage { return nil } })
				message.Refresh()
			},
		} {
			box.do(func() { box.messageOf = nil })
			message.act(message.show(3), message.show(2))
			message.ReadFile(testMailId(2), 1, directory, files)
			if file := files.take(t); file.ErrorId != "" || testMailFolders(t, directory) != 1 {
				t.Fatalf("%s: it is %+v", name, file)
			}
			message.act(leave)
			if testMailFolders(t, directory) != 0 {
				t.Errorf("%s: a file stays", name)
			}
		}

		// one under way ends as the person goes on, and as the screen closes
		box.do(func() { box.messageOf, box.fileDelay = nil, 10*time.Minute })
		message.act(message.show(1), message.show(2))
		message.ReadFile(testMailId(2), 1, directory, files)
		time.Sleep(time.Second)
		start := time.Now()
		message.DropFile()
		if file := files.take(t); file.ErrorId != SidecarMailFileCopyFailed || time.Since(start) != 0 || testMailFolders(t, directory) != 0 {
			t.Errorf("dropped it is %+v after %s", file, time.Since(start))
		}
		message.ReadFile(testMailId(2), 1, directory, files)
		time.Sleep(time.Second)
		message.Close()
		if file := files.take(t); file.ErrorId != SidecarMailFileCopyFailed {
			t.Errorf("a closed screen has %+v", file)
		}
		message.ReadFile(testMailId(2), 1, directory, files)
		if file := files.take(t); file.ErrorId != SidecarMailFileCopyFailed {
			t.Errorf("read after it closed it is %+v", file)
		}
		sidecarViewSettle()
		if testMailFolders(t, directory) != 0 {
			t.Error("a closed screen's file stays")
		}
	})
}

// A file is written under the plain name it was given alone, in the folder it was
// told, and what a crash left is removed at the next start, and nothing else.
func TestMailFileStaysInItsFolder(t *testing.T) {
	directory := t.TempDir()
	write := func(out io.Writer) error {
		_, err := out.Write([]byte("x"))
		return err
	}
	for _, name := range []string{"", ".", "..", "../lease.pdf", "a/b", ".hidden"} {
		if path, err := sidecarMailFileWrite(t.Context(), directory, name, write); err == nil || path != "" {
			t.Errorf("%q was written at %q", name, path)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	path, err := sidecarMailFileWrite(ctx, directory, "lease.pdf", write)
	if err != nil || !strings.HasPrefix(path, directory+string(os.PathSeparator)+sidecarMailFileFolderPrefix) {
		t.Fatalf("it is at %q: %v", path, err)
	}
	other := filepath.Join(directory, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	RemoveSidecarMailFiles(directory)
	RemoveSidecarMailFiles(filepath.Join(directory, "none"))
	if _, err := os.Stat(other); err != nil || testMailFolders(t, directory) != 1 {
		t.Errorf("a start leaves %d folders: %v", testMailFolders(t, directory), err)
	}
}

// ur.io's page has no folder: a file it saves is one that its Worker holds, which it takes once.
func TestMailMessageSavesAFileForThePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.sentOf = func(id string) (*sidecar.MailSentMessage, error) { return testMailFileMessage(), nil }
		message := newTestMailMessage(t, ownerCtx, box)
		defer message.Close()
		pageFiles := newSidecarPageFiles(defaultSidecarPageFilesSettings())
		held := func() int {
			pageFiles.stateLock.Lock()
			defer pageFiles.stateLock.Unlock()
			return len(pageFiles.files)
		}
		now := message.act(message.show(2), message.Start)
		if now.SavedFile != nil {
			t.Fatalf("before it is asked for one it has %+v", now.SavedFile)
		}
		save := func(id string, number int) *SidecarMailFileCopy {
			t.Helper()
			now := message.act(func() { message.savePageFile(id, number, pageFiles) })
			if now.SavedFile == nil {
				t.Fatalf("it says nothing of file %d", number)
			}
			return now.SavedFile
		}
		lease := save(testMailId(2), 1)
		if lease.ErrorId != "" || lease.Number != 1 || lease.Name != "lease.pdf" || !sidecarPageFileNameFits(lease.Path) {
			t.Fatalf("it is %+v", lease)
		}
		if data, err := pageFiles.take(lease.Path); err != nil || string(data) != testMailId(2)+" 1" {
			t.Fatalf("the page took %q: %v", data, err)
		}
		// one at a time, and none that nobody takes stays
		save(testMailId(2), 1)
		if save(testMailId(2), 2); held() != 1 {
			t.Errorf("two saved ones leave %d", held())
		}
		if file := save(testMailId(2), 5); file.ErrorId != SidecarMailFileCopyFailed || file.Path != "" || held() != 0 {
			t.Errorf("a file it has not is %+v beside %d", file, held())
		}
		box.do(func() { box.fileDelay = 10 * time.Minute })
		message.savePageFile(testMailId(2), 1, pageFiles)
		time.Sleep(time.Second)
		if file := message.GetSnapshot().SavedFile; file == nil || file.Number != 1 || file.Path != "" || file.ErrorId != "" {
			t.Errorf("while it is read it is %+v", file)
		}
		if now := message.act(message.show(1)); now.SavedFile != nil || held() != 0 {
			t.Errorf("another message has %+v, %d files", now.SavedFile, held())
		}
		box.do(func() { box.fileDelay = 0 })
		message.act(message.show(2))
		save(testMailId(2), 1)
		message.Close()
		if sidecarViewSettle(); held() != 0 {
			t.Errorf("a closed screen leaves %d files", held())
		}
	})
}
