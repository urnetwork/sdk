//go:build !ios_extension && !js && !ios && !android

package sdk

// sidecar_session_thread_mail_core_test.go -- the messages of a thread's cards from the person's own mailbox.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The person's own mailbox answers by its index: only for the message of the repo that was read, and nothing while it
// can't be read.
func TestSidecarThreadMailFromThePersonsMailbox(t *testing.T) {
	backend := newTestMailReadBackend()
	message := testMailInboxMessage(1)
	message.RepoId, message.Address, message.From, message.Subject = sidecar.Id{0x51}, "bo@acme.root.example", "Ada <ada@sender.example>", "Lunch"
	backend.message = &sidecar.MailInboxRead{MailInboxMessage: *message}
	source := &sidecarHarnessThreadSource{owner: newTestMailOwnerSource(t, backend).owner}
	ref := sidecarThreadMailRef{repoId: sidecarTestThreadMailRepo, messageId: message.Id, signInWithheld: true}
	elsewhere := sidecarThreadMailRef{repoId: "52000000000000000000000000000000", messageId: message.Id}
	refMails, unanswered := source.mails(t.Context(), []sidecarThreadMailRef{ref, elsewhere, {repoId: sidecarTestThreadMailRepo, messageId: "no id"}})
	if mail := refMails[ref]; len(refMails) != 1 || len(unanswered) != 0 || mail == nil || *mail != (SidecarThreadMail{Address: "bo@acme.root.example", Sender: "Ada", Subject: "Lunch"}) {
		t.Errorf("the messages are %+v", refMails)
	}
	if !slices.Equal(backend.heads, []bool{true, false}) || len(backend.reads) != 0 {
		t.Errorf("read %v as withheld, and %d whole", backend.heads, len(backend.reads))
	}
	backend.readErr = sidecar.ErrMailViewEntryAbsent
	if refMails, unanswered := source.mails(t.Context(), []sidecarThreadMailRef{ref}); len(refMails) != 0 || len(unanswered) != 0 {
		t.Errorf("a message that is gone is shown as %+v, and %+v did not answer", refMails, unanswered)
	}
	// no mail is bound yet, the device of the mail is away, or the network is
	for _, err := range []error{sidecar.ErrMailUnbound, sidecar.ErrEvsHolderOffline, context.DeadlineExceeded, errors.New("no route")} {
		backend.readErr = err
		if refMails, unanswered := source.mails(t.Context(), []sidecarThreadMailRef{ref}); len(refMails) != 0 || !slices.Equal(unanswered, []sidecarThreadMailRef{ref}) {
			t.Errorf("%v: %+v is shown, and %+v did not answer", err, refMails, unanswered)
		}
	}
}
