//go:build !ios_extension && !js

package sdk

// sidecar_mail_attach_core.go -- a file on its way into a draft
// (sidecar_mail_attach.go): into the core's own store, or to ur daemon in parts.
//
// Nothing here is logged.

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodMailAttachFile = "mail.attach_file"
	sidecarControlMethodMailDetachFile = "mail.detach_file"

	// The most bytes one mail.attach_file carries, the daemon's own bound: 1 MiB.
	sidecarControlMailAttachPartByteCount = 1024 * 1024
	// mail.attach_file's reason for a file it did not take.
	sidecarControlMailAttachTooLarge = "too_large"
)

// Keeps a draft's files for SidecarMail, as sidecarMailDraftBackend keeps drafts.
type sidecarMailAttachBackend interface {
	attachFile(ctx context.Context, draftId sidecar.Id, name string, source io.Reader) (*sidecar.MailDraftFile, error)
	detachFile(ctx context.Context, draftId sidecar.Id, fileId sidecar.Id) error
}

var (
	_ sidecarMailAttachBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailAttachBackend = (*sidecarMailRemoteBackend)(nil)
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

type sidecarControlMailAttachParams struct {
	Network string      `json:"network,omitempty"`
	DraftId *sidecar.Id `json:"draft_id"`
	Upload  *sidecar.Id `json:"upload"`
	Name    string      `json:"name"`
	Offset  int64       `json:"offset,omitempty"`
	Data    []byte      `json:"data,omitempty"`
	Last    bool        `json:"last,omitempty"`
}

type sidecarControlMailAttachReply struct {
	File   *sidecar.MailDraftFile `json:"file,omitempty"`
	Reason string                 `json:"reason,omitempty"`
}

type sidecarControlMailDetachParams struct {
	Network string      `json:"network,omitempty"`
	DraftId *sidecar.Id `json:"draft_id"`
	File    *sidecar.Id `json:"file"`
}

// See sidecarMailAttachBackend: the daemon's mail.attach_file, one part after
// another. The daemon opens no path of the app's.
func (self *sidecarMailRemoteBackend) attachFile(ctx context.Context, draftId sidecar.Id, name string, source io.Reader) (*sidecar.MailDraftFile, error) {
	call, leave, err := self.ownCall(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	upload := sidecar.NewId()
	part := make([]byte, sidecarControlMailAttachPartByteCount)
	for offset := int64(0); ; {
		count, err := io.ReadFull(source, part)
		last := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		if err != nil && !last {
			return nil, err
		}
		reply := &sidecarControlMailAttachReply{}
		if err := call(ctx, sidecarControlMethodMailAttachFile, &sidecarControlMailAttachParams{
			Network: self.network(), DraftId: &draftId, Upload: &upload, Name: name, Offset: offset, Data: part[:count], Last: last,
		}, reply); err != nil {
			return nil, sidecarMailRemoteErr(err, "attach a file through its daemon")
		}
		switch {
		case reply.Reason == sidecarControlMailAttachTooLarge:
			return nil, sidecar.ErrMailDraftFilesTooLarge
		case reply.Reason != "", last && reply.File == nil:
			return nil, errSidecarMailReadEmpty
		case last:
			return reply.File, nil
		}
		offset += int64(count)
	}
}

// See sidecarMailAttachBackend: the daemon's mail.detach_file.
func (self *sidecarMailRemoteBackend) detachFile(ctx context.Context, draftId sidecar.Id, fileId sidecar.Id) error {
	params := &sidecarControlMailDetachParams{Network: self.network(), DraftId: &draftId, File: &fileId}
	if err := self.remote.call(ctx, sidecarControlMethodMailDetachFile, params, false, &struct{}{}); err != nil {
		return sidecarMailRemoteErr(err, "take a file off a draft through its daemon")
	}
	return nil
}

// Calls on a session of its own where the backend has them, so the app's other
// calls do not wait for a file; leave closes it.
func (self *sidecarMailRemoteBackend) ownCall(ctx context.Context) (call func(ctx context.Context, method string, params any, reply any) error, leave func(), err error) {
	dialer, ok := self.remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	if !ok {
		return func(ctx context.Context, method string, params any, reply any) error {
			return self.remote.call(ctx, method, params, false, reply)
		}, func() {}, nil
	}
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context, method string, params any, reply any) error {
		return channel.call(ctx, method, params, false, reply)
	}, func() { channel.close() }, nil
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

// Opens a file the person chose: a plain one, since a pipe would hold the open.
func sidecarMailOpenChosen(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	return os.Open(path)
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
	file, err := sidecarMailOpenChosen(path)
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
