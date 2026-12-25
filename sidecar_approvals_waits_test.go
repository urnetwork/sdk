//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A revocation that waits for other Owners or Admins answers for whom and until when, whether the person revoked the
// device or answered an alarm about it, and one that waits for nobody answers as before.
func TestARevocationThatWaitsAnswersForWhom(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	deviceId, proposalId := NewId(), bytes.Repeat([]byte{0x9a}, 32)
	alarm := func() *SidecarApprovalItem {
		return &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindAdmissionAlarm, SidecarId: deviceId,
			Decisions: newSidecarDecisionList([]string{SidecarDecisionRevoke}), source: sidecarApprovalSourceAuthority}
	}
	waiting := &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindProposal, SidecarId: deviceId, ProposalId: proposalId,
		Outcome: sidecar.SidecarProposalWaiting, Text: "It waits for ada@team.example.", Decisions: newSidecarDecisionList([]string{}), source: sidecarApprovalSourceAuthority}
	want := sidecarAuthorityPendingPrefix + hex.EncodeToString(proposalId)

	first := alarm()
	backend.set(first, waiting)
	backend.revoked = &sidecarRevokeOutcome{proposalId: proposalId}
	for what, call := range map[string]func(callback SidecarResultCallback){
		"revoke": func(callback SidecarResultCallback) { approvals.RevokeDevice(NewId(), nil, callback) },
		"decide": func(callback SidecarResultCallback) {
			approvals.Decide(first.ApprovalId, SidecarDecisionRevoke, callback)
		},
	} {
		if result := awaitTestApprovalsResult(t, call); !result.Ok || result.Value != want || result.Message != waiting.Text {
			t.Fatalf("%s: %+v", what, result)
		}
	}

	// an earlier revocation of the device whose post's answer was lost waits for no signature
	unread := &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindProposal, SidecarId: deviceId, Outcome: sidecar.SidecarProposalWaiting,
		Text: "This device has yet to read whether the network took it.", Decisions: newSidecarDecisionList([]string{}), source: sidecarApprovalSourceAuthority}
	second := alarm()
	backend.set(second, unread)
	if result := awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		approvals.Decide(second.ApprovalId, SidecarDecisionRevoke, callback)
	}); !result.Ok || result.Value != "" || result.Message != "" {
		t.Fatalf("a revocation that waits for nobody: %+v", result)
	}
}
