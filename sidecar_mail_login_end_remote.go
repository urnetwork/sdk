//go:build !ios_extension && !js

package sdk

// sidecar_mail_login_end_remote.go -- the end of a login where ur daemon holds the
// vault (sidecar_mail_login_end.go). ur asks the person for the computer's unlock
// itself, once for the whole act, and for nothing else here.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as the root's mail_secret_wire.go names them.
const (
	sidecarControlMethodMailLoginEndReview = "mail.login_end.review"
	sidecarControlMethodMailLoginEnd       = "mail.login_end"
	sidecarControlMethodMailLoginEndState  = "mail.login_end.state"
	sidecarControlMethodMailLoginTrash     = "mail.login_trash"
	sidecarControlMethodMailLoginPutBack   = "mail.login_put_back"
)

type sidecarControlMailLoginParams struct {
	sidecarControlMailScope
	EntryId sidecar.Id `json:"entry_id"`
}

type sidecarControlMailLoginEndParams struct {
	sidecarControlMailScope
	EntryId sidecar.Id `json:"entry_id"`
	Review  string     `json:"review"`
}

type sidecarControlMailLoginTrashParams struct {
	sidecarControlMailScope
}

type sidecarControlMailLoginEndReply struct {
	Review *sidecar.MailLoginEndReview `json:"review,omitempty"`
	State  *sidecar.MailLoginEndState  `json:"state,omitempty"`
	// it ran, and its burn or its delete failed
	Failed bool `json:"failed,omitempty"`
	sidecarControlUnlockRefusal
}

type sidecarControlMailLoginTrashReply struct {
	Logins []*sidecar.MailTrashedLogin `json:"logins,omitempty"`
	sidecarControlUnlockRefusal
}

// The vault that ur daemon holds, for the person signed in to the app.
type sidecarMailRemoteLoginEnds struct {
	backend *sidecarMailRemoteBackend
	person  sidecarViewPerson
}

// What ends logins behind mail.
func (self *sidecarMailOwnerSource) loginEnds(mail *SidecarMail) (sidecarMailLoginEndBackend, error) {
	switch backend := mail.backend.(type) {
	case *sidecarMailRemoteBackend:
		_, person, _ := self.daemonVault(mail)
		return &sidecarMailRemoteLoginEnds{backend: backend, person: person}, nil
	case sidecarMailLoginEndBackend:
		return backend, nil
	}
	return nil, errSidecarMailUnavailable
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailRemoteLoginEnds) reviewLoginEnd(ctx context.Context, entryId sidecar.Id) (*sidecar.MailLoginEndReview, error) {
	scope, err := self.backend.mailScope(self.person)
	if err != nil {
		return nil, err
	}
	reply := &sidecarControlMailLoginEndReply{}
	params := &sidecarControlMailLoginParams{sidecarControlMailScope: *scope, EntryId: entryId}
	if err := self.backend.remote.call(ctx, sidecarControlMethodMailLoginEndReview, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "say what ending a login does through its daemon")
	}
	return reply.Review, nil
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailRemoteLoginEnds) endLogin(ctx context.Context, entryId sidecar.Id, review string) (*sidecar.MailLoginEndState, error) {
	scope, err := self.backend.mailScope(self.person)
	if err != nil {
		return nil, err
	}
	reply := &sidecarControlMailLoginEndReply{}
	params := &sidecarControlMailLoginEndParams{sidecarControlMailScope: *scope, EntryId: entryId, Review: review}
	if err := self.backend.askPersonWithin(ctx, sidecarMailLoginEndTimeout, sidecarControlMethodMailLoginEnd, params, reply); err != nil {
		var refusal *sidecarControlError
		if !errors.As(err, &refusal) && !errors.Is(err, errSidecarRemoteOffline) {
			// no answer came, and the act may go on
			return nil, errors.Join(errSidecarMailReadEmpty, err)
		}
		return nil, sidecarMailRemoteErr(err, "end a login through its daemon")
	}
	switch {
	case reply.Refused != "":
		return nil, self.backend.unlockError(scope, &reply.sidecarControlUnlockRefusal)
	case reply.Failed:
		return reply.State, &sidecarMailRefusal{code: sidecarMailCodeUnavailable}
	}
	return reply.State, nil
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailRemoteLoginEnds) loginEndState(ctx context.Context, entryId sidecar.Id) (*sidecar.MailLoginEndState, error) {
	scope, err := self.backend.mailScope(self.person)
	if err != nil {
		return nil, err
	}
	reply := &sidecarControlMailLoginEndReply{}
	params := &sidecarControlMailLoginParams{sidecarControlMailScope: *scope, EntryId: entryId}
	if err := self.backend.remote.call(ctx, sidecarControlMethodMailLoginEndState, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read how far the end of a login is through its daemon")
	}
	return reply.State, nil
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailRemoteLoginEnds) trashedLogins(ctx context.Context) ([]*sidecar.MailTrashedLogin, error) {
	scope, err := self.backend.mailScope(self.person)
	if err != nil {
		return nil, err
	}
	reply := &sidecarControlMailLoginTrashReply{}
	params := &sidecarControlMailLoginTrashParams{sidecarControlMailScope: *scope}
	if err := self.backend.remote.call(ctx, sidecarControlMethodMailLoginTrash, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read the logins in Trash through its daemon")
	}
	return reply.Logins, nil
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailRemoteLoginEnds) putBackLogin(ctx context.Context, entryId sidecar.Id) error {
	scope, err := self.backend.mailScope(self.person)
	if err != nil {
		return err
	}
	params := &sidecarControlMailLoginParams{sidecarControlMailScope: *scope, EntryId: entryId}
	err = self.backend.remote.call(ctx, sidecarControlMethodMailLoginPutBack, params, true, &sidecarControlMailLoginTrashReply{})
	return sidecarMailRemoteErr(err, "put a login back through its daemon")
}
