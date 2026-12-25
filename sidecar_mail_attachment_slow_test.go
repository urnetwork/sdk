//go:build !ios_extension && !js && !ios && !android

// Inbox().SaveAttachment (sidecar_mail_attachment.go) for a file that takes longer than a call: it is bound by its own time,
// ends with the app's mail, and in remote mode leaves the session of the app's other calls alone. Every name is synthetic.

package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A backend whose save heeds its context: it answers at once, or with began set says so and then lasts until the context ends.
type testMailAttachmentSlowBackend struct {
	*testMailAttachmentBackend
	began chan struct{}
}

func (self *testMailAttachmentSlowBackend) saveAttachment(ctx context.Context, args *sidecar.MailAttachmentArgs, directory string) (*sidecar.MailAttachmentSaved, error) {
	if self.began != nil {
		close(self.began)
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return self.testMailAttachmentBackend.saveAttachment(ctx, args, directory)
}

func TestMailInboxSaveAttachmentOutlastsACall(t *testing.T) {
	saved := &sidecar.MailAttachmentSaved{Path: "/synthetic/film.mov", Name: "film.mov", Type: "video/quicktime", ByteCount: 7}
	backend := &testMailAttachmentSlowBackend{testMailAttachmentBackend: &testMailAttachmentBackend{testMailReadBackend: newTestMailReadBackend(), saved: saved}}
	mail := newTestSidecarMail(t, backend)
	// a call's time is over as it begins
	mail.settings.CallTimeout = 0
	message := testMailInboxMessage(1)
	if answer := testMailAttachmentAnswer(t, mail.Inbox(), message.Id, 0); !answer.Ok || answer.Attachment == nil || *answer.Attachment != *saved {
		t.Fatalf("saved %+v", answer)
	}

	backend.began = make(chan struct{})
	ended := make(chan string, 1)
	go func() {
		text, err := mail.Inbox().SaveAttachment(message.Id, 0, "/synthetic")
		if err != nil {
			text = err.Error()
		}
		ended <- text
	}()
	<-backend.began
	mail.close()
	if text := <-ended; !strings.Contains(text, sidecarMailCodeUnavailable) {
		t.Errorf("a save that the mail's end cut off answered %s", text)
	}
}

// A daemon's calls by the session they came on: the one that the app's calls share, or one of a call's own.
type testMailApartBackend struct {
	sidecarBackend
	shared []string
	own    []string
	closed int
	err    error
}

func (self *testMailApartBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.shared = append(self.shared, method)
	return errors.New("the shared session")
}

func (self *testMailApartBackend) dialOwn(ctx context.Context) (sidecarControlChannel, error) {
	return &testMailApartChannel{backend: self}, nil
}

type testMailApartChannel struct {
	backend *testMailApartBackend
}

func (self *testMailApartChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if !confirmed {
		return errors.New("not confirmed")
	}
	self.backend.own = append(self.backend.own, method)
	if self.backend.err != nil {
		return self.backend.err
	}
	*result.(**sidecar.MailAttachmentSaved) = &sidecar.MailAttachmentSaved{Path: "/synthetic/film.mov", Name: "film.mov", ByteCount: 7}
	return nil
}

func (self *testMailApartChannel) close() {
	self.backend.closed += 1
}

func TestMailInboxSaveAttachmentHasASessionOfItsOwn(t *testing.T) {
	daemon := &testMailApartBackend{}
	backend := &sidecarMailRemoteBackend{remote: daemon, bookSelection: &sidecarMailNetworkSelection{network: "acme"}}
	saved, err := backend.saveAttachment(t.Context(), &sidecar.MailAttachmentArgs{Id: sidecar.NewId()}, "/synthetic")
	if err != nil || saved == nil || saved.Name != "film.mov" {
		t.Fatalf("saved %+v, %v", saved, err)
	}
	// a session that ends midway reads as a daemon that is not there, and a daemon from before the method as one without it
	for refused, code := range map[error]string{
		errors.New("the session ended"): sidecarMailCodeUnavailable,
		&sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}: sidecarMailCodeUnavailable,
		&sidecarControlError{Message: sidecar.ErrMailAttachmentFolder.Error()}:                    sidecarMailCodeAttachmentFolder,
	} {
		daemon.err = refused
		if _, err := backend.saveAttachment(t.Context(), &sidecar.MailAttachmentArgs{Id: sidecar.NewId()}, "/synthetic"); err == nil ||
			sidecarMailAttachmentRefusal(err).Code != code {
			t.Errorf("%v: %v", refused, err)
		}
	}
	if len(daemon.shared) != 0 || daemon.closed != 4 || !slices.Equal(daemon.own, slices.Repeat([]string{sidecarControlMethodMailAttachment}, 4)) {
		t.Errorf("the shared session had %v, the own ones %v, and %d closed", daemon.shared, daemon.own, daemon.closed)
	}
}
