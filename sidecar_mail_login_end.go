//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_login_end.go -- the end of a login and Trash (DESIGN-UI.md UI-157),
// from the core in this process, a paired receiver's vault behind it, or ur daemon
// (sidecar_mail_login_end_remote.go). The core does the whole act and holds what
// each step came to; nothing of it is done here.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// The longest the end of a login is waited for: the core's own 3 minutes for the
// act, and before it ur's 2 minutes for the person to unlock the computer.
const sidecarMailLoginEndTimeout = 6 * time.Minute

// What ends logins where the vault is.
type sidecarMailLoginEndBackend interface {
	reviewLoginEnd(ctx context.Context, entryId sidecar.Id) (*sidecar.MailLoginEndReview, error)
	// The steps come with an error too, where any was made. Without an answer the
	// act may go on.
	endLogin(ctx context.Context, entryId sidecar.Id, review string) (*sidecar.MailLoginEndState, error)
	loginEndState(ctx context.Context, entryId sidecar.Id) (*sidecar.MailLoginEndState, error)
	trashedLogins(ctx context.Context) ([]*sidecar.MailTrashedLogin, error)
	putBackLogin(ctx context.Context, entryId sidecar.Id) error
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailCoreBackend) reviewLoginEnd(ctx context.Context, entryId sidecar.Id) (*sidecar.MailLoginEndReview, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.ReviewLoginEnd(ctx, entryId)
}

// See sidecarMailLoginEndBackend. The person's tap on the sheet, after the app had
// them unlock the device for it, is the confirmation.
func (self *sidecarMailCoreBackend) endLogin(ctx context.Context, entryId sidecar.Id, review string) (*sidecar.MailLoginEndState, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.EndLogin(ctx, entryId, &sidecar.MailLoginEndArgs{Review: review, Confirmed: true})
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailCoreBackend) loginEndState(ctx context.Context, entryId sidecar.Id) (*sidecar.MailLoginEndState, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.LoginEndState(ctx, entryId)
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailCoreBackend) trashedLogins(ctx context.Context) ([]*sidecar.MailTrashedLogin, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.TrashedVaultEntries(ctx)
}

// See sidecarMailLoginEndBackend.
func (self *sidecarMailCoreBackend) putBackLogin(ctx context.Context, entryId sidecar.Id) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	return self.client.PutBackVaultEntry(ctx, entryId)
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) reviewLoginEnd(ctx context.Context, entryId string) (*sidecar.MailLoginEndReview, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecar.MailLoginEndReview, error) {
		id, backend, err := self.loginEndOf(mail, entryId)
		if err != nil {
			return nil, err
		}
		review, err := backend.reviewLoginEnd(ctx, id)
		if err == nil && (review == nil || review.EntryId != id) {
			// another login's end is not shown for this one
			err = errSidecarMailReadEmpty
		}
		if err != nil {
			return nil, err
		}
		return review, nil
	})
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) loginEndState(ctx context.Context, entryId string) (*sidecar.MailLoginEndState, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecar.MailLoginEndState, error) {
		id, backend, err := self.loginEndOf(mail, entryId)
		if err != nil {
			return nil, err
		}
		state, err := backend.loginEndState(ctx, id)
		if err == nil && state == nil {
			err = errSidecarMailReadEmpty
		}
		return state, err
	})
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) endLogin(ctx context.Context, entryId string, review string) (*sidecar.MailLoginEndState, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	id, backend, err := self.loginEndOf(mail, entryId)
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, sidecarMailLoginEndTimeout)
	defer cancel()
	state, err := backend.endLogin(callCtx, id, review)
	// a step of it may be done, whatever came of the rest
	mail.Book().change()
	switch {
	case errors.Is(err, sidecar.ErrMailLoginEndChanged):
		return nil, &sidecarMailRefusal{code: SidecarUnlockChanged, cause: err}
	case err != nil:
		return state, sidecarMailRefusalOf(err)
	case state == nil:
		return nil, sidecarMailRefusalOf(errSidecarMailReadEmpty)
	}
	return state, nil
}

// See sidecarMailCategorySource.
func (self *sidecarMailOwnerSource) putBackLogin(ctx context.Context, entryId string) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		id, backend, err := self.loginEndOf(mail, entryId)
		if err != nil {
			return false, err
		}
		return true, backend.putBackLogin(ctx, id)
	})
	return err
}

// The logins in Trash, for the book. None where they can't be read: ur of an older
// version has no Trash, and the logins themselves say what is wrong with the vault.
func (self *sidecarMailOwnerSource) readTrash(ctx context.Context, mail *SidecarMail) []*sidecarDeskTrashed {
	backend, err := self.loginEnds(mail)
	if err != nil {
		return nil
	}
	logins, err := backend.trashedLogins(ctx)
	if err != nil {
		return nil
	}
	trash := []*sidecarDeskTrashed{}
	for _, login := range logins {
		if login != nil {
			trash = append(trash, &sidecarDeskTrashed{
				entryId: login.EntryId.String(), name: login.Name, address: login.Address, endsMillis: login.EndsMillis,
			})
		}
	}
	return trash
}

// The login with entryId, and what can end it.
func (self *sidecarMailOwnerSource) loginEndOf(mail *SidecarMail, entryId string) (sidecar.Id, sidecarMailLoginEndBackend, error) {
	id, err := sidecar.ParseId(entryId)
	if err != nil {
		return sidecar.Id{}, nil, err
	}
	backend, err := self.loginEnds(mail)
	return id, backend, err
}
