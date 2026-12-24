//go:build !ios_extension && !js && !ios && !android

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
	item.deliveryReview([]byte(testReviewCard))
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
	roundtrip := &SidecarApprovalItem{}
	if err := json.Unmarshal(raw, roundtrip); err != nil {
		t.Fatal(err)
	}
	if roundtrip.ReviewRunId == nil || roundtrip.ReviewRunId.Cmp(run) != 0 || decide(roundtrip, SidecarDecisionApprove) {
		t.Fatal("the public navigation target became a decision")
	}
	testCheckReviewActions(t, shown.DeliveryReview)
	copyOfShown := *shown
	if decide(&copyOfShown, SidecarDecisionApprove) {
		t.Fatal("a copied SDK struct retained decision authority")
	}
	rebuilt := *shown
	rebuilt.delivery = nil
	if decide(&rebuilt, SidecarDecisionApprove) {
		t.Fatal("recreated fields were sufficient to decide")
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
		func(next *SidecarApprovalItem) {
			next.deliveryCard(run, binding, false)
			next.deliveryReview([]byte(strings.Replace(testReviewCard, "b@example.test", "c@example.test", 1)))
		},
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

// Only the paired device decision is carried across the private channel.
// Missing evidence on an older daemon and local presence on a remote
// daemon leave the card unavailable for either response.
func TestDecideDeliveryPairedDevice(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	run := NewId()
	item := &SidecarApprovalItem{ApprovalId: NewId(), SidecarId: NewId(), Kind: SidecarApprovalKindRequest, Action: sidecarDeliveryReview, Channel: "device",
		Uses: 1, Text: "A paired review", source: sidecarApprovalSourceRequest, Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny})}
	proof := strings.Repeat("8e", 32)
	item.deliveryCard(run, proof, true)
	backend.set(item)
	shown := testApprovalItem(approvals.GetPending(), item.ApprovalId)
	if shown == nil || shown.ReviewRunId == nil || shown.delivery == nil {
		t.Fatal("missing eligible device card")
	}
	deny := func() bool {
		return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
			approvals.DecideDelivery(shown, SidecarDecisionDeny, callback)
		}).Ok
	}
	for _, tc := range []struct {
		channel string
		binding string
	}{
		{channel: "device"}, {channel: "device", binding: strings.Repeat("ee", 32)}, {channel: "presence", binding: proof},
	} {
		other := *item
		other.Channel = tc.channel
		other.deliveryCard(run, tc.binding, true)
		backend.set(&other)
		if deny() {
			t.Fatal("stale or missing paired evidence")
		}
	}
	backend.set(item)
	if !deny() || deny() {
		t.Fatal("the original paired device card was not single use")
	}
}

// A subscriber receives its own bound item, not an unbound backend row
// or a shared, editable list of choices. Duplicate ids clear both rows.
func TestDecideDeliveryListener(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	settings := defaultSidecarApprovalsSettings()
	settings.PendingRefreshInterval = 0
	local.approvalsSettings = settings
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	item := &SidecarApprovalItem{ApprovalId: NewId(), SidecarId: NewId(), Kind: SidecarApprovalKindRequest, Action: sidecarDeliveryReview, Channel: "presence",
		Uses: 1, Text: "Synthetic held action", source: sidecarApprovalSourceRequest,
		Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny})}
	item.deliveryCard(NewId(), strings.Repeat("24", 32), false)
	backend.set(item, item)
	first := &testApprovalsListener{lists: make(chan *SidecarApprovalList, 16)}
	sub := approvals.AddPendingListener(first)
	defer sub.Close()
	for _, row := range first.next(t, 2).getAll() {
		if row.ReviewRunId != nil || row.delivery != nil || row.Decisions.Len() != 0 {
			t.Fatal("duplicate listener row accepted")
		}
	}
	backend.set(item)
	second := &testApprovalsListener{lists: make(chan *SidecarApprovalList, 16)}
	other := approvals.AddPendingListener(second)
	defer other.Close()
	a, b := first.next(t, 1).Get(0), second.next(t, 1).Get(0)
	if a == b || a.delivery == nil || b.delivery == nil || a.delivery == b.delivery || a.delivery.issued != a || b.delivery.issued != b {
		t.Fatal("missing independently bound items")
	}
	decide := func(shown *SidecarApprovalItem) bool {
		return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) { approvals.DecideDelivery(shown, SidecarDecisionDeny, callback) }).Ok
	}
	a.Decisions.Add(SidecarDecisionDeny)
	if decide(a) || b.Decisions.Len() != 2 || item.Decisions.Len() != 2 || !decide(b) || decide(b) {
		t.Fatal("mutated or repeated decision, or intact listener refused")
	}
}

// A review holds the delivery as it was shown and decides that alone: one that changed since is refused, and so is an
// id with no delivery that this device can answer.
func TestReviewDeliveryDecidesWhatItShowed(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	newItem := func(text string, proof string) *SidecarApprovalItem {
		item := &SidecarApprovalItem{ApprovalId: NewId(), SidecarId: NewId(), Kind: SidecarApprovalKindRequest, Action: sidecarDeliveryReview,
			Channel: "device", Uses: 1, Text: text, source: sidecarApprovalSourceRequest,
			Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny})}
		item.deliveryCard(NewId(), proof, true)
		return item
	}
	item := newItem("A held delivery", strings.Repeat("5c", 32))
	unproved := newItem("A delivery of an older daemon", "")
	backend.set(item, unproved)
	for name, id := range map[string]*Id{"no id": nil, "an unknown id": NewId(), "a delivery without evidence": unproved.ApprovalId} {
		if approvals.ReviewDelivery(id) != nil {
			t.Errorf("%s opened a review", name)
		}
	}
	review := approvals.ReviewDelivery(item.ApprovalId)
	if review == nil || review.GetItem().Text != item.Text {
		t.Fatal("the delivery did not open as it was shown")
	}
	decide := func(review *SidecarDeliveryDecision) bool {
		return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
			review.Decide(SidecarDecisionDeny, callback)
		}).Ok
	}
	changed := *item
	changed.Text = "Another delivery"
	backend.set(&changed)
	if decide(review) {
		t.Fatal("a delivery that changed was decided")
	}
	backend.set(item)
	if !decide(review) || decide(review) {
		t.Fatal("the review did not decide its delivery once")
	}
}
