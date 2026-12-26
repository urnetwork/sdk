//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_attach_source.go -- a file on its way into a draft
// (sidecar_mail_attach.go), and the core that keeps it: in its sealed store, and in
// ur.io's page in memory alone (sidecar's mail_draft_file.go). Where the bytes come
// from is openChosen's to say: a disk, or a file that the page handed over.
//
// Nothing here is logged.

import (
	"context"
	"errors"
	"io"

	"github.com/urnetwork/sidecar"
)

// Keeps a draft's files for SidecarMail, as sidecarMailDraftBackend keeps drafts.
type sidecarMailAttachBackend interface {
	attachFile(ctx context.Context, draftId sidecar.Id, name string, source io.Reader) (*sidecar.MailDraftFile, error)
	detachFile(ctx context.Context, draftId sidecar.Id, fileId sidecar.Id) error
}

var (
	_ sidecarMailAttachBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailAttachSource  = (*sidecarMailOwnerSource)(nil)
)

// See sidecarMailAttachBackend.
func (self *sidecarMailCoreBackend) attachFile(ctx context.Context, draftId sidecar.Id, name string, source io.Reader) (*sidecar.MailDraftFile, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.AttachDraftFile(ctx, draftId, name, source)
}

// See sidecarMailAttachBackend.
func (self *sidecarMailCoreBackend) detachFile(ctx context.Context, draftId sidecar.Id, fileId sidecar.Id) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.DetachDraftFile(ctx, draftId, fileId)
}

func (self *sidecarMailOwnerSource) attachBackend(ctx context.Context) (sidecarMailAttachBackend, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, err
	}
	backend, ok := mail.backend.(sidecarMailAttachBackend)
	if !ok {
		return nil, errSidecarMailNotLanded("attach files")
	}
	return backend, nil
}

// See sidecarMailAttachSource.
func (self *sidecarMailOwnerSource) attachFile(ctx context.Context, key string, name string, path string) (*sidecar.MailDraftFile, error) {
	draftId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	backend, err := self.attachBackend(ctx)
	if err != nil {
		return nil, err
	}
	file, err := self.openChosen(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	attached, err := backend.attachFile(ctx, draftId, name, file)
	if errors.Is(err, sidecar.ErrMailDraftFilesTooLarge) {
		return nil, errSidecarMailFilesTooLarge
	}
	return attached, err
}

// See sidecarMailAttachSource.
func (self *sidecarMailOwnerSource) detachFile(ctx context.Context, key string, id sidecar.Id) error {
	draftId, err := sidecar.ParseId(key)
	if err != nil {
		return err
	}
	backend, err := self.attachBackend(ctx)
	if err != nil {
		return err
	}
	return backend.detachFile(ctx, draftId, id)
}
