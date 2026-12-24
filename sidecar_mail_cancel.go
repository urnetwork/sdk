//go:build !ios_extension && !js

package sdk

// sidecar_mail_cancel.go -- mail to other people's addresses while it waits: a
// phone or a browser only queues it, and a computer of the member's that runs ur
// sends it. The screen a message is written on says so first where there is no
// such computer, and the person can take back what still waits (DESIGN-UI.md B12;
// the core's MailClient.OutsideSender and CancelSend).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/urnetwork/sidecar"
)

// A backend that takes back mail that waits and tells who sends it: both of this
// sdk's do.
type sidecarMailWaitingBackend interface {
	cancelSend(ctx context.Context, sendId sidecar.Id) (*sidecar.SmtpSendResult, error)
	outsideSender(ctx context.Context) (sidecar.MailOutsideSender, error)
	waitingSends(ctx context.Context) ([]*sidecar.MailWaitingSend, error)
}

var (
	_ sidecarMailWaitingBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailWaitingBackend = (*sidecarMailRemoteBackend)(nil)
)

// ur daemon's methods (sidecar.DaemonMethodMailCancelSend and its neighbors), which
// phones' builds, linking no daemon, cannot read.
const (
	sidecarControlMethodMailCancelSend    = "mail.cancel_send"
	sidecarControlMethodMailOutsideSender = "mail.outside_sender"
	sidecarControlMethodMailWaitingSends  = "mail.waiting_sends"
)

// mail.waiting_sends's reply, sidecar.DaemonMailWaitingSendsReply.
type sidecarControlMailWaitingSendsReply struct {
	Sends []*struct {
		SendId           sidecar.Id `json:"send_id"`
		From             string     `json:"from"`
		Recipients       []string   `json:"recipients"`
		Subject          string     `json:"subject"`
		CreateTimeMillis int64      `json:"create_time_ms"`
	} `json:"sends"`
}

// Whether the daemon is an older one, which has no such method.
func sidecarMailNoMethod(err error) bool {
	var refusal *sidecarControlError
	return errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound
}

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

// See sidecarMailWaitingBackend: the person's act in the app, so the call is a
// confirmed one.
func (self *sidecarMailRemoteBackend) cancelSend(ctx context.Context, sendId sidecar.Id) (*sidecar.SmtpSendResult, error) {
	var reply *sidecarControlMailSendResultReply
	params := &sidecarControlMailSendResultParams{Network: self.network(), SendId: &sendId}
	if err := self.remote.call(ctx, sidecarControlMethodMailCancelSend, params, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "take back a send through its daemon")
	}
	if reply == nil {
		return nil, nil
	}
	return reply.smtpSendResult(), nil
}

// See sidecarMailWaitingBackend. A computer with ur does not send to other people's
// addresses by itself: only one that can prove its mail does, so ur says who.
func (self *sidecarMailRemoteBackend) outsideSender(ctx context.Context) (sidecar.MailOutsideSender, error) {
	reply := &struct {
		Sender string `json:"sender"`
	}{}
	err := self.remote.call(ctx, sidecarControlMethodMailOutsideSender, &sidecarControlMailParams{Network: self.network()}, false, reply)
	if sidecarMailNoMethod(err) {
		return sidecar.MailOutsideSenderUnknown, nil
	}
	if err != nil {
		return sidecar.MailOutsideSenderUnknown, sidecarMailRemoteErr(err, "read who sends mail through its daemon")
	}
	return sidecar.MailOutsideSender(reply.Sender), nil
}

// See sidecarMailWaitingBackend.
func (self *sidecarMailRemoteBackend) waitingSends(ctx context.Context) ([]*sidecar.MailWaitingSend, error) {
	reply := &sidecarControlMailWaitingSendsReply{}
	err := self.remote.call(ctx, sidecarControlMethodMailWaitingSends, &sidecarControlMailParams{Network: self.network()}, false, reply)
	if sidecarMailNoMethod(err) {
		return nil, nil
	}
	if err != nil {
		return nil, sidecarMailRemoteErr(err, "read the mail that waits through its daemon")
	}
	sends := []*sidecar.MailWaitingSend{}
	for _, send := range reply.Sends {
		if send != nil {
			sends = append(sends, &sidecar.MailWaitingSend{SendId: send.SendId, From: send.From, Recipients: send.Recipients,
				Subject: send.Subject, CreateTime: time.UnixMilli(send.CreateTimeMillis)})
		}
	}
	return sends, nil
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
		sender, err := backend.outsideSender(ctx)
		return string(sender), err
	})
}
