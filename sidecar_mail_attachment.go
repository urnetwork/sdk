//go:build !ios_extension && !js

// Burner's attachments (DESIGN-UI.md B12; DESIGN.md §15.4, §15.7): one call on the inbox beside sidecar_mail_inbox.go's,
// over SidecarMail's read backend, the core's MailClient.SaveAttachment in process or ur daemon's mail.attachment, which
// calls it, so both answer alike.
//
//	SaveAttachment(id, index, directory)
//	                  A person's tap on an attachment Read listed. Its bytes go to a new file in directory, a folder of the
//	                  app's or the person's by its whole path, which has to be there, under the sender's name made safe, or
//	                  "name (2).pdf" where that one is taken. Answers {"ok": true, "attachment": {"path", "name", "type",
//	                  "byte_count", "damaged"}}, damaged where the message's own copy is broken and the file holds what came
//	                  before that. The bytes never enter the answer, so a large file costs a phone no memory. On a device
//	                  paired with the network's mail receiver they come from there, and while it is away the call is refused.
//	                  A large one over a slow line takes minutes, so it is called off the app's main thread; the app's
//	                  other calls go on meanwhile, and closing the Sidecar ends it
//
// A refusal answers {"ok": false, "code", "message"}: MAIL_ATTACHMENT_FOLDER where the folder is not there, is full or takes
// no file, MAIL_INVALID for an id, a place or a folder out of shape or an attachment the message lacks, else SidecarMail's.
// Nothing is left behind by a save that failed. On macOS and Windows the file is marked as one from outside, so the system
// asks before a program in it runs. An agent's tools open no attachment, and no answer or log here goes to one (I-13).

package sdk

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The control method the remote backend calls, as cli's daemon_mail_attachment.go names it.
const sidecarControlMethodMailAttachment = "mail.attachment"

// The refusal code SaveAttachment adds to SidecarMail's. A format value: apps read it.
const sidecarMailCodeAttachmentFolder = "MAIL_ATTACHMENT_FOLDER"

// What a backend that saves attachments answers: the file.
type sidecarMailAttachmentBackend interface {
	saveAttachment(ctx context.Context, args *sidecar.MailAttachmentArgs, directory string) (*sidecar.MailAttachmentSaved, error)
}

var (
	_ sidecarMailAttachmentBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailAttachmentBackend = (*sidecarMailRemoteBackend)(nil)
)

// SaveAttachment's answer.
type sidecarMailInboxAttachmentAnswer struct {
	Ok         bool                         `json:"ok"`
	Code       string                       `json:"code,omitempty"`
	Message    string                       `json:"message,omitempty"`
	Attachment *sidecar.MailAttachmentSaved `json:"attachment,omitempty"`
}

// The answer to a save that ended in err, the daemon's refusal arriving as its text.
func sidecarMailAttachmentRefusal(err error) *sidecarMailInboxAttachmentAnswer {
	answer := &sidecarMailInboxAttachmentAnswer{Code: sidecarMailCodeOf(err), Message: err.Error()}
	var refusal *sidecarControlError
	if errors.Is(err, sidecar.ErrMailAttachmentFolder) ||
		(errors.As(err, &refusal) && strings.Contains(refusal.Message, sidecar.ErrMailAttachmentFolder.Error())) {
		answer.Code = sidecarMailCodeAttachmentFolder
	}
	return answer
}

// Saves an attachment to a file (the file's comment). Changes nothing the inbox shows, so tells no listener.
func (self *SidecarMailInbox) SaveAttachment(messageId string, index int64, directory string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ref, err := sidecar.ParseMailMessageRef(messageId)
		if err != nil {
			return sidecarMailBookJson(sidecarMailAttachmentRefusal(err))
		}
		return self.answerWithin(self.mail.settings.AttachmentTimeout, false, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			saver, ok := backend.(sidecarMailAttachmentBackend)
			if !ok {
				return sidecarMailAttachmentRefusal(errSidecarMailNotLanded("save an attachment")), false
			}
			saved, err := saver.saveAttachment(ctx, &sidecar.MailAttachmentArgs{Month: ref.Month, Id: ref.Id, Index: int(index)}, directory)
			if err != nil {
				return sidecarMailAttachmentRefusal(err), false
			}
			return &sidecarMailInboxAttachmentAnswer{Ok: true, Attachment: saved}, true
		})
	})
}

// See sidecarMailAttachmentBackend.
func (self *sidecarMailCoreBackend) saveAttachment(ctx context.Context, args *sidecar.MailAttachmentArgs, directory string) (*sidecar.MailAttachmentSaved, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.SaveAttachment(ctx, args, directory)
}

// mail.attachment's params, as cli's daemon_mail_attachment.go names them.
type sidecarControlMailAttachmentParams struct {
	Network   string `json:"network,omitempty"`
	Id        string `json:"id"`
	Index     int    `json:"index"`
	Directory string `json:"directory"`
}

// See sidecarMailAttachmentBackend: the daemon's mail.attachment, a Confirm method sent confirmed, the bound call being the
// person's tap in the app's UI. The daemon runs as the person, so the folder is theirs on both sides. On a session of its
// own, whose end stops the daemon's work: the shared one would answer no other call of the app until the file is there, and
// would end at its own bound.
func (self *sidecarMailRemoteBackend) saveAttachment(ctx context.Context, args *sidecar.MailAttachmentArgs, directory string) (*sidecar.MailAttachmentSaved, error) {
	var saved *sidecar.MailAttachmentSaved
	params := &sidecarControlMailAttachmentParams{
		Network: self.network(), Id: sidecar.MailMessageRef{Month: args.Month, Id: args.Id}.String(), Index: args.Index, Directory: directory,
	}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailAttachment, params, true, &saved); err != nil {
		return nil, sidecarMailRemoteErr(err, "save an attachment through its daemon")
	}
	if saved == nil || saved.Path == "" {
		return nil, errSidecarMailReadEmpty
	}
	return saved, nil
}
