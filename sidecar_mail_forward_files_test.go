//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Files of a draft, and a mailbox whose messages carry some.
type testMailSentOnFiles struct {
	*testMailFiles
	// the numbers copied, in order
	copied []int
	// what is copied of a file with that name fails with
	copyErrs map[string]error
}

func (self *testMailSentOnFiles) readSent(ctx context.Context, id string) (*sidecarDeskSent, error) {
	files := []*SidecarMailFile{}
	for _, name := range []string{"lease.pdf", "plan.pdf", "extra.pdf"} {
		files = append(files, &SidecarMailFile{Name: name})
	}
	return &sidecarDeskSent{files: files}, nil
}

func (self *testMailSentOnFiles) readSentPicture(ctx context.Context, id string, number int) (*SidecarMailPictureCopy, error) {
	return nil, errors.New("it has no picture")
}

func (self *testMailSentOnFiles) attachMessageFile(ctx context.Context, key string, id string, number int, name string) (*sidecar.MailDraftFile, error) {
	self.lock.Lock()
	self.copied = append(self.copied, number)
	err := self.copyErrs[name]
	self.lock.Unlock()
	if err != nil {
		return nil, err
	}
	return self.attachFile(ctx, key, name, id)
}

// A message with files that is sent on. list has fewer of them than it carries.
func newTestMailSentOn(t *testing.T, ctx context.Context) (*testMailSentOnFiles, *testMailCompose) {
	files := &testMailSentOnFiles{testMailFiles: &testMailFiles{testMailDrafts: newTestMailDrafts(), files: map[string]string{}}, copyErrs: map[string]error{}}
	files.messageOf = func(mail *sidecarDeskMail) *sidecarDeskMessage {
		mail.attachmentCount = 3
		return &sidecarDeskMessage{mail: mail, text: "Hi", files: []*SidecarMailFile{{Name: "lease.pdf"}}}
	}
	outbox := newSidecarMailOutbox(ctx, files, defaultSidecarMailOutboxSettings())
	outbox.attach(files)
	outbox.follow(func() {})
	sidecarViewSettle()
	return files, newTestMailComposeFrom(t, ctx, files, files.testMailPost, newSidecarMailDesk(ctx, files, defaultSidecarMailDeskSettings()), outbox)
}

// The person types the address once the form shows, which waits for the message.
func (self *testMailCompose) sendOn() *SidecarMailComposeSnapshot {
	self.t.Helper()
	if now := self.act(self.Start, func() { self.Forward(testMailId(2)) }, func() { self.SetQuoteLine("Forwarded") }); now.State != SidecarMailComposeStateForm {
		self.t.Fatalf("the message sent on opens as %q", now.State)
	}
	return self.act(self.typeIn(sidecarMailFieldTo, "someone@plain.example"))
}

// Every file of the message is a row at once, holds Send until it is copied, and goes along, those that no list names
// too. What went leaves none behind.
func TestMailForwardTakesItsFiles(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailSentOn(t, ctx)
		hold := make(chan struct{})
		files.do(func() { files.hold = hold })
		if now := compose.sendOn(); testMailAttached(now) != "lease.pdf reading, plan.pdf reading, extra.pdf reading" || now.CanSend {
			t.Fatalf("while they are copied: %s, can send %t", testMailAttached(now), now.CanSend)
		}
		close(hold)
		if now := compose.act(); now.Files.Len() != 3 || strings.Contains(testMailAttached(now), "reading") || !now.CanSend || now.CanCopyFilesAgain || !slices.Equal(files.copied, []int{1, 2, 3}) {
			t.Fatalf("once they are copied: %s, can send %t, copied %v", testMailAttached(now), now.CanSend, files.copied)
		}
		compose.act(compose.Send)
		if sent := files.answer(t, nil).draft; len(sent.files) != 3 || sent.files[2].Name != "extra.pdf" {
			t.Fatalf("what is sent is %+v", sent)
		}
		sidecarViewSettle()
		if files.fileCount() != 0 || len(files.kept()) != 0 {
			t.Errorf("%d files and %d drafts stay", files.fileCount(), len(files.kept()))
		}
	})
}

// One that could not be copied is named and holds the message, until it is copied after all or the person takes it off.
func TestMailForwardFileThatIsMissing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		files, compose := newTestMailSentOn(t, ctx)
		files.do(func() {
			files.copyErrs["plan.pdf"], files.copyErrs["extra.pdf"] = errors.New("away"), errSidecarMailFilesTooLarge
		})
		now := compose.sendOn()
		if !strings.HasSuffix(testMailAttached(now), "plan.pdf missing, extra.pdf missing") || now.CanSend || !now.CanCopyFilesAgain || now.AttachErrorId != SidecarMailAttachTooLarge || now.AttachErrorName != "extra.pdf" {
			t.Fatalf("%s, can send %t, error %q of %q", testMailAttached(now), now.CanSend, now.AttachErrorId, now.AttachErrorName)
		}
		files.do(func() { delete(files.copyErrs, "plan.pdf") })
		now = compose.act(compose.CopyFilesAgain)
		if !strings.HasSuffix(testMailAttached(now), "extra.pdf missing") || now.Files.Len() != 3 || now.CanSend || !slices.Equal(files.copied, []int{1, 2, 3, 2, 3}) {
			t.Fatalf("again: %s, copied %v", testMailAttached(now), files.copied)
		}
		now = compose.act(func() { compose.RemoveFile(now.Files.getAll()[2].Id) })
		if now.Files.Len() != 2 || !now.CanSend || now.CanCopyFilesAgain {
			t.Errorf("without it: %s, can send %t", testMailAttached(now), now.CanSend)
		}
	})
}

// The message's own files are no words of the person's: a screen that is closed with nothing else keeps no draft and
// no file, and one the person wrote in keeps both.
func TestMailForwardFilesAreNotWritten(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		for _, wrote := range []bool{false, true} {
			files, compose := newTestMailSentOn(t, ctx)
			now := compose.act(compose.Start, func() { compose.Forward(testMailId(2)) }, func() { compose.SetQuoteLine("Forwarded") })
			if now.CanDiscard || files.fileCount() != 3 {
				t.Errorf("before a word it can be discarded %t, with %d files", now.CanDiscard, files.fileCount())
			}
			want := 0
			if wrote {
				want = 1
				compose.act(compose.typeIn(sidecarMailFieldText, "Look"))
			}
			compose.act(compose.Stop, compose.Close)
			sidecarViewSettle()
			if len(files.kept()) != want || files.fileCount() != 3*want {
				t.Errorf("written %t: %d drafts and %d files are kept", wrote, len(files.kept()), files.fileCount())
			}
		}
	})
}
