//go:build !ios_extension && !js

package sdk

// sidecar_approvals_shown.go -- a decision on the very item a person was shown.
// Decide names an item by its id alone, and looks the id up among the authority
// items and the access requests. decideShown names where the item came from and
// everything that was shown of it, and refuses another. A request's hash is part
// of that, and goes on to the signature, so a request that changes after this
// comparison is refused there.

import (
	"bytes"
	"context"
	"encoding/hex"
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
		// which files the person has seen, which the decision looks at by itself (filesShownOf)
		item.Files = item.Files.unseen()
		// which browsers it signs out goes with the decision, and the core compares it with those of now
		item.signsOut = nil
		// only what is shown asks api for it, and a revoke shows its plan, which says it anew
		item.SignOutHintId = SidecarSignOutHintNone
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
	if shown.source == sidecarApprovalSourceAuthority {
		ctx = sidecar.WithSignsOutShown(ctx, shown.signsOut.Ids())
	}
	decided, err := self.decideItem(ctx, sidecar.Id(shown.ApprovalId.id), decision, selected, delivery, func(item *SidecarApprovalItem) error {
		if !sidecarApprovalSameShown(shown, item) {
			// what was shown waits no more
			return errSidecarApprovalUnknown
		}
		// the end that the person chose goes with what they were shown
		item.accessUntilMillis = shown.accessUntilMillis
		return nil
	})
	return decided.resultIn(ctx, err)
}

// What a decision answers: its result's Value, and what it did and what waits
// for others' signatures, in words, "" where it is only made.
type sidecarApprovalDecided struct {
	value string
	text  string
}

// The result of a decision's call with ctx.
func (self sidecarApprovalDecided) resultIn(ctx context.Context, err error) *SidecarResult {
	result := sidecarApprovalsResultIn(ctx, self.value, err)
	if result.Ok && self.text != "" {
		result.Message = self.text
	}
	return result
}

// Decides the one pending item of id that check takes; delivery is the card a
// delivery's review was shown as, nil for any other item. An approval of a
// message that names files needs each of them shown first (filesShownOf).
func (self *SidecarApprovals) decideItem(
	ctx context.Context,
	id sidecar.Id,
	decision string,
	selected []uint32,
	delivery *sidecarDeliveryCard,
	check func(item *SidecarApprovalItem) error,
) (sidecarApprovalDecided, error) {
	none := sidecarApprovalDecided{}
	if err := self.callErr(); err != nil {
		return none, err
	}
	if !self.claim(id) {
		return none, errSidecarApprovalDecided
	}
	decided := false
	defer func() {
		self.release(id, decided)
		self.wakeListeners()
	}()
	item, items, err := self.pendingItem(ctx, id)
	if err == nil {
		err = check(item)
	}
	if err != nil {
		return none, err
	}
	if delivery != nil || item.Action == sidecarDeliveryReview {
		if selected != nil || delivery == nil || !delivery.matches(item, decision, self) {
			return none, errSidecarApprovalDecision
		}
	}
	if item.Decisions == nil || !item.Decisions.Contains(decision) {
		return none, errSidecarApprovalDecision
	}
	if item.MailSession && selected != nil {
		if decision != SidecarDecisionApprove || !slices.Equal(selected, []uint32{0}) {
			return none, errSidecarApprovalEvents
		}
	} else if selected != nil {
		// A calendar selection names its event cards.
		if item.Calendar == nil || item.Calendar.Events == nil {
			return none, errSidecarApprovalEvents
		}
		if slices.ContainsFunc(selected, func(index uint32) bool { return int64(item.Calendar.Events.Len()) <= int64(index) }) {
			return none, errSidecarApprovalEvents
		}
	}
	if decision == SidecarDecisionApprove {
		if item.filesShown, err = self.filesShownOf(id, item); err != nil {
			return none, err
		}
	}
	value, err := self.backend.decide(ctx, item, decision, selected, self.signer)
	// a statement signed and kept is a decision made, whatever its post's answer
	decided = err == nil || errors.Is(err, sidecar.ErrSidecarActPending)
	if err == nil && decision == SidecarDecisionRevoke && item.source == sidecarApprovalSourceAuthority && item.SidecarId != nil {
		// an AdminSet member's device is revoked once others signed too
		waiting := self.waitingProposal(ctx, func(waiting *SidecarApprovalItem) bool {
			return waiting.SidecarId != nil && waiting.SidecarId.id == item.SidecarId.id &&
				// one that waited before this answer is another act about the device, as an earlier revocation of it
				!slices.ContainsFunc(items, func(before *SidecarApprovalItem) bool {
					return before.Kind == SidecarApprovalKindProposal && bytes.Equal(before.ProposalId, waiting.ProposalId)
				})
		})
		if waiting != nil {
			return sidecarApprovalDecided{value: sidecarAuthorityPendingPrefix + hex.EncodeToString(waiting.ProposalId), text: waiting.Text}, nil
		}
	}
	return sidecarApprovalDecided{value: value, text: item.decidedText}, err
}

// The act that match takes among those this device signed that wait for other
// Owners or Admins: its item says for whom it waits and until when. Nil for
// none, and where the list can't be read now.
func (self *SidecarApprovals) waitingProposal(ctx context.Context, match func(waiting *SidecarApprovalItem) bool) *SidecarApprovalItem {
	pending, err := self.backend.pending(ctx, false)
	if err != nil {
		return nil
	}
	for _, item := range pending.items {
		// an act without a proposal waits for this device's own read of the log, not for others
		if item.Kind == SidecarApprovalKindProposal && item.Outcome == sidecar.SidecarProposalWaiting && 0 < len(item.ProposalId) && match(item) {
			return item
		}
	}
	return nil
}

// The one item of id that waits now, and all that were read with it. Two of an
// id are never a choice, and one that this device's person answered already,
// whose answer has yet to go out, takes no other.
func (self *SidecarApprovals) pendingItem(ctx context.Context, id sidecar.Id) (*SidecarApprovalItem, []*SidecarApprovalItem, error) {
	pending, err := self.backend.pending(ctx, false)
	if err != nil {
		return nil, nil, err
	}
	var item *SidecarApprovalItem
	for _, each := range pending.items {
		if each.ApprovalId != nil && sidecar.Id(each.ApprovalId.id) == id {
			if item != nil {
				return nil, nil, errSidecarApprovalUnknown
			}
			item = each
		}
	}
	switch {
	case item == nil && len(pending.unread) != 0:
		// it may wait still: nothing is signed, and the person may try again
		return nil, nil, errSidecarApprovalsUnread
	case item == nil:
		return nil, nil, errSidecarApprovalUnknown
	case item.AnswerUnsent:
		return nil, nil, sidecar.ErrSidecarApprovalAnswered
	}
	return item, pending.items, nil
}

// Whether this Sidecar decided the item of id.
func (self *SidecarApprovals) isDecided(id sidecar.Id) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Contains(self.decided, id)
}
