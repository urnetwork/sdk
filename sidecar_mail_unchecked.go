//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_unchecked.go -- what removed devices had deleted of the person's
// logins and mail and nobody can check (DESIGN-UI.md D-UI-102, D-UI-73), from the
// core in this process, a paired receiver's vault behind it, or ur daemon
// (sidecar_mail_unchecked_remote.go). All of it is still there. The core lists it and
// does the whole of an answer; nothing of it is done here.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// What lists and answers it where the vault is.
type sidecarMailUncheckedBackend interface {
	uncheckedDeletions(ctx context.Context) ([]*sidecar.MailUncheckedReview, error)
	// The person's own answer about one device, for what review names alone. Without
	// an answer a part may be done.
	answerUnchecked(ctx context.Context, sidecarId sidecar.Id, answer sidecar.MailUncheckedAnswer, review string) (*sidecar.MailUncheckedAnswered, error)
}

// What removed devices had deleted (sidecar_mail_unchecked_view_controller.go), for the
// member signed in to api. Close it with the screen.
func (self *Sidecar) OpenRemovedDeletionsViewController(api *Api) *SidecarRemovedDeletionsViewController {
	_, source := self.mailDeskOf(api)
	return newSidecarRemovedDeletionsViewController(self.ctx, source, source, defaultSidecarViewSettings())
}

// See sidecarMailUncheckedBackend.
func (self *sidecarMailCoreBackend) uncheckedDeletions(ctx context.Context) ([]*sidecar.MailUncheckedReview, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.UncheckedDeletions(ctx)
}

// See sidecarMailUncheckedBackend. The person's press on the screen, after the app had
// them unlock the device for a delete, is the confirmation.
func (self *sidecarMailCoreBackend) answerUnchecked(ctx context.Context, sidecarId sidecar.Id, answer sidecar.MailUncheckedAnswer, review string) (*sidecar.MailUncheckedAnswered, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.AnswerUncheckedDeletions(ctx, &sidecar.MailUncheckedAnswerArgs{SidecarId: sidecarId, Answer: answer, Review: review, Confirmed: true})
}

// See sidecarRemovedDeletionsSource.
func (self *sidecarMailOwnerSource) readUnchecked(ctx context.Context) ([]*sidecar.MailUncheckedReview, error) {
	reviews, err := sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecar.MailUncheckedReview, error) {
		backend, err := self.unchecked(mail)
		if err != nil {
			return nil, err
		}
		return backend.uncheckedDeletions(ctx)
	})
	if sidecarMailErrorIdOf(err) == SidecarMailErrorNoMail {
		// no mail on this device, and so no logins to ask about
		err = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarMailErrorNoMail, cause: err}
	}
	return reviews, err
}

// See sidecarRemovedDeletionsSource.
func (self *sidecarMailOwnerSource) answerUnchecked(ctx context.Context, sidecarId string, answer sidecar.MailUncheckedAnswer, review string) (*sidecar.MailUncheckedAnswered, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	id, err := sidecar.ParseId(sidecarId)
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	backend, err := self.unchecked(mail)
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, sidecarMailLoginEndTimeout)
	defer cancel()
	answered, err := backend.answerUnchecked(callCtx, id, answer, review)
	if answer == sidecar.MailUncheckedDelete {
		// a part of it may be gone, whatever came of the rest
		mail.Book().change()
	}
	switch {
	case errors.Is(err, sidecar.ErrMailUncheckedChanged):
		return nil, &sidecarMailRefusal{code: SidecarUnlockChanged, cause: err}
	case err != nil:
		return nil, sidecarMailRefusalOf(err)
	case answered == nil:
		return nil, sidecarMailRefusalOf(errSidecarMailReadEmpty)
	}
	return answered, nil
}
