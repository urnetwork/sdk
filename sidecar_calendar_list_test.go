//go:build !ios_extension && !js

package sdk

// Calendar().List (sidecar_calendar_list.go; MAILCAL-M13-10) on the remote backend: the daemon's calendar.list sent
// unconfirmed with the request's window, calendar and query and the paired network; the answer as the daemon wrote it,
// a refusal's code among them; a request that does not read, or lacks its window, sends nothing. Synthetic values only.

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// List sends calendar.list unconfirmed and answers the daemon's events; a refusal comes back as its JSON; a request
// that does not read sends nothing.
func TestSidecarCalendarListRemote(t *testing.T) {
	if sidecarControlMethodCalendarList != "calendar.list" {
		t.Fatalf("the method %q", sidecarControlMethodCalendarList)
	}
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodCalendarList: &sidecar.CalendarListResult{
		Kind:      sidecar.CalendarToolList,
		Calendars: []*sidecar.CalendarListedCalendar{{Label: "personal", Host: "caldav.calendar.example", Writable: true, Default: true}},
		Events: []*sidecar.CalendarListedEvent{{Calendar: "personal", Uid: "standup@calendar.example", Title: "Standup",
			Start: "2026-12-15T09:00:00Z", End: "2026-12-15T09:15:00Z", Attendees: 3}},
	}})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	answer, err := calendar.List(`{"start":"2026-12-15","end":"2026-12-22","calendar":"personal","query":"stand"}`)
	if err != nil {
		t.Fatal(err)
	}
	result := &sidecar.CalendarListResult{}
	if err := json.Unmarshal([]byte(answer), result); err != nil || len(result.Events) != 1 || result.Events[0].Title != "Standup" {
		t.Fatalf("the answer: %s %v", answer, err)
	}
	for _, invalid := range []string{"", "{", `{"start":"2026-12-15"}`, `{"end":"2026-12-22"}`,
		`{"start":"2026-12-15","end":"2026-12-22","secret":"x"}`} {
		if _, err := calendar.List(invalid); !errors.Is(err, errSidecarCalendarRequest) {
			t.Errorf("%q: %v", invalid, err)
		}
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodCalendarList || calls[0].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecar.DaemonCalendarListParams{}
	if err := json.Unmarshal(calls[0].params, params); err != nil || params.Start != "2026-12-15" || params.End != "2026-12-22" ||
		params.Calendar != "personal" || params.Query != "stand" || params.Network != "the paired network" {
		t.Fatalf("the params: %s", calls[0].params)
	}

	refused := newTestComputeDaemon(map[string]any{sidecarControlMethodCalendarList: &sidecar.DaemonCalendarRefusalReply{
		Refusal: &sidecar.DaemonCalendarRefusal{Code: string(sidecar.CalendarCodeNoLink)}}})
	answer, err = newSidecarCalendar(&sidecarComputeArgs{remote: refused}, nil).List(`{"start":"2026-12-15","end":"2026-12-22"}`)
	if err != nil || !strings.Contains(answer, `"code":"no_link"`) {
		t.Fatalf("a refusal: %s %v", answer, err)
	}
}

// With neither backend, List answers the closed Sidecar's error and reads nothing.
func TestSidecarCalendarListNoCore(t *testing.T) {
	if _, err := newSidecarCalendar(&sidecarComputeArgs{}, nil).List(`{"start":"2026-12-15","end":"2026-12-22"}`); !errors.Is(err, errSidecarCalendarNoCore) {
		t.Fatalf("no core: %v", err)
	}
}
