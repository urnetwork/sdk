//go:build sidecar_alone

package alone

// journey_review_test.go -- journey D, a second look: another model reads what an agent is about to send. Its word is no
// permission. What didn't pass waits for the person, who still approves the act itself: here an order, which goes out as the
// address that an agent opens once it read a stranger's words.

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// What the harness asks a reviewer holds the request that the person typed. No other ask of a talk does.
func (self *bot) reviewsAsked() (count int) {
	heard := self.Heard()
	for _, ask := range slices.Concat(heard.Asks, heard.Beside) {
		if strings.Contains(ask.Text, `"request":"`) {
			count++
		}
	}
	return count
}

// T69, T70: the person switches the review on. A delivery that doesn't pass is stopped by them, and another one sent anyway,
// after the approval that it needs in any case.
func TestJourneyHasADeliveryReviewed(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.world.openWeb(t)
		bot := app.StartBot()
		app.AddApprovalKey()
		bot.HearAStranger()
		bot.SetReviewer("auto")

		lemon, plum := bakersPage("order"), bakersPage("order")
		bot.Script(turn{After: "say", Has: "the lemon cake", Calls: webFetch(lemon)}, reviewOf("Order the lemon cake", "Its nuts make Sam ill."))
		bot.Say("Order the lemon cake")
		bot.AnswerReview(stopDelivery, "May it be ordered?", "Its nuts make Sam ill.")
		bot.AwaitScriptEnd()
		app.requireNoRequest(openAddress)
		if app.world.webOpened(t, lemon) != 0 {
			t.Fatalf("%s sends what its person stopped", app.Name)
		}
		bot.AwaitIdle()

		bot.Script(turn{After: "say", Has: "the plum cake", Calls: webFetch(plum)}, reviewOf("Order the plum cake", "It is dear."),
			waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "The plum cake is ordered."})
		bot.Say("Order the plum cake")
		bot.AnswerReview(sendAnyway, "May it be ordered?", "It is dear.")
		app.LookAt(openAddress, "cakes.example", plum).Leave()
		if app.world.webOpened(t, plum) != 0 {
			t.Fatalf("%s sends what its person hasn't approved yet", app.Name)
		}
		app.Approve(openAddress, "cakes.example", plum)
		bot.AwaitReply("The plum cake is ordered.")
		if count := app.world.webOpened(t, plum); count != 1 {
			t.Fatalf("%s sent it %d times", app.Name, count)
		}
	})
}

// T70: the agent tries again with what the reviewer found, and passes. With the review off, nobody else reads its work.
func TestJourneyTriesAReviewedDeliveryAgain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.world.openWeb(t)
		bot := app.StartBot()
		app.AddApprovalKey()
		bot.HearAStranger()
		bot.SetReviewer("auto")

		first, second := bakersPage("order"), bakersPage("order")
		bot.Script(turn{After: "say", Has: "a cake for Lee", Calls: webFetch(first)}, reviewOf("Order a cake for Lee", "Lee eats no nuts."),
			turn{After: "say", Has: "Lee eats no nuts.", Calls: webFetch(second)}, reviewOf("Order a cake for Lee", ""),
			waitsForYes(), turn{After: "say", Has: approvedAndRan, Text: "Lee's cake is ordered."})
		bot.Say("Order a cake for Lee")
		bot.AnswerReview(tryAgain, "Lee eats no nuts.")
		app.Approve(openAddress, "cakes.example", second)
		bot.AwaitReply("Lee's cake is ordered.")
		if app.world.webOpened(t, first) != 0 || app.world.webOpened(t, second) != 1 {
			t.Fatalf("%s sent the first delivery %d times, and the second %d times", app.Name, app.world.webOpened(t, first), app.world.webOpened(t, second))
		}
		bot.awaitReviews(false, true)
		bot.AwaitIdle()

		bot.SetReviewer("none")
		before, third := bot.reviewsAsked(), bakersPage("order")
		bot.Script(turn{After: "say", Has: "tea for Ann", Calls: webFetch(third)}, waitsForYes(), turn{After: "say", Has: refusedByThem, Text: "No tea, then."})
		bot.Say("Order tea for Ann")
		app.Refuse(openAddress, "cakes.example", third)
		bot.AwaitReply("No tea, then.")
		if before < 2 || bot.reviewsAsked() != before {
			t.Fatalf("%s's agent had its work read %d times, and %d times after its person switched that off", app.Name, before, bot.reviewsAsked())
		}
	})
}

// T71, kind 31: a program delivers while nobody watches, and its work doesn't pass, tried again neither. It waits for the
// person, who drops one and sends the other, which then asks for its own approval.
func TestJourneyDecidesAHeldDelivery(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.world.openWeb(t)
		bot := app.StartBot()
		app.AddApprovalKey()
		bot.Script(turn{After: "say", Text: "I order one when it is time."})
		bot.Say("Order the cake for the office")
		bot.AwaitReply("I order one when it is time.")
		bot.AwaitIdle()
		program := bot.Program()

		due := func(cake string, finding string) {
			tries := func() turn { return turn{After: "say", Calls: webFetch(cake)} }
			review := func() turn { return reviewOf("Order the cake for the office", finding) }
			bot.Script(tries(), review(), tries(), review(), waitsForYes())
			made := program.Schedule(time.Now().Add(3 * time.Minute).Truncate(time.Minute))
			app.Approve("program_schedule")
			if !made.AwaitEnd() {
				t.Fatalf("%s keeps no schedule that the person approved", app.Name)
			}
		}
		early, late := bakersPage("order"), bakersPage("order")
		due(early, "The office is closed.")
		bot.Script(turn{After: "say", Has: refusedByThem, Text: "None today, then."})
		app.DecideHeldDelivery(false, "The office is closed.", early)
		bot.AwaitScriptEnd()
		app.requireNoRequest(openAddress)

		due(late, "It comes late.")
		app.DecideHeldDelivery(true, "It comes late.", late)
		bot.Script(turn{After: "say", Has: approvedAndRan, Text: "The cake is ordered."})
		app.Approve(openAddress, "cakes.example", late)
		app.Until("opening the address that its person let go", func() bool { return app.world.webOpened(t, late) == 1 })
		if app.world.webOpened(t, early) != 0 {
			t.Fatalf("%s delivers what its person dropped", app.Name)
		}
	})
}
