//go:build !ios_extension && !js

package sdk

import (
	"testing"
	"time"
)

// The person's listing as Calendars takes it: whole days without a zone, and each
// calendar's state.
func TestCalendarAgendaIsRead(t *testing.T) {
	agenda, err := sidecarCalendarAgendaOf(`{"calendars":[{"label":"home"},{"label":"work","error":"link_rejected"},{"label":"old","error":"timeout"},{"label":"g","error":"connect_on_device"}],
		"events":[{"calendar":"home","uid":"1","title":"Trip","start":"2026-12-26","end":"2026-12-28","all_day":true,"recurrence":"every year","answer":"declined"},
		{"calendar":"home","uid":"2","title":"Call","start":"2026-12-26T10:00:00+01:00","end":"2026-12-26T11:00:00+01:00","attendees":3},
		{"calendar":"home","uid":"3","title":"Broken","start":"soon"}],"truncated":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(agenda.events) != 2 || !agenda.truncated || len(agenda.stateIds) != 3 || agenda.stateIds["work"] != SidecarCalendarRejected ||
		agenda.stateIds["old"] != SidecarCalendarNotReached || agenda.stateIds["g"] != SidecarCalendarNeedsConnection {
		t.Fatalf("it is read as %+v", agenda)
	}
	if trip := agenda.events[0]; !trip.allDay || !trip.repeats || !trip.declined || trip.end.Sub(trip.start) != 48*time.Hour {
		t.Errorf("a whole day is %+v", trip)
	}
	if call := agenda.events[1]; call.people != 3 || call.repeats || call.end.Sub(call.start) != time.Hour {
		t.Errorf("a call is %+v", call)
	}
}
