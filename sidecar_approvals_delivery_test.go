//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"strings"
	"testing"
)

// A displayed reviewer card must be the complete, unique request this
// connection still offers. Nothing here sends mail or contacts a daemon.
func TestDecideDelivery(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	item := &SidecarApprovalItem{ApprovalId: NewId(), SidecarId: NewId(), Kind: SidecarApprovalKindRequest, Action: sidecarDeliveryReview, Channel: "device",
		Uses: 1, Text: "The reviewed delivery", source: sidecarApprovalSourceRequest,
		Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny})}
	run := NewId()
	binding := strings.Repeat("ab", 32)
	item.deliveryCard(run, binding, false)
	backend.set(item)
	shown := testApprovalItem(approvals.GetPending(), item.ApprovalId)
	if shown == nil || shown.ReviewRunId == nil || shown.ReviewRunId.Cmp(run) != 0 {
		t.Fatal("verified item missing")
	}
	raw, err := json.Marshal(shown)
	if err != nil || strings.Contains(string(raw), binding) || strings.Contains(string(raw), "review_binding") {
		t.Fatal("private comparison data exported")
	}
	decide := func(card *SidecarApprovalItem, answer string) bool {
		return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
			approvals.DecideDelivery(card, answer, callback)
		}).Ok
	}
	if awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		approvals.Decide(item.ApprovalId, SidecarDecisionApprove, callback)
	}).Ok || decide(nil, SidecarDecisionApprove) || decide(item, SidecarDecisionApprove) || decide(shown, SidecarDecisionRevoke) {
		t.Fatal("unreviewed decision")
	}
	backend.set(item, item)
	if decide(shown, SidecarDecisionApprove) || testApprovalItem(approvals.GetPending(), item.ApprovalId).ReviewRunId != nil {
		t.Fatal("duplicate row was eligible")
	}
	for _, change := range []func(*SidecarApprovalItem){
		func(next *SidecarApprovalItem) { next.SidecarId = NewId() },
		func(next *SidecarApprovalItem) { next.ReviewRunId = NewId() },
		func(next *SidecarApprovalItem) { next.Action = "mail_send" },
		func(next *SidecarApprovalItem) { next.Text = "a different message" },
		func(next *SidecarApprovalItem) { next.Channel = "presence" },
		func(next *SidecarApprovalItem) { next.Template = true },
		func(next *SidecarApprovalItem) { next.Uses = 2 },
		func(next *SidecarApprovalItem) { next.deliveryCard(run, strings.Repeat("cd", 32), false) },
		func(next *SidecarApprovalItem) { next.deliveryCard(run, "", false) },
	} {
		next := *item
		change(&next)
		backend.set(&next)
		if decide(shown, SidecarDecisionApprove) {
			t.Fatal("stale card")
		}
	}
	for _, proof := range []string{"", strings.Repeat("AB", 32), strings.Repeat("z", 64), binding} {
		next := *item
		next.Channel = "presence"
		next.deliveryCard(run, proof, true)
		if next.ReviewRunId != nil || next.Decisions.Len() != 0 {
			t.Fatal("paired presence")
		}
	}
	backend.set(item)
	changed := *shown
	changed.Text = "not the displayed item"
	if decide(&changed, SidecarDecisionDeny) || !decide(shown, SidecarDecisionApprove) || decide(shown, SidecarDecisionApprove) {
		t.Fatal("original card was not single use")
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	if len(backend.decided) != 1 {
		t.Fatalf("decided %d times", len(backend.decided))
	}
}
