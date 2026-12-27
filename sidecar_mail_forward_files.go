//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_forward_files.go -- the files of a message that is sent on
// (DESIGN-UI.md B12). They go along: each is a row of Files at once, as one the
// person attaches is, and is copied beside the draft from the device that has the
// mail. One that could not be copied is Missing, so the message doesn't go before the
// person took it off or CopyFilesAgain brought it.
//
// Nothing here is logged.

import (
	"context"
	"errors"
	"io"
	"slices"

	"github.com/urnetwork/sidecar"
)

// Copies a message's file to a draft, for a source that can send files.
type sidecarMailForwardFileSource interface {
	sidecarMailAttachSource
	sidecarMailSentSource
	// The file number of message id, under name, to the draft of key.
	// errSidecarMailFilesTooLarge as attachFile's, errSidecarMailFileGone where the
	// message is not there any more.
	attachMessageFile(ctx context.Context, key string, id string, number int, name string) (*sidecar.MailDraftFile, error)
}

var _ sidecarMailForwardFileSource = (*sidecarMailOwnerSource)(nil)

// See sidecarMailForwardFileSource: read from the backend and attached to it as it
// comes, so no more than a part of it is held here.
func (self *sidecarMailOwnerSource) attachMessageFile(ctx context.Context, key string, id string, number int, name string) (*sidecar.MailDraftFile, error) {
	draftId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	backend, err := self.attachBackend(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		// a file that was cut short is an error of the reading end, never a shorter file
		writer.CloseWithError(self.readSentFile(ctx, id, number, writer))
	}()
	attached, err := backend.attachFile(ctx, draftId, name, reader)
	if errors.Is(err, sidecar.ErrMailDraftFilesTooLarge) {
		return nil, errSidecarMailFilesTooLarge
	}
	return attached, err
}

// The message to answer or to send on, with every file's name where it is sent on:
// what lists messages names only the first ones.
func (self *SidecarMailComposeViewController) readWhole(ctx context.Context, id string, forward bool) (*sidecarDeskMessage, error) {
	message, err := self.source.readMessage(ctx, id)
	if err != nil || message == nil || !forward || message.mail.attachmentCount <= len(message.files) {
		return message, err
	}
	source, ok := self.source.(sidecarMailSentSource)
	if !ok {
		return message, nil
	}
	sent, err := source.readSent(ctx, id)
	if err != nil || sent == nil {
		return message, err
	}
	whole := *message
	whole.files = sent.files
	return &whole, nil
}

// Takes the files of message along, those alone that names holds where it is not nil.
// The form started with them: they are no words of the person's.
func (self *SidecarMailComposeViewController) takeFiles(message *sidecarDeskMessage, names []string) {
	source, copies := self.source.(sidecarMailForwardFileSource)
	id, key := message.mail.id, self.key
	for at, file := range message.files {
		if names != nil {
			held := slices.Index(names, sidecarMailLine(file.Name))
			if held < 0 {
				continue
			}
			names = slices.Delete(slices.Clone(names), held, held+1)
		}
		number := at + 1
		var attaching *sidecarMailAttaching
		if copies {
			attaching = self.expect(self.nextAttachId(), file.Name)
		}
		if attaching == nil {
			// more than one message takes, or nothing here can copy it
			self.missMessageFile(sidecarMailLine(file.Name))
			continue
		}
		attaching.ofMessage = true
		self.copyAttaching(attaching, func(ctx context.Context) (*sidecar.MailDraftFile, error) {
			return source.attachMessageFile(ctx, key, id, number, file.Name)
		}, func() {})
	}
	self.keepNow()
}

// A file of the message sent on is not there: nothing goes before the person decided.
func (self *SidecarMailComposeViewController) missMessageFile(name string) {
	add := func(form *sidecarMailForm) {
		form.missing = append(slices.Clone(form.missing), name)
	}
	self.beginWith(add)
	self.edit(add)
}

// Changes what the form started as, so what came with the message counts as nothing
// the person wrote.
func (self *SidecarMailComposeViewController) beginWith(change func(form *sidecarMailForm)) {
	begin := *self.begin
	change(&begin)
	self.begin = &begin
}

// Whether files that were not copied can be copied once more: only a message sent on
// has them somewhere.
func (self *SidecarMailComposeViewController) canCopyFilesAgain() bool {
	return self.kind == SidecarMailComposeForward && self.about != "" && self.form != nil && 0 < len(self.form.missing) &&
		len(self.attaching) == 0 && !self.copyingAgain && !self.locked()
}

// Copies the files of the message sent on that are Missing once more. One that the
// person had attached beside them stays Missing, since only they have it.
func (self *SidecarMailComposeViewController) CopyFilesAgain() {
	self.act(func() {
		if !self.canCopyFilesAgain() {
			return
		}
		self.attachErrorId, self.attachErrorName = "", ""
		self.copyingAgain = true
		sidecarViewSend(self.sidecarView, &self.attaches, func(ctx context.Context) (*sidecarDeskMessage, error) {
			ctx, cancel := context.WithTimeout(ctx, self.settings.AttachTimeout)
			defer cancel()
			return self.readWhole(ctx, self.about, true)
		}, func(message *sidecarDeskMessage, err error) {
			self.copyingAgain = false
			switch {
			case self.form == nil || self.locked() || self.discarded:
			case err != nil || message == nil:
				self.attachErrorId, self.attachErrorName = SidecarMailAttachFailed, self.form.missingName()
			default:
				self.takeFiles(message, self.form.missing)
			}
			self.workOut()
		})
	})
}

func (self *sidecarMailForm) missingName() string {
	if len(self.missing) == 0 {
		return ""
	}
	return self.missing[0]
}
