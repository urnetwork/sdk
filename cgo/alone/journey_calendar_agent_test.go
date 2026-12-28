//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
	"time"
)

// The person's agent, which has read their calendar, changes it only with their yes, each time (gate.txt row 25, 15-MAIL.md §23.6 to
// §23.9): after a no nothing is there, after a yes the event is, and a removal asks again.
func TestJourneyAnAgentChangesTheCalendar(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		outside, day := app.world.addCalendar(t, "dana-"+app.kind+"-agent", "word-for-the-app"), soonDay()
		kept := app.world.addEvent(t, outside, "Dentist", day+"T09:00:00Z")
		app.LinkCalendar("home", outside)

		// an event may be anybody's words: who has read one writes no calendar without the person (D-MAILCAL-6)
		if heard := agent.Hears([]call{{Name: "calendar_list", Arguments: map[string]any{"start": day, "end": calendarDay(app, day).AddDate(0, 0, 1).Format(time.DateOnly)}}}); !strings.Contains(heard, "Dentist") {
			t.Fatalf("%s's agent doesn't read the calendar: %s", app.Name, heard)
		}

		titles := func() string { return strings.Join(app.world.events(t, outside), "\n") }
		add := func(title string) turn {
			return turn{After: "say", Has: title, Calls: []call{{Name: "calendar_add", Arguments: map[string]any{"events": []map[string]any{
				{"title": title, "start": day + "T12:00:00+01:00", "end": day + "T13:00:00+01:00", "time_zone": "Europe/Berlin"}}}}}}
		}
		agent.Script(add("Lunch with Sam"), waitsForYes(), turn{After: "say", Has: refusedByThem, Text: "It isn't in your calendar."},
			add("Lunch with Kim"), waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "It is in your calendar."},
			turn{After: "say", Has: "Dentist", Calls: []call{{Name: "calendar_delete", Arguments: map[string]any{"items": []map[string]any{{"uid": kept}}}}}},
			waitsForYes(), turn{After: "say", Has: refusedByThem, Text: "The dentist stays."})

		agent.Say("Please add: Lunch with Sam")
		app.Refuse("calendar_write", "Lunch with Sam")
		agent.AwaitReply("It isn't in your calendar.")
		agent.Say("Please add: Lunch with Kim")
		app.Approve("calendar_write", "Lunch with Kim")
		agent.AwaitReply("It is in your calendar.")
		agent.Say("Please take out: Dentist")
		app.Refuse("calendar_write", "Dentist")
		agent.AwaitReply("The dentist stays.")
		if there := titles(); strings.Contains(there, "Lunch with Sam") || !strings.Contains(there, "Lunch with Kim") || !strings.Contains(there, "Dentist") {
			t.Fatalf("%s's calendar elsewhere holds %s", app.Name, there)
		}
		app.AwaitCalendarDay(day, "Dentist", "Lunch with Kim")
	})
}
