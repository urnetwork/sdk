//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_calendar.go -- a call that was to add events to the person's
// calendar and added none, since no linked calendar takes changes (DESIGN-COMPUTE
// §23.11). The call itself ended well: ur gave the events back to the agent as
// proposals, so without this its row looks like one that added them.
//
// The row says what that call came to. What the person answers to each event, Add or No,
// is its card's (sidecar_calendar_offer_view_controller.go), which Offer opens.

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The events of a call that ur did not add. Immutable.
type SidecarThreadCalendarNotAdded struct {
	// how many, one at least
	Count int `json:"count"`
	// what they are called, in the agent's words. It can be fewer than Count: an event
	// whose fields made no sense has none
	Titles *StringList `json:"titles"`
	// what OpenCalendarOfferViewController takes, for the card with the events; "" where
	// none of them can be added by hand
	Offer string `json:"offer"`
}

// Shows what a finished call to add events did not add, from its own result. Only the
// calendar's own tool says it, and an older ur that gives no answers shows nothing.
func sidecarThreadSetCalendar(tool *SidecarThreadToolView, runId string, details json.RawMessage) {
	if tool.Name != sidecar.CalendarToolAdd || tool.State != SidecarThreadToolDone || len(details) == 0 {
		return
	}
	result := &sidecar.CalendarWriteResult{}
	if !sidecarThreadDecode(details, result) || result.Kind != "calendar_write" || result.Tool != sidecar.CalendarToolAdd {
		return
	}
	notAdded := &SidecarThreadCalendarNotAdded{Titles: NewStringList()}
	for _, event := range result.Events {
		if event == nil || event.State != sidecar.CalendarStateFailed {
			continue
		}
		switch event.Code {
		case sidecar.CalendarCodeNoLink, sidecar.CalendarCodeReadOnlyLink:
			notAdded.Count += 1
		}
	}
	if notAdded.Count == 0 {
		return
	}
	for _, proposal := range result.Proposals {
		if proposal == nil || notAdded.Count <= notAdded.Titles.Len() {
			continue
		}
		if title := sidecarThreadWords(proposal.Title); title != "" {
			notAdded.Titles.Add(title)
		}
	}
	notAdded.Offer = sidecarCalendarOfferTextOf(runId, tool.CallId, result)
	tool.CalendarNotAdded = notAdded
}
