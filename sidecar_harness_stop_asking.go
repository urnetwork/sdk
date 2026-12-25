//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_harness_stop_asking.go -- "Stop asking in this session" for a run on another device of the person's or in their
// enclave, over a link opened for it alone.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Tells the run of card, which its device or enclave has open, by the request that card is. A link that isn't there has a
// SidecarThreadLink* value as the error's id. Told twice, it is done once, so a lost answer costs nothing.
func (self *sidecarHarnessCaller) stopAskingAway(ctx context.Context, card *sidecarAgentApprovalCard) error {
	name := SidecarHarnessDevice + ":" + card.detail.DeviceId
	if row, err := self.rosterRow(ctx, name); err == nil {
		// an enclave has a name of its own there
		name = row.Id
	}
	failed := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if sidecarHarnessErrorIs(err, sidecar.ErrHarnessStopAskingOutdated) {
			return &sidecarReadError{id: SidecarThreadLinkOlder, cause: err}
		}
		return &sidecarReadError{id: self.threadLinkErrorId(ctx, name, card.agentId, card.runId, err), cause: err}
	}
	life, stop := context.WithCancel(self.ctx)
	defer stop()
	view := &sidecarManagedHarness{name: name, life: life, stop: stop, member: self.member}
	reply, err := self.open(ctx, view, "manage", nil)
	if err != nil {
		return failed(err)
	}
	view.handle = reply.View
	defer self.call(self.ctx, view, "unmanage", nil)
	if _, err = self.call(ctx, view, sidecar.HarnessRemoteStopAsking, &sidecar.HarnessStopAskingCall{Approval: card.detail.ApprovalId}); err == nil {
		return nil
	}
	if sidecarHarnessErrorIs(err, sidecar.ErrHarnessRpcRefused) && !errors.Is(err, context.Canceled) {
		// it answered: the run isn't open there, or asks this no more
		return &sidecarReadError{cause: err}
	}
	return failed(err)
}
