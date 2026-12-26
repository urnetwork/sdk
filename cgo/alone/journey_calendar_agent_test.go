//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// The person's agent changes their calendar only with their yes, each time (gate.txt row 25, 15-MAIL.md §23.6 to §23.9): after a
// no nothing is there, after a yes the event is, and a removal asks again.
func TestJourneyAnAgentChangesTheCalendar(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent := app.StartBot()
		app.AddApprovalKey()
		outside := app.world.addCalendar(t, "dana-"+app.Name+"-agent", "word-for-the-app")
		kept := app.world.addEvent(t, outside, "Dentist", "2027-03-02T09:00:00Z")
		app.LinkCalendar("home", outside)

		titles := func() string { return strings.Join(app.world.events(t, outside), "\n") }
		add := func(title string) turn {
			return turn{After: "say", Has: title, Calls: []call{{Name: "calendar_add", Arguments: map[string]any{"events": []map[string]any{
				{"title": title, "start": "2027-03-02T12:00:00", "end": "2027-03-02T13:00:00", "time_zone": "Europe/Berlin"}}}}}}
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
		if events := app.CalendarDay("2027-03-02"); len(events) != 2 {
			t.Fatalf("%s lists %+v", app.Name, events)
		}
	})
}
