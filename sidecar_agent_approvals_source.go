//go:build !ios_extension && !js

package sdk

// sidecar_agent_approvals_source.go -- the agents' requests among all that waits for this device's decision.

import (
	"context"
	"sync/atomic"
)

// See sidecarAgentApprovalsSource.
type sidecarAgentApprovalsCoreSource struct {
	*sidecarApprovalsCoreSource
	// see sidecarAgentApprovalsUnreadSource
	unread atomic.Bool
}

// What the member's agents ask this device to approve. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentApprovalsViewController(api *Api) *SidecarAgentApprovalsViewController {
	source := &sidecarAgentApprovalsCoreSource{sidecarApprovalsCoreSource: &sidecarApprovalsCoreSource{owner: self}}
	return newSidecarAgentApprovalsViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarAgentApprovalsSettings())
}

// See sidecarAgentApprovalsSource. The devices' own approvals are Settings'.
func (self *sidecarAgentApprovalsCoreSource) pending(ctx context.Context) ([]*sidecarAgentApprovalCard, error) {
	cards, requestsErr, err := self.read(ctx)
	if err != nil {
		return nil, err
	}
	self.unread.Store(requestsErr != nil)
	requests := sidecarAgentApprovalCardsOf(cards)
	if len(requests) == 0 && requestsErr != nil {
		return nil, requestsErr
	}
	return requests, nil
}

// See sidecarAgentApprovalsUnreadSource. While the requests can't be read the approvals' own reader keeps those of its last
// whole read.
func (self *sidecarAgentApprovalsCoreSource) requestsUnread() bool {
	return self.unread.Load()
}

// The agents' requests among cards. Each is keyed by its bare approval id, as a run's thread names it. A request without
// one, and each after the first that has the same, keeps its row's own key, so that no two rows have one key.
func sidecarAgentApprovalCardsOf(cards []*sidecarApprovalCard) []*sidecarAgentApprovalCard {
	requests := []*sidecarAgentApprovalCard{}
	isTaken := map[string]bool{}
	for _, card := range cards {
		request := sidecarAgentApprovalCardOf(card)
		if request == nil {
			continue
		}
		if approvalId := card.detail.ApprovalId; approvalId != "" && !isTaken[approvalId] {
			isTaken[approvalId] = true
			request.bareId = approvalId
		}
		requests = append(requests, request)
	}
	return requests
}

// The agent's request card shows, nil for anything else: a device's own approval, and a teammate's request for a session,
// which Pending approvals shows alone, with what a yes gives.
func sidecarAgentApprovalCardOf(card *sidecarApprovalCard) *sidecarAgentApprovalCard {
	item, ok := card.proof.(*SidecarApprovalItem)
	if !ok || item.Kind != SidecarApprovalKindRequest || item.Agent != nil {
		return nil
	}
	return &sidecarAgentApprovalCard{
		sidecarApprovalCard: card,
		agentId:             sidecarApprovalIdText(item.AgentId),
		runId:               sidecarApprovalIdText(item.RunId),
		reviewRunId:         sidecarApprovalIdText(item.ReviewRunId),
		review:              item.DeliveryReview,
		tainted:             item.Tainted,
	}
}

// See sidecarAgentApprovalsSource.
func (self *sidecarAgentApprovalsCoreSource) decide(ctx context.Context, card *sidecarAgentApprovalCard, decision string) (sidecarApprovalAnswer, error) {
	return self.sidecarApprovalsCoreSource.decide(ctx, card.sidecarApprovalCard, decision, nil)
}
