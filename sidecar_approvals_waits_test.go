//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A revocation that waits for other Owners or Admins answers for whom and until when, whether the person revoked the
// device or answered an alarm about it, and one that waits for nobody answers as before. An earlier act about the same
// device that waits still is not the one the person signed now, and is never answered in its place.
func TestARevocationThatWaitsAnswersForWhom(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	deviceId := NewId()
	proposal := func(proposalId []byte, text string) *SidecarApprovalItem {
		return &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindProposal, SidecarId: deviceId, ProposalId: proposalId,
			Outcome: sidecar.SidecarProposalWaiting, Text: text, Decisions: newSidecarDecisionList([]string{}), source: sidecarApprovalSourceAuthority}
	}
	proposalId := bytes.Repeat([]byte{0x9a}, 32)
	waiting := proposal(proposalId, "It waits for ada@team.example.")
	earlier := proposal(bytes.Repeat([]byte{0x17}, 32), "It waits for bo@team.example.")
	// an earlier revocation of the device whose post's answer was lost waits for no signature
	unread := proposal(nil, "This device has yet to read whether the network took it.")
	pendingValue := sidecarAuthorityPendingPrefix + hex.EncodeToString(proposalId)

	for _, row := range []struct {
		what string
		// what waits before the act, and what the act leaves waiting
		before []*SidecarApprovalItem
		opens  []*SidecarApprovalItem
		// only an answer to an alarm: a revocation of the person's own names its proposal itself
		alarmOnly     bool
		value, answer string
	}{
		{what: "waits for others", opens: []*SidecarApprovalItem{waiting}, value: pendingValue, answer: waiting.Text},
		{what: "waits for others beside an earlier act", before: []*SidecarApprovalItem{earlier}, opens: []*SidecarApprovalItem{waiting},
			value: pendingValue, answer: waiting.Text},
		{what: "landed beside an earlier act", before: []*SidecarApprovalItem{earlier}, alarmOnly: true},
		{what: "landed beside an earlier one not read back", before: []*SidecarApprovalItem{unread}, alarmOnly: true},
		{what: "landed", alarmOnly: true},
	} {
		alarm := &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindAdmissionAlarm, SidecarId: deviceId,
			Decisions: newSidecarDecisionList([]string{SidecarDecisionRevoke}), source: sidecarApprovalSourceAuthority}
		calls := map[string]func(callback SidecarResultCallback){
			"decide": func(callback SidecarResultCallback) {
				approvals.Decide(alarm.ApprovalId, SidecarDecisionRevoke, callback)
			},
		}
		if !row.alarmOnly {
			calls["revoke"] = func(callback SidecarResultCallback) { approvals.RevokeDevice(NewId(), nil, callback) }
		}
		for what, call := range calls {
			backend.set(append([]*SidecarApprovalItem{alarm}, row.before...)...)
			backend.stateLock.Lock()
			backend.revoked, backend.opens = &sidecarRevokeOutcome{proposalId: proposalId}, row.opens
			backend.stateLock.Unlock()
			if result := awaitTestApprovalsResult(t, call); !result.Ok || result.Value != row.value || result.Message != row.answer {
				t.Errorf("a revocation that %s, by %s: %+v", row.what, what, result)
			}
		}
	}
}
