//go:build !ios_extension && !js

package sdk

// sidecar_approvals_shown.go -- a decision on the very item a person was shown.
// Decide names an item by its id alone, and looks the id up among the authority
// items and the access requests. decideShown names where the item came from and
// everything that was shown of it, and refuses another. A request's hash is part
// of that, and goes on to the signature, so a request that changes after this
// comparison is refused there.

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/urnetwork/sidecar"
)

// Whether two reads of an item show a person the same. The cleanup's list is
// left out: the core keeps the one it showed, and signs no other. So is what the
// request says of its device, which nobody has checked: an approval rests on the
// number that was compared, and a name that came later changes none of it.
func sidecarApprovalSameShown(shown *SidecarApprovalItem, now *SidecarApprovalItem) bool {
	a, b := *shown, *now
	a.Cleanup, b.Cleanup = nil, nil
	// a delivery's proof is compared by itself (matches)
	a.delivery, b.delivery = nil, nil
	for _, item := range []*SidecarApprovalItem{&a, &b} {
		item.ClaimedDeviceName, item.ClaimedMemberEmail, item.ClaimedMemberMine = "", "", false
		// the person's choice, which is no part of what was asked
		item.accessUntilMillis = 0
		// the request is the same one, and the core refuses its approval by itself
		item.Retired = false
	}
	return reflect.DeepEqual(&a, &b)
}

// Decides shown as Decide does: selected are the indexes of a calendar write's
// events that go, nil for the whole. Its accessUntilMillis goes with it.
func (self *SidecarApprovals) decideShown(ctx context.Context, shown *SidecarApprovalItem, decision string, selected []uint32) *SidecarResult {
	if shown == nil || shown.ApprovalId == nil {
		return sidecarApprovalsResultOf("", errSidecarApprovalsArgument)
	}
	var delivery *sidecarDeliveryCard
	if shown.Action == sidecarDeliveryReview {
		if shown.delivery == nil || !shown.delivery.matches(shown, decision, self) {
			return sidecarApprovalsResultOf("", errSidecarApprovalDecision)
		}
		card := *shown.delivery
		card.issued = nil
		delivery = &card
	}
	value, err := self.decideItem(ctx, sidecar.Id(shown.ApprovalId.id), decision, selected, delivery, func(item *SidecarApprovalItem) error {
		if !sidecarApprovalSameShown(shown, item) {
			// what was shown waits no more
			return errSidecarApprovalUnknown
		}
		// the end that the person chose goes with what they were shown
		item.accessUntilMillis = shown.accessUntilMillis
		return nil
	})
	return sidecarApprovalsResultIn(ctx, value, err)
}

// Decides the one pending item of id that check takes; delivery is the card a
// delivery's review was shown as, nil for any other item.
func (self *SidecarApprovals) decideItem(
	ctx context.Context,
	id sidecar.Id,
	decision string,
	selected []uint32,
	delivery *sidecarDeliveryCard,
	check func(item *SidecarApprovalItem) error,
) (value string, err error) {
	if err := self.callErr(); err != nil {
		return "", err
	}
	if !self.claim(id) {
		return "", errSidecarApprovalDecided
	}
	decided := false
	defer func() {
		self.release(id, decided)
		self.wakeListeners()
	}()
	item, err := self.pendingItem(ctx, id)
	if err == nil {
		err = check(item)
	}
	if err != nil {
		return "", err
	}
	if delivery != nil || item.Action == sidecarDeliveryReview {
		if selected != nil || delivery == nil || !delivery.matches(item, decision, self) {
			return "", errSidecarApprovalDecision
		}
	}
	if item.Decisions == nil || !item.Decisions.Contains(decision) {
		return "", errSidecarApprovalDecision
	}
	if selected != nil {
		// a selection is a calendar write's, each index one of its cards
		if item.Calendar == nil || item.Calendar.Events == nil {
			return "", errSidecarApprovalEvents
		}
		if slices.ContainsFunc(selected, func(index uint32) bool { return int64(item.Calendar.Events.Len()) <= int64(index) }) {
			return "", errSidecarApprovalEvents
		}
	}
	value, err = self.backend.decide(ctx, item, decision, selected, self.signer)
	// a statement signed and kept is a decision made, whatever its post's answer
	decided = err == nil || errors.Is(err, sidecar.ErrSidecarActPending)
	return value, err
}

// The one item of id that waits now. Two of an id are never a choice.
func (self *SidecarApprovals) pendingItem(ctx context.Context, id sidecar.Id) (*SidecarApprovalItem, error) {
	pending, err := self.backend.pending(ctx, false)
	if err != nil {
		return nil, err
	}
	var item *SidecarApprovalItem
	for _, each := range pending.items {
		if each.ApprovalId != nil && sidecar.Id(each.ApprovalId.id) == id {
			if item != nil {
				return nil, errSidecarApprovalUnknown
			}
			item = each
		}
	}
	if item == nil {
		return nil, errSidecarApprovalUnknown
	}
	return item, nil
}

// Whether this Sidecar decided the item of id.
func (self *SidecarApprovals) isDecided(id sidecar.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Contains(self.decided, id)
}
