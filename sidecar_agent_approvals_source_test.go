//go:build !ios_extension && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// Only an agent's request is shown beside a run, with who asks and what its run read. A device's own is Settings'.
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
}
