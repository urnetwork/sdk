//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_cancel.go -- mail to other people's addresses while it waits: an
// app that can prove its mail sends it while it is open, and one that can't only
// queues it for a computer of the member's that runs ur. The screen a message is
// written on says so first where there is no such computer, and the person can take
// back what still waits (DESIGN-UI.md B12; the core's MailClient.OutsideSender and
// CancelSend).

import (
	"context"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// A backend that takes back mail that waits and tells who sends it: both of this
// sdk's do, the core's own and ur's daemon's (sidecar_mail_cancel_daemon.go).
type sidecarMailWaitingBackend interface {
	cancelSend(ctx context.Context, sendId sidecar.Id) (*sidecar.SmtpSendResult, error)
	outsideSender(ctx context.Context) (sidecar.MailOutsideSender, error)
	waitingSends(ctx context.Context) ([]*sidecar.MailWaitingSend, error)
}

var _ sidecarMailWaitingBackend = (*sidecarMailCoreBackend)(nil)

// See sidecarMailWaitingBackend.
func (self *sidecarMailCoreBackend) cancelSend(ctx context.Context, sendId sidecar.Id) (*sidecar.SmtpSendResult, error) {
	if self.client == nil {
		return nil, fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	return self.client.CancelSend(ctx, sendId)
}

// See sidecarMailWaitingBackend.
func (self *sidecarMailCoreBackend) outsideSender(ctx context.Context) (sidecar.MailOutsideSender, error) {
	if self.client == nil {
		return sidecar.MailOutsideSenderUnknown, fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	return self.client.OutsideSender(ctx)
}

// See sidecarMailWaitingBackend.
func (self *sidecarMailCoreBackend) waitingSends(ctx context.Context) ([]*sidecar.MailWaitingSend, error) {
	if self.client == nil {
		return nil, fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	return self.client.WaitingSends(ctx)
}

// See sidecarMailOutboxSource.
func (self *sidecarMailOwnerSource) readWaiting(ctx context.Context) ([]*sidecarDeskWaiting, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskWaiting, error) {
		backend, ok := mail.backend.(sidecarMailWaitingBackend)
		if !ok {
			return nil, nil
		}
		sends, err := backend.waitingSends(ctx)
		if err != nil {
			return nil, err
		}
		waiting := []*sidecarDeskWaiting{}
		for _, send := range sends {
			waiting = append(waiting, &sidecarDeskWaiting{sendId: send.SendId.String(), from: send.From, recipients: send.Recipients, subject: send.Subject})
		}
		return waiting, nil
	})
}

// See sidecarMailOutboxSource.
func (self *sidecarMailOwnerSource) cancelSend(ctx context.Context, sendId string) ([]*sidecarDeskOutcome, error) {
	id, err := sidecar.ParseId(sendId)
	if err != nil {
		return nil, &sidecarReadError{id: sidecarMailCodeInvalid}
	}
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskOutcome, error) {
		backend, ok := mail.backend.(sidecarMailWaitingBackend)
		if !ok {
			return nil, sidecar.ErrMailSendUnavailable
		}
		result, err := backend.cancelSend(ctx, id)
		if err != nil {
			return nil, err
		}
		if result == nil {
			return nil, errSidecarMailSendEmpty
		}
		return sidecarDeskOutcomesOf(result), nil
	})
}

// See sidecarMailComposeSource.
func (self *sidecarMailOwnerSource) outsideSender(ctx context.Context) (string, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (string, error) {
		backend, ok := mail.backend.(sidecarMailWaitingBackend)
		if !ok {
			return sidecarMailSenderUnknown, nil
		}
		return sidecarMailSenderOf(ctx, mail.backend, backend)
	})
}

// Who sends mail outside the network, a sidecarMailSender* value: nobody that is
// known while mail is off for the whole network, whichever device could.
func sidecarMailSenderOf(ctx context.Context, mail sidecarMailBackend, backend sidecarMailWaitingBackend) (string, error) {
	sender, err := backend.outsideSender(ctx)
	if err != nil {
		return sidecarMailSenderUnknown, err
	}
	if reader, ok := mail.(sidecarMailStatusBackend); ok {
		if status, err := reader.status(ctx); err == nil && status != nil && status.TurnedOff {
			return sidecarMailSenderUnknown, nil
		}
	}
	return string(sender), nil
}
