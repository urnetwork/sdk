//go:build !ios_extension && !js

package sdk

// sidecar_mail_draft.go -- where the Outbox keeps what was not sent (AN-74): the
// core's sealed drafts of this device (sidecar.MailDraft), or ur daemon's. A draft
// is this device's alone, no agent reads one, and nothing here sends one.
//
// Nothing here is logged.

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodMailDrafts    = "mail.drafts"
	sidecarControlMethodMailKeepDraft = "mail.keep_draft"
	sidecarControlMethodMailDropDraft = "mail.drop_draft"
)

// Why the daemon did not keep a draft (mail.keep_draft's reason).
const (
	sidecarControlMailDraftFull   = "full"
	sidecarControlMailDraftErased = "erased"
)

// Keeps drafts for SidecarMail: the core's MailClient (sidecarMailCoreBackend) or
// ur daemon's methods (sidecarMailRemoteBackend).
type sidecarMailDraftBackend interface {
	drafts(ctx context.Context) ([]*sidecar.MailDraft, error)
	keepDraft(ctx context.Context, draft *sidecar.MailDraft) error
	dropDraft(ctx context.Context, id sidecar.Id) error
}

var (
	_ sidecarMailDraftBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailDraftBackend = (*sidecarMailRemoteBackend)(nil)
	_ sidecarMailDraftSource  = (*sidecarMailOwnerSource)(nil)
)

// See sidecarMailDraftBackend.
func (self *sidecarMailCoreBackend) drafts(ctx context.Context) ([]*sidecar.MailDraft, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.Drafts(ctx)
}

// See sidecarMailDraftBackend.
func (self *sidecarMailCoreBackend) keepDraft(ctx context.Context, draft *sidecar.MailDraft) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.KeepDraft(ctx, draft)
}

// See sidecarMailDraftBackend.
func (self *sidecarMailCoreBackend) dropDraft(ctx context.Context, id sidecar.Id) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.DropDraft(ctx, id)
}

type sidecarControlMailDraftsParams struct {
	Network string `json:"network,omitempty"`
	// the drafts the answer before named and did not hold, none for the first call
	Ids []sidecar.Id `json:"ids,omitempty"`
}

type sidecarControlMailDraftsReply struct {
	Drafts []*sidecar.MailDraft `json:"drafts"`
	Rest   []sidecar.Id         `json:"rest,omitempty"`
}

type sidecarControlMailKeepDraftParams struct {
	Network string             `json:"network,omitempty"`
	Draft   *sidecar.MailDraft `json:"draft"`
}

type sidecarControlMailKeepDraftReply struct {
	Reason string `json:"reason,omitempty"`
}

type sidecarControlMailDropDraftParams struct {
	Network string      `json:"network,omitempty"`
	Id      *sidecar.Id `json:"id"`
}

// See sidecarMailDraftBackend: the daemon's mail.drafts, for the person's own app.
// An answer holds as many as fit it, and names the others, which the next call
// asks for.
func (self *sidecarMailRemoteBackend) drafts(ctx context.Context) ([]*sidecar.MailDraft, error) {
	drafts := []*sidecar.MailDraft{}
	params := &sidecarControlMailDraftsParams{Network: self.network()}
	for {
		reply := &sidecarControlMailDraftsReply{}
		if err := self.remote.call(ctx, sidecarControlMethodMailDrafts, params, false, reply); err != nil {
			return nil, sidecarMailRemoteErr(err, "read drafts through its daemon")
		}
		for _, draft := range reply.Drafts {
			if draft != nil {
				drafts = append(drafts, draft)
			}
		}
		if len(reply.Rest) == 0 {
			break
		}
		if params.Ids != nil && len(params.Ids) <= len(reply.Rest) {
			// a part that names as many again would never end
			return nil, sidecarMailRemoteErr(errors.New("drafts without an end"), "read drafts through its daemon")
		}
		params.Ids = reply.Rest
	}
	// one that was kept again between two parts is now the first
	slices.SortStableFunc(drafts, func(a *sidecar.MailDraft, b *sidecar.MailDraft) int {
		return cmp.Compare(b.UpdatedMillis, a.UpdatedMillis)
	})
	return drafts, nil
}

