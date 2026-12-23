//go:build !ios_extension && !js

package sdk

// One held delivery with what its decision needs, for an app on the C ABI. An item crosses that ABI as JSON, which
// carries none of the SDK's evidence of what was shown, so those apps hold this handle and decide through it. An app
// that keeps the SDK's own item calls DecideDelivery with it.

import (
	"github.com/urnetwork/sidecar"
)

// A held delivery as it was read, and the decision on exactly that. Safe for concurrent use.
type SidecarDeliveryDecision struct {
	approvals *SidecarApprovals
	item      *SidecarApprovalItem
}

// The pending delivery of approvalId, read now within ReadTimeout on the caller's thread. Nil when it waits no more,
// could not be read, or takes no answer on this device.
func (self *SidecarApprovals) ReviewDelivery(approvalId *Id) *SidecarDeliveryDecision {
	review, err := traceWithReturn(func() *SidecarDeliveryDecision {
		if self == nil || approvalId == nil {
			return nil
		}
		pending := self.readPending()
		if pending == nil {
			return nil
		}
		for _, item := range pending.getAll() {
			// bindDeliveries leaves no evidence on an id that two rows share
			if item.ApprovalId != nil && sidecar.Id(item.ApprovalId.id) == sidecar.Id(approvalId.id) && item.delivery != nil {
				return &SidecarDeliveryDecision{approvals: self, item: item}
			}
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return review
}

// What to show the person.
func (self *SidecarDeliveryDecision) GetItem() *SidecarApprovalItem {
	return self.item
}

// Send anyway or Don't send, on the item GetItem showed. A delivery that changed since is refused.
func (self *SidecarDeliveryDecision) Decide(decision string, callback SidecarResultCallback) {
	self.approvals.DecideDelivery(self.item, decision, callback)
}
