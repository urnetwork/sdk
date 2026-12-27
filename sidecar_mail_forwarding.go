//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_forwarding.go -- what the page Forwarding
// (sidecar_mail_forwarding_view_controller.go) reads and changes of this Sidecar's
// mail, on this device's own mail client or through ur daemon's mail.forward. The
// core holds every rule (sidecar's mail_forward_manage.go and
// mail_forward_address.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Why forwarding refused what the person asked (SidecarMailTask.ErrorId). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// not one address outside the network, or one at the network's own domain
	SidecarMailErrorForwardAddress = "MAIL_FORWARD_ADDRESS"
	// not the code that was sent
	SidecarMailErrorForwardCode = "MAIL_FORWARD_CODE"
	// no code waits: it is too old, was wrong too often, or was sent from another
	// device
	SidecarMailErrorForwardNoCode = "MAIL_FORWARD_NO_CODE"
	// an address or a category chosen is not the person's any more
	SidecarMailErrorForwardSource = "MAIL_FORWARD_SOURCE"
	// the code did not leave: the network can't send mail outside it now
	SidecarMailErrorForwardNotSent = "MAIL_FORWARD_NOT_SENT"
)

// How forwarding stands (SidecarMailForwardingSnapshot.StateId and
// SidecarMailToolsSnapshot.ForwardingId). Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarMailForwardingOff = "off"
	SidecarMailForwardingOn  = "on"
	// an address is confirmed, and nothing goes to it until it confirms a new code
	SidecarMailForwardingPaused = "paused"
)

// Forwarding (sidecar_mail_forwarding_view_controller.go) for the member signed in
// to api. Close it with the screen.
func (self *Sidecar) OpenMailForwardingViewController(api *Api) *SidecarMailForwardingViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailForwardingViewController(self.ctx, source, desk, defaultSidecarMailForwardingSettings())
}

// What both backends do with a mailbox's forwarding.
type sidecarMailForwardingBackend interface {
	forwardRequest(ctx context.Context, request *sidecar.MailForwardRequest) (*sidecar.MailForwardResult, error)
}

func (self *sidecarMailCoreBackend) forwardRequest(ctx context.Context, request *sidecar.MailForwardRequest) (*sidecar.MailForwardResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.ForwardRequest(sidecarMailPersonActs(ctx), request)
}

// The person's act in the app, so the call is a confirmed one.
func (self *sidecarMailRemoteBackend) forwardRequest(ctx context.Context, request *sidecar.MailForwardRequest) (*sidecar.MailForwardResult, error) {
	var reply *sidecar.MailForwardResult
	request.Network = self.network()
	if err := self.remote.call(ctx, "mail.forward", request, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "forward mail through its daemon")
	}
	if reply != nil && reply.ApprovalId != nil {
		return nil, &sidecar.ApprovalPendingError{ApprovalId: *reply.ApprovalId}
	}
	return reply, nil
}

func (self *SidecarMail) forwardRequest(ctx context.Context, request *sidecar.MailForwardRequest) (*sidecar.MailForwardResult, error) {
	if err := self.callErr(); err != nil {
		return nil, err
	}
	backend, ok := self.backend.(sidecarMailForwardingBackend)
	if !ok {
		return nil, errSidecarMailUnavailable
	}
	reply, err := backend.forwardRequest(ctx, request)
	if err != nil {
		return nil, err
	}
	if reply == nil {
		return nil, errSidecarMailReadEmpty
	}
	return reply, nil
}

// See sidecarMailForwardingSource.
func (self *sidecarMailOwnerSource) readForwarding(ctx context.Context) (*sidecar.MailForwardStatus, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecar.MailForwardStatus, error) {
		reply, err := mail.forwardRequest(ctx, &sidecar.MailForwardRequest{Action: sidecar.MailForwardActionRead})
		if err != nil {
			return nil, err
		}
		if !sidecarMailForwardingTold(reply.Forward) {
			return nil, errSidecarMailReadEmpty
		}
		return reply.Forward, nil
	})
}

// See sidecarMailForwardingSource.
func (self *sidecarMailOwnerSource) changeForwarding(ctx context.Context, request *sidecar.MailForwardRequest) (*sidecar.MailForwardStatus, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecar.MailForwardStatus, error) {
		reply, err := mail.forwardRequest(ctx, request)
		if err != nil {
			return nil, err
		}
		if !sidecarMailForwardingTold(reply.Forward) {
			// it was done, and what stands is read again
			return nil, nil
		}
		return reply.Forward, nil
	})
}

// See sidecarMailToolsSource.
func (self *sidecarMailOwnerSource) readForwardingState(ctx context.Context) (string, error) {
	status, err := self.readForwarding(ctx)
	if err != nil {
		return "", err
	}
	return sidecarMailForwardingStateOf(status), nil
}

func sidecarMailForwardingStateOf(status *sidecar.MailForwardStatus) string {
	switch {
	case status.Address == "":
		return SidecarMailForwardingOff
	case status.Pause != sidecar.MailForwardRuns:
		return SidecarMailForwardingPaused
	}
	return SidecarMailForwardingOn
}

// Whether what stands can be shown: each source has an address, and a category its
// label.
func sidecarMailForwardingTold(status *sidecar.MailForwardStatus) bool {
	if status == nil || status.DayCount < 0 || status.DayLeftCount < 0 || status.DayMaxCount < 0 {
		return false
	}
	for _, source := range status.Sources {
		if source == nil || source.Address == "" || (source.Kind == sidecar.MailForwardSourceCategory) != (source.Label != "") {
			return false
		}
	}
	return status.Code == nil || status.Code.Address != "" && 0 < status.Code.TriesLeft
}
