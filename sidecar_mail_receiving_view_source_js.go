//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_mail_receiving_view_source_js.go -- receiving mail in this browser,
// over the core of ur.io's page Worker.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// The core's mail starts with the network's config, a moment after the page.
	// It is asked again each second.
	sidecarMailReceivingStartInterval = 1 * time.Second
	// The longest a read waits for it before the page says that it failed.
	sidecarMailReceivingStartTimeout = 30 * time.Second
)

type sidecarMailReceivingPageSource struct {
	owner *Sidecar
}

// Opens receiving mail in this browser.
func (self *Sidecar) OpenMailReceivingViewController(api *Api) *SidecarMailReceivingViewController {
	return newSidecarMailReceivingViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarMailReceivingPageSource{owner: self},
		defaultSidecarMailReceivingSettings(),
		defaultSidecarViewSettings(),
	)
}

// Runs use with the core's mail, again while there is none yet.
func (self *sidecarMailReceivingPageSource) with(ctx context.Context, use func(client *sidecar.MailClient) error) error {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	startCtx, cancel := context.WithTimeout(ctx, sidecarMailReceivingStartTimeout)
	defer cancel()
	for {
		client, err := core.StartMail()
		if err == nil {
			err = use(client)
		}
		if !errors.Is(err, sidecar.ErrSidecarNoIdentity) && !errors.Is(err, sidecar.ErrMailUnbound) || sidecarViewWait(startCtx, sidecarMailReceivingStartInterval) != nil {
			return sidecarMailReceivingCoreError(err)
		}
	}
}

func sidecarMailReceivingCoreError(err error) error {
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrSidecarStoreLocked):
		return &sidecarReadError{state: SidecarReadLocked}
	case errors.Is(err, sidecar.ErrMailReceiveNotAllowed), errors.Is(err, sidecar.ErrMailReceiveNetworkOff), errors.Is(err, sidecar.ErrMailOnReceiver):
		return errSidecarMailReceivingRefused
	case errors.As(err, &netErr):
		return &sidecarReadError{offline: true}
	}
	return err
}

func (self *sidecarMailReceivingPageSource) follow(ctx context.Context, changed func()) {
	for ctx.Err() == nil {
		self.with(ctx, func(client *sidecar.MailClient) error {
			client.FollowReceiving(ctx, changed)
			return nil
		})
		// the store is locked, or the mail has not started
		sidecarViewWait(ctx, sidecarMailReceivingStartInterval)
	}
}

func (self *sidecarMailReceivingPageSource) read(ctx context.Context) (reading *sidecarMailReceivingReading, err error) {
	err = self.with(ctx, func(client *sidecar.MailClient) error {
		receiving, err := client.Receiving(ctx)
		if err != nil {
			return err
		}
		receiver := &receiving.Receiver
		reading = &sidecarMailReceivingReading{
			networkOn:    receiving.NetworkEnabled,
			address:      receiving.Address,
			addressCount: int64(receiving.AddressCount),
			canReceive:   receiving.CanReceive,
			elsewhere:    receiving.Others == sidecar.MailOtherReceiversSome,
			receiverName: receiving.OtherName,
			takesTurns:   receiving.TakesTurns,
			running:      receiver.Running,
			serving:      receiver.Serving,
			problem:      sidecarMailReceiverProblem(receiver) != "",
			refused:      receiver.Refused,
			lapsed:       receiver.Lapsed,
		}
		if receiver.ApprovalId != nil {
			reading.approvalId = receiver.ApprovalId.String()
		}
		if !receiver.ApprovalEndTime.IsZero() {
			reading.endsAtMillis = receiver.ApprovalEndTime.UnixMilli()
		}
		if !receiver.ServeTime.IsZero() {
			reading.startsAtMillis = receiver.ServeTime.UnixMilli()
		}
		if core, _ := self.owner.viewBackends(); core != nil {
			if identity := core.Identity(); identity != nil {
				reading.deviceId = fmt.Sprintf("%x", identity.SidecarId.Bytes())
			}
		}
		return nil
	})
	return
}

func (self *sidecarMailReceivingPageSource) ask(ctx context.Context) error {
	return self.with(ctx, func(client *sidecar.MailClient) error {
		return client.ReceiveHere(ctx)
	})
}

// Where the log can't be told yet that this browser receives no more, it has
// stopped all the same, and the core tells it later.
func (self *sidecarMailReceivingPageSource) stop(ctx context.Context) error {
	return self.with(ctx, func(client *sidecar.MailClient) error {
		if err := client.Disable(ctx); err != nil && !client.DisabledHere() {
			return err
		}
		return nil
	})
}
