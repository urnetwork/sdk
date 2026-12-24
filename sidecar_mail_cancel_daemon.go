//go:build !ios_extension && !js

package sdk

// sidecar_mail_cancel_daemon.go -- mail that waits, through ur's daemon
// (sidecar_mail_cancel.go). A browser reaches none.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

var _ sidecarMailWaitingBackend = (*sidecarMailRemoteBackend)(nil)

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
// addresses by itself: only one that can prove its mail does, so ur says who. One that sends
// here does with this app closed too, so it is a computer and not the app.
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
	if sender := sidecar.MailOutsideSender(reply.Sender); sender != sidecar.MailOutsideSenderHere {
		return sender, nil
	}
	return sidecar.MailOutsideSenderComputer, nil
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
