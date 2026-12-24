//go:build !ios_extension && !js

// T71 app-only decisions. Never treat a string shown on the card as an
// action, run target or proof that the signed request has stayed the same.
package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// Canonical action name returned by the verified approval renderer.
const sidecarDeliveryReview = "delivery_review"

// The proof remains private to the paired native control path. The public
// item can be copied or edited by bindings without altering this evidence.
type sidecarDeliveryCard struct {
	owner                  *SidecarApprovals
	issued                 *SidecarApprovalItem
	decisions              []string
	approval, device, run  sidecar.Id
	channel, text, binding string
	// the item's RequestSha256
	request string
	// the review's fields as the person read them, "" for none
	review        string
	approve, deny bool
}

// Accept only an eligible delivery item with positive current evidence.
// Remote apps are never a local authenticator on their paired daemon.
func (self *SidecarApprovalItem) deliveryCard(run *Id, binding string, remote bool) {
	self.ReviewRunId = nil
	self.delivery = nil
	if run != nil && sidecar.Id(run.id) != (sidecar.Id{}) && self.ApprovalId != nil && self.SidecarId != nil &&
		sidecar.Id(self.ApprovalId.id) != (sidecar.Id{}) && sidecar.Id(self.SidecarId.id) != (sidecar.Id{}) &&
		self.source == sidecarApprovalSourceRequest && self.Kind == SidecarApprovalKindRequest && self.Action == sidecarDeliveryReview &&
		!self.Template && self.Uses == 1 && self.Refused == "" && self.Calendar == nil && strings.TrimSpace(self.Text) != "" &&
		(self.Channel == "device" || !remote && self.Channel == "presence") && self.Decisions != nil &&
		len(binding) == 2*sha256.Size && strings.ToLower(binding) == binding {
		approve, deny := self.Decisions.Contains(SidecarDecisionApprove), self.Decisions.Contains(SidecarDecisionDeny)
		eligible := self.Decisions.Len() == 1 && (approve || deny) || self.Decisions.Len() == 2 && approve && deny
		if _, err := hex.DecodeString(binding); err == nil && eligible {
			self.ReviewRunId = run
			self.delivery = &sidecarDeliveryCard{approval: sidecar.Id(self.ApprovalId.id), device: sidecar.Id(self.SidecarId.id), run: sidecar.Id(run.id),
				channel: self.Channel, text: self.Text, binding: binding, request: self.RequestSha256, decisions: self.Decisions.getAll(), approve: approve, deny: deny}
			return
		}
	}
	self.Decisions = newSidecarDecisionList(nil)
}

// The fields the card shows, only for an item this device may decide.
func (self *SidecarApprovalItem) deliveryReview(card []byte) {
	self.DeliveryReview = nil
	if self.delivery != nil {
		self.DeliveryReview = newSidecarDeliveryCard(newSidecarJsonObject(card))
		self.delivery.review = self.DeliveryReview.encoding()
	}
}

// A duplicate approval id is never a choice between two rows.
func (self *SidecarApprovals) bindDeliveries(items []*SidecarApprovalItem) {
	counts := map[sidecar.Id]int{}
	for _, item := range items {
		if item != nil && item.ApprovalId != nil {
			counts[sidecar.Id(item.ApprovalId.id)]++
		}
	}
	for _, item := range items {
		if item == nil || item.Action != sidecarDeliveryReview {
			continue
		}
		if item.delivery == nil || counts[item.delivery.approval] != 1 {
			item.delivery = nil
			item.DeliveryReview = nil
			item.ReviewRunId = nil
			item.Decisions = newSidecarDecisionList(nil)
			continue
		}
		card := *item.delivery
		card.owner = self
		card.issued = item
		item.Decisions = newSidecarDecisionList(card.decisions)
		item.delivery = &card
	}
}

// Carry equality evidence only when invoking the bound approval API.
func (self *SidecarApprovalItem) deliveryProof() string {
	if self.delivery == nil {
		return ""
	}
	return self.delivery.binding
}

// Recheck every value the person saw as well as the immutable request.
// The first comparison checks the app's item, the next a new backend read.
func (self *sidecarDeliveryCard) matches(item *SidecarApprovalItem, decision string, owner *SidecarApprovals) bool {
	if self == nil || self.owner != owner || item == nil || item.delivery == nil || item.ReviewRunId == nil || item.Decisions == nil ||
		item.ApprovalId == nil || item.SidecarId == nil || item.source != sidecarApprovalSourceRequest ||
		item.Kind != SidecarApprovalKindRequest || item.Action != sidecarDeliveryReview || item.Template || item.Uses != 1 ||
		item.Calendar != nil || item.Refused != "" || self.approval != sidecar.Id(item.ApprovalId.id) || self.device != sidecar.Id(item.SidecarId.id) ||
		self.run != sidecar.Id(item.ReviewRunId.id) || self.channel != item.Channel || self.text != item.Text || self.binding != item.delivery.binding || self.request != item.RequestSha256 ||
		self.review != item.DeliveryReview.encoding() ||
		!slices.Equal(self.decisions, item.Decisions.getAll()) || self.approve != item.Decisions.Contains(SidecarDecisionApprove) || self.deny != item.Decisions.Contains(SidecarDecisionDeny) {
		return false
	}
	return decision == SidecarDecisionApprove && self.approve || decision == SidecarDecisionDeny && self.deny
}

// The evidence of the original item the person reviewed, nil for one that was
// copied, edited or read for another view.
func (self *SidecarApprovals) shownDelivery(shown *SidecarApprovalItem, decision string) *sidecarDeliveryCard {
	if shown == nil || shown.delivery == nil || shown.delivery.issued != shown || !shown.delivery.matches(shown, decision, self) {
		return nil
	}
	snapshot := *shown.delivery
	snapshot.issued = nil
	return &snapshot
}

// Send anyway or Don't send, from the original item the person reviewed.
// Identifier-only and older peers cannot substitute for this call.
func (self *SidecarApprovals) DecideDelivery(shown *SidecarApprovalItem, decision string, callback SidecarResultCallback) {
	snapshot := self.shownDelivery(shown, decision)
	if snapshot == nil {
		self.decide(nil, decision, nil, nil, callback)
		return
	}
	self.decide(newId([16]byte(snapshot.approval)), decision, nil, snapshot, callback)
}

// DecideDelivery for a view in Go, which waits for its answer.
func (self *SidecarApprovals) decideDeliveryWithCtx(ctx context.Context, shown *SidecarApprovalItem, decision string) error {
	snapshot := self.shownDelivery(shown, decision)
	if snapshot == nil {
		return errSidecarDeliveryGone
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.CallTimeout)
	defer cancel()
	_, err := self.decideItem(ctx, snapshot.approval, decision, nil, snapshot, func(item *SidecarApprovalItem) error { return nil })
	switch {
	case errors.Is(err, sidecar.ErrSidecarActPending):
		// signed and kept: its post goes again until it lands
		return nil
	case errors.Is(err, errSidecarApprovalUnknown), errors.Is(err, errSidecarApprovalDecision),
		sidecarApprovalsCodeOf(err) == SidecarCodeApprovalChanged:
		return errSidecarDeliveryGone
	}
	return err
}
