//go:build sidecar_alone

package alone

// journey_proposed_test.go -- an agent plans, and the person's calendar stays theirs.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// §23.11: with no calendar linked the agent's events aren't lost. Each stands on a card: one the person adds to their own
// calendar app, one they don't want. The answers hold after a restart, and a no can be taken back.
func TestJourneyTakesAnEventThatAnAgentProposed(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, day := app.StartBot(), soonDay()
		event := func(title string) map[string]any {
			return map[string]any{"title": title, "start": day + "T12:00:00+01:00", "end": day + "T13:00:00+01:00", "time_zone": "Europe/Berlin", "attendees": []string{"sam@example.com"}}
		}
		agent.Script(turn{After: "say", Has: "Plan my lunches", Calls: []call{{Name: "calendar_add",
			Arguments: map[string]any{"events": []map[string]any{event("Lunch with Sam"), event("Lunch with Kim")}}}}},
			turn{After: "result", Text: "No calendar took them: add them yourself."})
		agent.Say("Plan my lunches")
		agent.AwaitReply("No calendar took them: add them yourself.")
		agent.AwaitIdle()

		require := func(file string) {
			t.Helper()
			if !strings.Contains(file, "SUMMARY:Lunch with Sam") || strings.Contains(file, "sam@example.com") || strings.Contains(file, "METHOD:") {
				t.Fatalf("%s gives the calendar app %s", app.Name, file)
			}
		}
		if app.ur != nil {
			run, path := app.urRunOf(agent), filepath.Join(app.directory, "lunch.ics")
			app.Ur("calendar", "proposed", run, "1", "--out="+path)
			file, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			require(string(file))
			app.Ur("calendar", "proposed", run, "2", "--no")
			app.Restart()
			app.AwaitOnline()
			if shown := app.Ur("calendar", "proposed", run); !strings.Contains(shown, "Lunch with Kim") || strings.Count(shown, "not wanted") != 1 {
				t.Fatalf("ur forgot the answers: %s", shown)
			}
			app.Ur("calendar", "proposed", run, "2", "--undo")
			if shown := app.Ur("calendar", "proposed", run); strings.Contains(shown, "not wanted") {
				t.Fatalf("ur doesn't take the no back: %s", shown)
			}
			return
		}
		offer := agent.AwaitProposed()
		card := app.OpenProposed(offer)
		require(card.Add("Lunch with Sam"))
		card.page.Act("Decline", card.Await("Lunch with Kim", "open").Text("id"))
		card.Await("Lunch with Kim", "declined")
		// it shows an answer at once and keeps it a moment later: opened again, it says what is kept
		app.Until("keeping both answers", func() bool {
			again := app.OpenProposed(offer)
			defer again.page.Close()
			page := again.page.Await("the events", func(page Snapshot) bool { return page.Text("read.state") == "content" })
			return page.Row("events", "title", "Lunch with Sam").Text("state_id") == "opened" &&
				page.Row("events", "title", "Lunch with Kim").Text("state_id") == "declined"
		})
		app.Restart()
		app.AwaitOnline()
		card = app.OpenProposed(offer)
		card.Await("Lunch with Sam", "opened")
		card.page.Act("Undo", card.Await("Lunch with Kim", "declined").Text("id"))
		card.Await("Lunch with Kim", "open")
	})
}
