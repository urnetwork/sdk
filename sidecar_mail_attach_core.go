//go:build !ios_extension && !js

package sdk

// sidecar_mail_attach_core.go -- a file on its way into a draft over ur daemon
// (sidecar_mail_attach_source.go), in parts, and the disk it is chosen from.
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

var _ sidecarMailAttachBackend = (*sidecarMailRemoteBackend)(nil)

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

// Opens a file the person chose: a plain one, since a pipe would hold the open.
func (self *sidecarMailOwnerSource) openChosen(path string) (io.ReadCloser, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	return os.Open(path)
}
