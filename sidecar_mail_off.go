//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_off.go -- mail off on this one device (DESIGN-UI.md B21,
// D-UI-140; sidecar DESIGN.md §15.5): the permission to receive has no end, so a
// person ends it here. Mail stays on for the network.

import (
	"context"
	"errors"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// A backend that turns mail off on its device: both of this sdk's do.
type sidecarMailOffBackend interface {
	turnOffMail(ctx context.Context) error
	otherReceivers(ctx context.Context) (sidecar.MailOtherReceivers, error)
}

var (
	_ sidecarMailOffBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailOffBackend = (*sidecarMailRemoteBackend)(nil)
)

// ur daemon's methods (sidecar.DaemonMethodMailDisable and its neighbor), which
// phones' builds, linking no daemon, cannot read.
const (
	sidecarControlMethodMailDisable        = "mail.disable"
	sidecarControlMethodMailOtherReceivers = "mail.other_receivers"
)

// See sidecarMailOffBackend. Where the log can't be told yet that this device
// receives no more, mail is off all the same, and the core tells it later.
func (self *sidecarMailCoreBackend) turnOffMail(ctx context.Context) error {
	if self.client == nil {
		return fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	if err := self.client.Disable(ctx); err != nil && !self.client.DisabledHere() {
		return err
	}
	return nil
}

// See sidecarMailOffBackend.
func (self *sidecarMailCoreBackend) otherReceivers(ctx context.Context) (sidecar.MailOtherReceivers, error) {
	if self.client == nil {
		return sidecar.MailOtherReceiversUnknown, fmt.Errorf("%w: no core mail", sidecar.ErrMailUnbound)
	}
	return self.client.OtherReceivers(ctx)
}

// See sidecarMailOffBackend: the person's act in the app, so the call is a
// confirmed one, on a session of its own, since the daemon's write may wait for a
// key's log. An absent reply never confirms it.
func (self *sidecarMailRemoteBackend) turnOffMail(ctx context.Context) error {
	var reply *struct {
		PermissionStands bool `json:"permission_stands"`
	}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailDisable, &sidecarControlMailParams{Network: self.network()}, true, &reply); err != nil {
		return sidecarMailRemoteErr(err, "turn mail off through its daemon")
	}
	if reply == nil {
		return errSidecarMailReadEmpty
	}
	return nil
}

// Whether the daemon is an older one, which has no such method.
func sidecarMailNoMethod(err error) bool {
	var refusal *sidecarControlError
	return errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound
}

// See sidecarMailOffBackend.
func (self *sidecarMailRemoteBackend) otherReceivers(ctx context.Context) (sidecar.MailOtherReceivers, error) {
	reply := &struct {
		Others string `json:"others"`
	}{}
	err := self.remote.call(ctx, sidecarControlMethodMailOtherReceivers, &sidecarControlMailParams{Network: self.network()}, false, reply)
	if sidecarMailNoMethod(err) {
		return sidecar.MailOtherReceiversUnknown, nil
	}
	if err != nil {
		return sidecar.MailOtherReceiversUnknown, sidecarMailRemoteErr(err, "read who receives mail through its daemon")
	}
	return sidecar.MailOtherReceivers(reply.Others), nil
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) turnOffMailHere(ctx context.Context) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		backend, ok := mail.backend.(sidecarMailOffBackend)
		if !ok {
			return false, errSidecarMailUnavailable
		}
		return true, backend.turnOffMail(ctx)
	})
	return err
}

// See sidecarMailRecordsSource.
func (self *sidecarMailOwnerSource) readOtherReceivers(ctx context.Context) (string, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (string, error) {
		backend, ok := mail.backend.(sidecarMailOffBackend)
		if !ok {
			return SidecarMailOthersUnknown, nil
		}
		others, err := backend.otherReceivers(ctx)
		if err != nil {
			return SidecarMailOthersUnknown, err
		}
		switch others {
		case sidecar.MailOtherReceiversSome:
			return SidecarMailOthersReceive, nil
		case sidecar.MailOtherReceiversNone:
			return SidecarMailOthersNone, nil
		}
		return SidecarMailOthersUnknown, nil
	})
}
