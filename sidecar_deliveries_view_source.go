//go:build !ios_extension && !js

package sdk

// sidecar_deliveries_view_source.go -- the held deliveries among this device's
// approvals.

import (
	"context"
	"errors"
	"time"
)

type sidecarDeliveriesCoreSource struct {
	sidecarViewMember
	approvals *SidecarApprovals
}

func newSidecarDeliveriesSource(owner *Sidecar, api *Api) sidecarDeliveriesSource {
	return &sidecarDeliveriesCoreSource{sidecarViewMember: newSidecarViewMember(owner, api), approvals: owner.GetApprovals()}
}

func (self *sidecarDeliveriesCoreSource) deliveries(ctx context.Context) ([]*sidecarHeldDelivery, error) {
	items := self.approvals.GetPending()
	if items == nil {
		return nil, errors.New("the approvals could not be read")
	}
	return sidecarHeldDeliveriesOf(items.getAll()), nil
}

// The deliveries among items that this device may answer, each with the whole of
// what it says.
func sidecarHeldDeliveriesOf(items []*SidecarApprovalItem) []*sidecarHeldDelivery {
	deliveries := []*sidecarHeldDelivery{}
	for _, item := range items {
		if item == nil || item.Action != sidecarDeliveryReview || item.ReviewRunId == nil || item.ApprovalId == nil ||
			sidecarShownText(item.Text) != item.Text {
			continue
		}
		deliveries = append(deliveries, &sidecarHeldDelivery{
			key: item.ApprovalId.IdStr, runId: item.ReviewRunId.IdStr, text: item.Text, review: item.DeliveryReview, raisedAt: time.UnixMilli(item.RaisedMillis),
			canSend: item.Decisions.Contains(SidecarDecisionApprove), canRefuse: item.Decisions.Contains(SidecarDecisionDeny), item: item,
		})
	}
	return deliveries
}

// Whether no message that a run would send waits for the person in pending. What isn't read whole is no word for none.
func sidecarNoDeliveryHeld(pending *SidecarApprovalList) bool {
	return pending != nil && pending.requestsErr == nil && len(sidecarHeldDeliveriesOf(pending.getAll())) == 0
}

type sidecarNoDeliveryHeldFollower struct {
	told func(none bool)
}

func (self *sidecarNoDeliveryHeldFollower) ApprovalsChanged(pending *SidecarApprovalList) {
	self.told(sidecarNoDeliveryHeld(pending))
}

// Tells whether none waits, on any goroutine, once the approvals are read and at each change, until the answer closes.
func (self *Sidecar) watchNoDeliveryHeld(told func(none bool)) Sub {
	return self.GetApprovals().AddPendingListener(&sidecarNoDeliveryHeldFollower{told: told})
}

type sidecarDeliveriesFollower struct {
	changed func()
}

func (self *sidecarDeliveriesFollower) ApprovalsChanged(pending *SidecarApprovalList) {
	self.changed()
}

func (self *sidecarDeliveriesCoreSource) follow(changed func()) Sub {
	return self.approvals.AddPendingListener(&sidecarDeliveriesFollower{changed: changed})
}

// Answers the request that was shown. The approvals compare it with the request
// as it is now, and refuse one that differs in anything.
func (self *sidecarDeliveriesCoreSource) decide(ctx context.Context, delivery *sidecarHeldDelivery, send bool) error {
	item, ok := delivery.item.(*SidecarApprovalItem)
	if !ok {
		return errSidecarDeliveryGone
	}
	decision := SidecarDecisionDeny
	if send {
		decision = SidecarDecisionApprove
	}
	return self.approvals.decideDeliveryWithCtx(ctx, item, decision)
}
