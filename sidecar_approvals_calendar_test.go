//go:build !ios_extension && !js

package sdk

// MAILCAL-M13-06: a calendar write's request in the app (DESIGN-COMPUTE §23.9): its cards bound as the core built
// them, one per event with its switch on; DecideRequest approving the events the person left on, by index, and with no
// list every event as shown; a selection naming none, on another kind, or past the cards refused with nothing decided.
// Synthetic values only.

import (
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The core's cards of a calendar write of count events, as an approver's device builds them.
func testSidecarCalendarCards(count int) *sidecar.CalendarActionCards {
	cards := &sidecar.CalendarActionCards{Label: "personal", Host: "caldav.calendar.example", Name: "Personal",
		Account: "https://caldav.calendar.example/principals/person/", Audience: "anyone who can see this calendar will see this text"}
	for i := range count {
		cards.Events = append(cards.Events, &sidecar.CalendarActionCard{Index: uint32(i), On: true, Operation: "add",
			Title: "Event", Attendees: []string{"anna@xn--bcher-kva.example"}, Description: []string{"line one", "line two"},
			Before: &sidecar.CalendarActionCardBefore{Title: "Before"}, Source: "202612/a", SourceSender: "Ana <ana@mail.example>",
			SourceSubject: "Dinner", SourceSnippet: "Friday at 7"})
	}
	return cards
}

// The cards bind field by field, lists never nil and the description's lines joined; DecideRequest passes the person's
// selection to the backend, and nil for none; an empty selection, an index past the cards and a selection on an
// item that is no calendar write are refused as invalid arguments, nothing decided.
func TestDecideEventsSelection(t *testing.T) {
	bound := sidecarCalendarCardsOf(testSidecarCalendarCards(3))
	if bound.Events.Len() != 3 || bound.Events.Get(1).Index != 1 || !bound.Events.Get(1).On ||
		bound.Events.Get(0).Attendees.Get(0) != "anna@xn--bcher-kva.example" || bound.Events.Get(0).Description != "line one\nline two" ||
		bound.Events.Get(0).Before.Title != "Before" || bound.Events.Get(0).Mails == nil || bound.Flags == nil {
		t.Fatalf("the cards: %+v", bound)
	}
	if card := bound.Events.Get(2); card.Source != "202612/a" || card.SourceSender != "Ana <ana@mail.example>" ||
		card.SourceSubject != "Dinner" || card.SourceSnippet != "Friday at 7" {
		t.Errorf("the cited message: %+v", card)
	}
	if sidecarCalendarCardsOf(nil) != nil {
		t.Error("no cards bound to some")
	}

	world := newTestSidecarWorld(t)
	local := world.open(t)
	backend := &testApprovalsBackend{}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	decisions := newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny})
	calendar := &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindRequest, Action: "calendar_write",
		RequestSha256: "c0", Calendar: bound, Decisions: decisions, source: sidecarApprovalSourceRequest}
	other := &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindRequest, Action: "dns_set", RequestSha256: "d0", Decisions: decisions,
		source: sidecarApprovalSourceRequest}
	backend.set(calendar, other)

	events := func(indexes ...int64) *Int64List {
		list := NewInt64List()
		list.addAll(indexes...)
		return list
	}
	for name, call := range map[string]func(callback SidecarResultCallback){
		"an empty list, another kind": func(callback SidecarResultCallback) {
			approvals.DecideRequest(other.ApprovalId, "d0", SidecarDecisionApprove, events(), callback)
		},
		"an empty list": func(callback SidecarResultCallback) {
			approvals.DecideRequest(calendar.ApprovalId, "c0", SidecarDecisionApprove, events(), callback)
		},
		"past the cards": func(callback SidecarResultCallback) {
			approvals.DecideRequest(calendar.ApprovalId, "c0", SidecarDecisionApprove, events(3), callback)
		},
		"a negative": func(callback SidecarResultCallback) {
			approvals.DecideRequest(calendar.ApprovalId, "c0", SidecarDecisionApprove, events(-1), callback)
		},
		"another kind": func(callback SidecarResultCallback) {
			approvals.DecideRequest(other.ApprovalId, "d0", SidecarDecisionApprove, events(0), callback)
		},
	} {
		result := awaitTestApprovalsResult(t, call)
		if result.Ok || result.Code != SidecarCodeInvalidArgument {
			t.Errorf("%s: %+v", name, result)
		}
	}
	if len(backend.decided) != 0 {
		t.Fatalf("decided %v", backend.decided)
	}

	result := awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		approvals.DecideRequest(calendar.ApprovalId, "c0", SidecarDecisionApprove, events(2, 0), callback)
	})
	if !result.Ok || len(backend.selections) != 1 || !slices.Equal(backend.selections[0], []uint32{2, 0}) ||
		backend.decided[0] != calendar.ApprovalId.String()+" "+SidecarDecisionApprove {
		t.Fatalf("the events: %+v, %v, %v", result, backend.decided, backend.selections)
	}
	backend.set(other)
	result = awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		approvals.DecideRequest(other.ApprovalId, "d0", SidecarDecisionApprove, nil, callback)
	})
	if !result.Ok || len(backend.selections) != 2 || backend.selections[1] != nil {
		t.Fatalf("the whole request: %+v, %v", result, backend.selections)
	}
}
