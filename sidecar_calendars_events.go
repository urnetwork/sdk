//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendars_events.go -- the events that Calendars shows, as the person's own
// listing reads them (sidecar_calendar_list.go).

import (
	"context"
	"encoding/json"
	"time"

	"github.com/urnetwork/sidecar"
)

// See sidecarCalendarsSource.
func (self *sidecarCalendarsCoreSource) events(ctx context.Context, start time.Time, end time.Time) (*sidecarCalendarAgenda, error) {
	text, err := self.owner.Calendar().list(ctx, &sidecar.CalendarListRequest{Start: start.Format(time.RFC3339), End: end.Format(time.RFC3339)})
	if err != nil {
		return nil, err
	}
	switch err := sidecarCalendarRefusedOf(sidecarCalendarAnswerError(text)).(type) {
	case nil:
		return sidecarCalendarAgendaOf(text)
	case *sidecarCalendarRefusedError:
		switch err.id {
		case SidecarCalendarErrorGone:
			// the last calendar was taken away meanwhile
			return &sidecarCalendarAgenda{}, nil
		case SidecarCalendarErrorNotAllowed:
			return nil, &sidecarReadError{state: SidecarReadNotAllowed, cause: err}
		}
		return nil, &sidecarReadError{id: err.id, cause: err}
	default:
		return nil, err
	}
}

// The answer of a listing. An event that has no time that can be read is left out.
func sidecarCalendarAgendaOf(text string) (*sidecarCalendarAgenda, error) {
	result := &sidecar.CalendarListResult{}
	if err := json.Unmarshal([]byte(text), result); err != nil {
		return nil, err
	}
	agenda := &sidecarCalendarAgenda{stateIds: map[string]string{}, truncated: result.Truncated}
	for _, calendar := range result.Calendars {
		if calendar == nil || calendar.Error == "" {
			continue
		}
		switch sidecarCalendarErrorIdOf(string(calendar.Error)) {
		case SidecarCalendarErrorRejected:
			agenda.stateIds[calendar.Label] = SidecarCalendarRejected
		case SidecarCalendarErrorConnection:
			agenda.stateIds[calendar.Label] = SidecarCalendarNeedsConnection
		default:
			agenda.stateIds[calendar.Label] = SidecarCalendarNotReached
		}
	}
	for _, event := range result.Events {
		if event == nil {
			continue
		}
		layout := time.RFC3339
		if event.AllDay {
			layout = sidecarCalendarDayLayout
		}
		start, err := time.Parse(layout, event.Start)
		if err != nil {
			continue
		}
		end, err := time.Parse(layout, event.End)
		if err != nil {
			end = start
		}
		agenda.events = append(agenda.events, &sidecarCalendarListed{
			uid: event.Uid, calendar: event.Calendar, title: event.Title, allDay: event.AllDay, start: start, end: end,
			repeats: event.Recurrence != "" || event.Occurrence != "", place: event.Location, host: event.Organizer, people: event.Attendees,
			notes: event.Description, declined: event.Answer == "declined",
		})
	}
	return agenda, nil
}