// See sidecarMailDraftBackend: the daemon's mail.keep_draft, alike.
func (self *sidecarMailRemoteBackend) keepDraft(ctx context.Context, draft *sidecar.MailDraft) error {
	reply := &sidecarControlMailKeepDraftReply{}
	params := &sidecarControlMailKeepDraftParams{Network: self.network(), Draft: draft}
	if err := self.remote.call(ctx, sidecarControlMethodMailKeepDraft, params, false, reply); err != nil {
		return sidecarMailRemoteErr(err, "keep a draft through its daemon")
	}
	switch reply.Reason {
	case "":
		return nil
	case sidecarControlMailDraftErased:
		return sidecar.ErrMailDraftErased
	}
	// full, or a reason of a later daemon's: it was not kept
	return sidecar.ErrMailDraftFull
}

// See sidecarMailDraftBackend: the daemon's mail.drop_draft, alike.
func (self *sidecarMailRemoteBackend) dropDraft(ctx context.Context, id sidecar.Id) error {
	params := &sidecarControlMailDropDraftParams{Network: self.network(), Id: &id}
	if err := self.remote.call(ctx, sidecarControlMethodMailDropDraft, params, false, &struct{}{}); err != nil {
		return sidecarMailRemoteErr(err, "let a draft go through its daemon")
	}
	return nil
}

func (self *sidecarMailOwnerSource) draftBackend(ctx context.Context) (sidecarMailDraftBackend, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, err
	}
	backend, ok := mail.backend.(sidecarMailDraftBackend)
	if !ok {
		return nil, errSidecarMailNotLanded("keep drafts")
	}
	return backend, nil
}

// See sidecarMailDraftSource.
func (self *sidecarMailOwnerSource) readDrafts(ctx context.Context) ([]*sidecarMailSend, error) {
	backend, err := self.draftBackend(ctx)
	if err != nil {
		return nil, err
	}
	drafts, err := backend.drafts(ctx)
	if err != nil {
		return nil, err
	}
	sends := []*sidecarMailSend{}
	for _, draft := range drafts {
		if draft != nil {
			sends = append(sends, sidecarMailSendOf(draft))
		}
	}
	return sends, nil
}

// See sidecarMailDraftSource.
func (self *sidecarMailOwnerSource) keepDraft(ctx context.Context, send *sidecarMailSend) error {
	draft, err := sidecarMailDraftOf(send)
	if err != nil {
		return err
	}
	backend, err := self.draftBackend(ctx)
	if err != nil {
		return err
	}
	err = backend.keepDraft(ctx, draft)
	if errors.Is(err, sidecar.ErrMailDraftErased) {
		return errSidecarMailDraftErased
	}
	return err
}

// See sidecarMailDraftSource.
func (self *sidecarMailOwnerSource) dropDraft(ctx context.Context, key string) error {
	id, err := sidecar.ParseId(key)
	if err != nil {
		return err
	}
	backend, err := self.draftBackend(ctx)
	if err != nil {
		return err
	}
	return backend.dropDraft(ctx, id)
}

// A message of the Outbox as the device keeps it.
func sidecarMailDraftOf(send *sidecarMailSend) (*sidecar.MailDraft, error) {
	id, err := sidecar.ParseId(send.key)
	if err != nil {
		return nil, err
	}
	form := send.form.enter()
	return &sidecar.MailDraft{
		Id: id, Kind: send.kind, About: send.about, MaybeSent: send.mayHaveGone(), LeavesFiles: send.leavesFiles,
		From: form.from, To: form.to.entered, Cc: form.cc.entered, Bcc: form.bcc.entered, Subject: form.subject, Text: form.text,
		InReplyTo: form.inReplyTo, References: form.references, ReplySubject: form.replySubject, Files: form.files, MissingFiles: form.missing,
	}, nil
}

// A draft as the Outbox has it: a message that nothing sends until the person does.
func sidecarMailSendOf(draft *sidecar.MailDraft) *sidecarMailSend {
	kind := draft.Kind
	if kind != SidecarMailComposeReply && kind != SidecarMailComposeForward {
		kind = SidecarMailComposeNew
	}
	return &sidecarMailSend{
		key: draft.Id.String(), kind: kind, about: draft.About, leavesFiles: draft.LeavesFiles, stage: SidecarMailOutboxDraft, maybeSent: draft.MaybeSent,
		form: &sidecarMailForm{
			from: draft.From, to: sidecarMailRecipients{entered: draft.To}, cc: sidecarMailRecipients{entered: draft.Cc},
			bcc: sidecarMailRecipients{entered: draft.Bcc}, subject: draft.Subject, text: draft.Text,
			inReplyTo: draft.InReplyTo, references: draft.References, replySubject: draft.ReplySubject, files: draft.Files, missing: draft.MissingFiles,
		},
	}
}
