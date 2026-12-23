//go:build !ios_extension && !js

package sdk

// sidecar_agent_approvals_source.go -- the agents' requests among all that waits for this device's decision.

import (
	"context"
)

// See sidecarAgentApprovalsSource.
type sidecarAgentApprovalsCoreSource struct {
	*sidecarApprovalsCoreSource
}

// What the member's agents ask this device to approve. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenAgentApprovalsViewController(api *Api) *SidecarAgentApprovalsViewController {
	source := &sidecarAgentApprovalsCoreSource{sidecarApprovalsCoreSource: &sidecarApprovalsCoreSource{owner: self}}
	return newSidecarAgentApprovalsViewController(self.ctx, source, newSidecarViewMember(self, api), defaultSidecarAgentApprovalsSettings())
}

// See sidecarAgentApprovalsSource. The devices' own approvals are Settings'.
func (self *sidecarAgentApprovalsCoreSource) pending(ctx context.Context) ([]*sidecarAgentApprovalCard, error) {
	cards, err := self.sidecarApprovalsCoreSource.pending(ctx)
	if err != nil {
		return nil, err
	}
	requests := []*sidecarAgentApprovalCard{}
	for _, card := range cards {
		if request := sidecarAgentApprovalCardOf(card); request != nil {
			requests = append(requests, request)
		}
	}
	return requests, nil
}

// The agent's request card shows, nil for anything else.
func sidecarAgentApprovalCardOf(card *sidecarApprovalCard) *sidecarAgentApprovalCard {
	item, ok := card.proof.(*SidecarApprovalItem)
	if !ok || item.Kind != SidecarApprovalKindRequest {
		return nil
	}
	return &sidecarAgentApprovalCard{
		sidecarApprovalCard: card,
		agentId:             sidecarApprovalIdText(item.AgentId),
		runId:               sidecarApprovalIdText(item.RunId),
		reviewRunId:         sidecarApprovalIdText(item.ReviewRunId),
		tainted:             item.Tainted,
	}
}

// See sidecarAgentApprovalsSource.
func (self *sidecarAgentApprovalsCoreSource) decide(ctx context.Context, card *sidecarAgentApprovalCard, decision string) (sidecarApprovalAnswer, error) {
	return self.sidecarApprovalsCoreSource.decide(ctx, card.sidecarApprovalCard, decision, nil)
}
