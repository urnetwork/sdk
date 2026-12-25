//go:build !ios_extension && !js

package sdk

import (
	"context"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// A held delivery as the approvals give it out.
func testDeliveryItem() *SidecarApprovalItem {
	item := &SidecarApprovalItem{
		ApprovalId: NewId(), SidecarId: NewId(), Kind: SidecarApprovalKindRequest, Action: sidecarDeliveryReview, Channel: "device", Uses: 1,
		Text: "The reviewed delivery", source: sidecarApprovalSourceRequest, Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny}),
	}
	item.deliveryCard(NewId(), strings.Repeat("ab", 32), false)
	item.deliveryReview([]byte(testReviewCard))
	return item
}

// None waits only where the requests were read whole and none is held.
func TestNoDeliveryIsHeldOnlyWhereAllWasRead(t *testing.T) {
	pending := NewSidecarApprovalList()
	connect.AssertEqual(t, sidecarNoDeliveryHeld(nil), false)
	connect.AssertEqual(t, sidecarNoDeliveryHeld(pending), true)
	pending.requestsErr = errSidecarViewLeft
	connect.AssertEqual(t, sidecarNoDeliveryHeld(pending), false)
	pending.requestsErr = nil
	pending.Add(testDeliveryItem())
	connect.AssertEqual(t, sidecarNoDeliveryHeld(pending), false)
}

// A rendered request may hold ids of its own. Only the checked run opens T10, and
// only a request this device may answer is offered.
func TestDeliveriesAreTheRequestsThatMayBeAnswered(t *testing.T) {
	held := func(change func(item *SidecarApprovalItem)) int {
		item := testDeliveryItem()
		change(item)
		return len(sidecarHeldDeliveriesOf([]*SidecarApprovalItem{nil, item}))
	}
	connect.AssertEqual(t, 1, held(func(item *SidecarApprovalItem) {}))
	for name, change := range map[string]func(item *SidecarApprovalItem){
		"another action":    func(item *SidecarApprovalItem) { item.Action = "mail_send" },
		"no run":            func(item *SidecarApprovalItem) { item.ReviewRunId = nil },
		"no id":             func(item *SidecarApprovalItem) { item.ApprovalId = nil },
		"hidden characters": func(item *SidecarApprovalItem) { item.Text = "recipient\u202e@example.test" },
	} {
		if held(change) != 0 {
			t.Errorf("%s was offered", name)
		}
	}
	delivery := sidecarHeldDeliveriesOf([]*SidecarApprovalItem{testDeliveryItem()})[0]
	connect.AssertEqual(t, true, delivery.canSend && delivery.canRefuse && delivery.runId != "" && delivery.key != "")
}

// The very item that was given out is answered, once, and no copy of it.
func TestDeliveriesDecideTheItemItself(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	source := &sidecarDeliveriesCoreSource{approvals: local.GetApprovals()}
	backend.set(testDeliveryItem())
	ctx := context.Background()
	deliveries, err := source.deliveries(ctx)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("%d deliveries, %v", len(deliveries), err)
	}
	copied := *deliveries[0]
	item := *copied.item.(*SidecarApprovalItem)
	copied.item = &item
	connect.AssertEqual(t, errSidecarDeliveryGone, source.decide(ctx, &copied, true))
	connect.AssertEqual(t, errSidecarDeliveryGone, source.decide(ctx, &sidecarHeldDelivery{}, true))
	connect.AssertEqual(t, nil, source.decide(ctx, deliveries[0], true))

	backend.set(testDeliveryItem())
	connect.AssertEqual(t, errSidecarApprovalDecided, source.decide(ctx, deliveries[0], false))
}

// A request that takes a held delivery's id, after the delivery was shown, leaves neither to be answered: the delivery's
// page finds it gone, the request's card has changed, and nothing reaches the core.
func TestDeliveryNotAnsweredForARequestOfItsId(t *testing.T) {
	held, asked := testDeliveryItem(), testApprovalRequest("pay")
	asked.ApprovalId = held.ApprovalId
	approvals, backend := testApprovalsCoreSource(t, held)
	source := &sidecarDeliveriesCoreSource{approvals: approvals.owner.GetApprovals()}
	ctx := context.Background()
	deliveries, err := source.deliveries(ctx)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("%d deliveries, %v", len(deliveries), err)
	}
	backend.set(asked)
	cards, err := approvals.pending(ctx)
	if err != nil || len(cards) != 1 {
		t.Fatalf("%d cards, %v", len(cards), err)
	}
	backend.set(held, asked)
	connect.AssertEqual(t, errSidecarDeliveryGone, source.decide(ctx, deliveries[0], true))
	answer, err := approvals.decide(ctx, cards[0], SidecarDecisionApprove, nil)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, SidecarApprovalsOutcomeChanged, answer.outcomeId)
	if deliveries, err := source.deliveries(ctx); err != nil || len(deliveries) != 0 {
		t.Errorf("%d deliveries beside a request of the same id, %v", len(deliveries), err)
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if len(backend.decided) != 0 {
		t.Errorf("decided %v", backend.decided)
	}
}
