//go:build !ios_extension && !js

package sdk

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Only an agent's request is shown beside a run, with who asks and what its run read. A device's own is Settings', and a
// teammate's request for a session is Pending approvals'.
func TestSidecarAgentApprovalOfTheCore(t *testing.T) {
	agentId, runId, approvalId := sidecar.Id{15: 1}, sidecar.Id{15: 2}, sidecar.Id{15: 3}
	item := &SidecarApprovalItem{
		Kind: SidecarApprovalKindRequest, ApprovalId: newId(approvalId), RunId: newId(runId), AgentId: newId(agentId), Tainted: true, Text: "Send it",
	}
	card := sidecarAgentApprovalCardOf(sidecarApprovalCardOf(item, nil))
	if card == nil || card.agentId != agentId.String() || card.runId != runId.String() || !card.tainted || card.reviewRunId != "" || card.detail.Text != "Send it" {
		t.Fatalf("it is %+v", card)
	}
	device := &SidecarApprovalItem{Kind: SidecarApprovalKindAdmission, ApprovalId: newId(approvalId)}
	if card := sidecarAgentApprovalCardOf(sidecarApprovalCardOf(device, nil)); card != nil {
		t.Fatalf("a device's own is %+v", *card)
	}
	teammates := &SidecarApprovalItem{Kind: SidecarApprovalKindRequest, ApprovalId: newId(approvalId), Agent: &SidecarApprovalAgent{AgentName: "build", PersonName: "Ana"}}
	pending := sidecarApprovalCardOf(teammates, nil)
	if card := sidecarAgentApprovalCardOf(pending); card != nil {
		t.Fatalf("a teammate's is %+v", *card)
	}
	if pending.detail.Agent == nil || pending.detail.KindId != SidecarApprovalKindAgentRequest {
		t.Fatalf("Pending approvals has %+v", pending.detail)
	}
}

// A teammate's request for a session is no card of the agents' and isn't counted among theirs, whether or not an agent is
// chosen: only Pending approvals says what a yes to it gives. One that came without what it asks can still be refused.
func TestSidecarAgentApprovalsLeaveOutATeammatesRequest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		asked, teammates, untold := testApprovalRequest("send one"), testApprovalRequest("use it"), testApprovalRequest("use another")
		teammates.Agent = &SidecarApprovalAgent{AgentName: "build", PersonName: "Ana", LevelId: SidecarAgentLevelPrompt}
		untold.Decisions = newSidecarDecisionList([]string{SidecarDecisionDeny})
		screen := openTestAgentApprovals(t, ownerCtx, sidecarAgentApprovalCardsOf(sidecarApprovalCardsOf([]*SidecarApprovalItem{asked, teammates, untold}, nil))...)
		sidecarViewSettle()
		snapshot := screen.GetSnapshot()
		if snapshot.WaitingCount != 2 || snapshot.DecidableCount != 2 || snapshot.Approvals.Len() != 2 {
			t.Fatalf("it is %+v", *snapshot)
		}
		for _, approval := range snapshot.Approvals.getAll() {
			detail := approval.Detail
			if detail.ApprovalId == teammates.ApprovalId.String() || detail.Agent != nil || !detail.CanDeny || detail.CanApprove != (detail.ApprovalId == asked.ApprovalId.String()) {
				t.Errorf("a card is %+v", *detail)
			}
		}
	})
}

// A run's thread names a request by its bare id, and so does its card's key. A request without an id keeps a key of its
// own, and so does the second of two with one id, neither of which is decided.
func TestSidecarAgentApprovalsKeyedByTheirBareId(t *testing.T) {
	asked, held, first, second := testApprovalRequest("send one"), testDeliveryItem(), testApprovalRequest("pay"), testApprovalRequest("pay more")
	second.ApprovalId = first.ApprovalId
	unread := &SidecarApprovalItem{Kind: SidecarApprovalKindRequest, SidecarId: NewId(), RaisedMillis: 9, Refused: "it doesn't read", source: sidecarApprovalSourceRequest}
	admission := &SidecarApprovalItem{Kind: SidecarApprovalKindAdmission, ApprovalId: NewId(), SidecarId: NewId()}
	cards := sidecarAgentApprovalCardsOf(sidecarApprovalCardsOf([]*SidecarApprovalItem{asked, admission, held, first, second, unread}, nil))
	keys := []string{}
	for _, card := range cards {
		keys = append(keys, card.key())
	}
	if want := []string{asked.ApprovalId.String(), held.ApprovalId.String(), first.ApprovalId.String(), "request:" + first.ApprovalId.String() + ":2",
		"request:" + unread.SidecarId.String() + ":9"}; !slices.Equal(keys, want) {
		t.Fatalf("the keys are %q, not %q", keys, want)
	}
	if key := cards[0].detail.Key; key != "request:"+asked.ApprovalId.String() {
		t.Errorf("the page's own key is %q", key)
	}
	for i, canApprove := range []bool{true, true, false, false, false} {
		if cards[i].detail.CanApprove != canApprove {
			t.Errorf("row %d can be approved: %t", i, !canApprove)
		}
	}
}

// A request that carries the id of a run's held result is never decided for it, nor the held result for the request, in
// either order, even where a row would offer it. Each alone is decided only as what it is.
func TestSidecarAgentApprovalWithADeliverysId(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		// the rows of items as the list has them, but offering every decision
		cardsOf := func(items ...*SidecarApprovalItem) []*sidecarAgentApprovalCard {
			cards := sidecarAgentApprovalCardsOf(sidecarApprovalCardsOf(items, nil))
			for _, card := range cards {
				card.row.CanDecide, card.detail.CanApprove, card.detail.CanDeny, card.reviewRunId = true, true, true, ""
			}
			return cards
		}
		held, asked := testDeliveryItem(), testApprovalRequest("pay")
		asked.ApprovalId = held.ApprovalId
		id := held.ApprovalId.String()
		screen := openTestAgentApprovals(t, ownerCtx)
		screen.source.take()
		for _, c := range []struct {
			name  string
			items []*SidecarApprovalItem
			calls string
		}{
			{name: "both, the held result first", items: []*SidecarApprovalItem{held, asked}},
			{name: "both, the request first", items: []*SidecarApprovalItem{asked, held}},
			{name: "the held result alone", items: []*SidecarApprovalItem{held}},
			{name: "the request alone", items: []*SidecarApprovalItem{asked}, calls: `approve ` + id + ` "pay", read`},
		} {
			screen.source.set(func(source *testAgentApprovalsSource) { source.cards = cardsOf(c.items...) })
			screen.source.tell()
			time.Sleep(time.Minute)
			sidecarViewSettle()
			screen.source.take()
			for _, approval := range screen.GetSnapshot().Approvals.getAll() {
				screen.Decide(id, approval.Version, SidecarDecisionApprove)
			}
			sidecarViewSettle()
			if calls := screen.source.take(); calls != c.calls {
				t.Errorf("%s: the source was asked %q, not %q", c.name, calls, c.calls)
			}
		}
	})
}
