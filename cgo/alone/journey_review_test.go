//go:build sidecar_alone

package alone

// journey_review_test.go -- journey D, a second look: another model reads what an agent is about to send. Its word is no
// permission. What didn't pass waits for the person, who still approves the act itself.

import (
	"strings"
	"testing"
	"time"
)

// The appointment that the agents of these journeys make.
func appointment(title string) []call {
	return []call{{Name: "calendar_add", Arguments: map[string]any{"events": []map[string]any{
		{"title": title, "start": "2027-03-02T12:00:00+01:00", "end": "2027-03-02T13:00:00+01:00", "time_zone": "Europe/Berlin"}}}}}
}

// T69, T70: the person switches the review on. A delivery that doesn't pass is stopped by them, and another one sent anyway,
// after the approval that it needs in any case.
func TestJourneyHasADeliveryReviewed(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		app.AddApprovalKey()
		outside := app.world.addCalendar(t, "dana-"+app.kind+"-review", "word-for-the-app")
		app.LinkCalendar("home", outside)
		bot.Script(turn{After: "say", Text: "I am here."})
		bot.Say("Are you there?")
		bot.AwaitReply("I am here.")
		bot.AwaitIdle()
		bot.SetReviewer("auto")

		bot.Script(turn{After: "say", Has: "Sam", Calls: appointment("Lunch with Sam")}, reviewOf("Please add: Lunch with Sam", "Sam is away that day."))
		bot.Say("Please add: Lunch with Sam")
		bot.AnswerReview(stopDelivery, "Sam is away that day.", "Is the day free?")
		bot.AwaitScriptEnd()
		app.requireNoRequest("calendar_write")

		bot.Script(turn{After: "say", Has: "Kim", Calls: appointment("Lunch with Kim")}, reviewOf("Please add: Lunch with Kim", "Noon is taken."),
			waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "Lunch is in your calendar."})
		bot.Say("Please add: Lunch with Kim")
		bot.AnswerReview(sendAnyway, "Noon is taken.")
		app.Approve("calendar_write", "Lunch with Kim")
		bot.AwaitReply("Lunch is in your calendar.")
		if there := strings.Join(app.world.events(t, outside), "\n"); strings.Contains(there, "Lunch with Sam") || !strings.Contains(there, "Lunch with Kim") {
			t.Fatalf("%s's calendar elsewhere holds %s", app.Name, there)
		}
	})
}

// T70: the agent tries again with what the reviewer found, and passes. With the review off, nobody else reads its work.
func TestJourneyTriesAReviewedDeliveryAgain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		app.AddApprovalKey()
		outside := app.world.addCalendar(t, "dana-"+app.kind+"-again", "word-for-the-app")
		app.LinkCalendar("home", outside)
		bot.Script(turn{After: "say", Text: "I am here."})
		bot.Say("Are you there?")
		bot.AwaitReply("I am here.")
		bot.AwaitIdle()
		bot.SetReviewer("auto")

		bot.Script(turn{After: "say", Has: "Lee", Calls: appointment("Lunch with Lee")}, reviewOf("Please add: A meal with Lee", "Noon is taken."),
			turn{After: "say", Has: "Noon is taken.", Calls: appointment("Dinner with Lee")}, reviewOf("Please add: A meal with Lee", ""),
			waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "Dinner is in your calendar."})
		bot.Say("Please add: A meal with Lee")
		bot.AnswerReview(tryAgain, "Noon is taken.")
		app.Approve("calendar_write", "Dinner with Lee")
		bot.AwaitReply("Dinner is in your calendar.")
		if there := strings.Join(app.world.events(t, outside), "\n"); strings.Contains(there, "Lunch with Lee") || !strings.Contains(there, "Dinner with Lee") {
			t.Fatalf("%s's calendar elsewhere holds %s", app.Name, there)
		}
		bot.awaitReviews(false, true)
		bot.AwaitIdle()

		bot.SetReviewer("none")
		before := len(bot.Heard().Beside)
		bot.Script(turn{After: "say", Has: "Ann", Calls: appointment("Tea with Ann")}, waitsForYes(), turn{After: "say", Has: refusedByThem, Text: "No tea, then."})
		bot.Say("Please add: Tea with Ann")
		app.Refuse("calendar_write", "Tea with Ann")
		bot.AwaitReply("No tea, then.")
		if heard := bot.Heard(); len(heard.Beside) != before {
			t.Fatalf("%s's agent had its work read by a model that its person switched off: %+v", app.Name, heard.Beside)
		}
	})
}

// T71, kind 31: a program delivers while nobody watches, and its work doesn't pass. It waits for the person, who drops one
// and sends the other, which then asks for its own approval.
func TestJourneyDecidesAHeldDelivery(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		app.AddApprovalKey()
		outside := app.world.addCalendar(t, "dana-"+app.kind+"-held", "word-for-the-app")
		app.LinkCalendar("home", outside)
		bot.Script(turn{After: "say", Calls: appointment("Lunch with Kim")}, waitsForYes(), turn{After: "say", Has: refusedByThem, Text: "Not today, then."})
		bot.Say("Please add: A meal with Kim")
		app.Refuse("calendar_write", "Lunch with Kim")
		bot.AwaitReply("Not today, then.")
		bot.AwaitIdle()
		program := bot.Program()

		due := func(title string, finding string) {
			bot.Script(turn{After: "say", Calls: appointment(title)}, reviewOf("Please add: A meal with Kim", finding), waitsForYes())
			made := program.Schedule(time.Now().Add(3 * time.Minute).Truncate(time.Minute))
			app.Approve("program_schedule")
			if !made.AwaitEnd() {
				t.Fatalf("%s keeps no schedule that the person approved", app.Name)
			}
		}
		due("Breakfast with Kim", "Kim sleeps late.")
		app.DecideHeldDelivery(false, "Kim sleeps late.", "Breakfast with Kim")
		app.requireNoRequest("calendar_write")

		due("Dinner with Kim", "The evening is taken.")
		app.DecideHeldDelivery(true, "The evening is taken.", "Dinner with Kim")
		bot.Script(turn{After: "say", Has: approvedAndRan, Text: "Dinner is in the calendar."})
		app.Approve("calendar_write", "Dinner with Kim")
		for end := time.Now().Add(waitTimeout); ; time.Sleep(time.Second) {
			there := strings.Join(app.world.events(t, outside), "\n")
			if strings.Contains(there, "Breakfast with Kim") {
				t.Fatalf("%s delivers what its person dropped: %s", app.Name, there)
			}
			if strings.Contains(there, "Dinner with Kim") {
				return
			}
			if !time.Now().Before(end) {
				t.Fatalf("%s's calendar elsewhere holds %s", app.Name, there)
			}
		}
	})
}
