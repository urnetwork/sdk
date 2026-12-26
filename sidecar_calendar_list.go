//go:build !ios_extension && (!js || sidecar_page)

// Calendar().List (DESIGN-COMPUTE §15.3, §23.8; MAILCAL-M13-10): the person's events for the apps' agenda, as
// calendar_list reads them (the root's CalendarTools.PersonList), never a link's address, user name or secret, nor an
// attendee's address:
//
//	List(json)   {"start", "end", "calendar"?, "query"?}: calendar_list's arguments, start and end each an RFC 3339
//	             time or a date, at most 92 days apart. Answers JSON: the linked calendars (label, host, writable,
//	             default, and the code of one whose read failed), the events (calendar, uid, title, start, end, zone,
//	             all-day, location, recurrence in words, organizer, the number of attendees, the person's own answer,
//	             the description's first characters), and whether more were left out; a refusal as {"refusal":
//	             {"code"}}, no_link where no link is saved. Remote: the daemon's calendar.list, unconfirmed, which
//	             taints the runs a harness process above the caller binds before any calendar is read, and an app's
//	             process has none of. Local: the in-process core, the app's own process, which no harness starts, so
//	             no run is tainted, as SidecarMail's local reads taint none
//
// Event text is untrusted (an invitation puts anyone's words in a calendar): the app shows it as such and never acts
// on it. A link reached through a connection waits on its service's disclosure, refused until the person acknowledged
// it; on the remote backend a limited_use connection's calendar marks the runs above the caller, as the taint does, and
// on the local one, whose listing reaches the person's screen alone, nothing. Safe for concurrent use.

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The daemon's calendar.list, as calendar_save.go names it.
const sidecarControlMethodCalendarList = sidecar.DaemonMethodCalendarList

// The locale a disclosure's summary is named in, where a use the person has not acknowledged is refused.
const sidecarCalendarDisclosureLocale = "en"

// The person's events between the request's start and end, JSON (see the file header).
func (self *SidecarCalendar) List(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecar.CalendarListRequest{}
		if err := sidecarCalendarDecodeStrict(requestJson, request); err != nil || request.Start == "" || request.End == "" {
			return "", errSidecarCalendarRequest
		}
		return self.list(self.ctx(), request)
	})
}

// See List: request's, until ctx ends.
func (self *SidecarCalendar) list(ctx context.Context, request *sidecar.CalendarListRequest) (string, error) {
	local, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	if remote != nil {
		params := &sidecar.DaemonCalendarListParams{Network: sidecarCalendarNetwork(remote), CalendarListRequest: *request}
		return self.remoteJson(ctx, remote, sidecarControlMethodCalendarList, params, false)
	}
	tools, err := local.CalendarTools()
	if err != nil {
		return "", err
	}
	return sidecarCalendarJson(tools.PersonList(ctx, &sidecar.CalendarPersonListArgs{
		Request: request,
		// the app's own process, which no harness starts: no run's ancestry binds it (the file header)
		Taint: func(ctx context.Context) error { return nil },
		Disclosure: func(ctx context.Context, id string) error {
			check, err := local.ComputeDisclosureCheck()
			if err != nil {
				return err
			}
			return check.Require(ctx, id, sidecarCalendarDisclosureLocale)
		},
		// what the app lists reaches the person's own screen, no model and no run: a limited_use connection's
		// calendar marks nothing here (§25.10's mark is a run's)
		MarkRead: func(ctx context.Context) error { return nil },
	}))
}
