//go:build sidecar_alone

package alone

// journey_record_erase_test.go -- a person erases a session from their record, for good (DESIGN-UI.md T9, T38;
// DESIGN-COMPUTE.md 24.10; owner decision 1614): found by its words, counted before the yes, and gone from every list. The
// other session stands as it was.

import (
	"slices"
	"strings"
	"testing"
)

func TestJourneyErasesASession(t *testing.T) {
	t.Parallel()
	const words = "velvet otter lamp"
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		goes := app.StartBot()
		goes.Script(turn{After: "say", Has: words, Text: "I will remember."})
		goes.Say("The gate opens to " + words + ".")
		goes.AwaitReply("I will remember.")
		goes.AwaitIdle()
		goes.Close()
		stays := app.NewBot(privateModel)
		stays.Script(turn{After: "say", Has: "Does it rain", Text: "It stays dry."})
		stays.Say("Does it rain?")
		stays.AwaitReply("It stays dry.")
		stays.AwaitIdle()
		stays.Close()

		app.eraseSession(goes)
		app.awaitErased(goes, stays)
		app.Restart()
		app.AwaitOnline()
		app.awaitErased(goes, stays)
	})
}

// The page Erase, from the row that Privacy has for it: the session by a word of its talk, what goes, and the yes. ur has
// the command.
func (self *App) eraseSession(of *bot) {
	self.t.Helper()
	if self.ur != nil {
		of.run = self.urRunOf(of)
		shown := self.UrAnswering([]typed{urYes}, "record", "erase", "--run="+of.run, "--session")
		if !strings.Contains(shown, "erased ") {
			self.t.Fatalf("ur doesn't say what it erased: %s", shown)
		}
		return
	}
	page := self.Open("RecordErase")
	defer page.Close()
	page.Act("SetQuery", of.talk)
	found := page.Await("the session by its words", func(page Snapshot) bool {
		return page.Text("search") == "complete" && len(page.List("rows")) == 1
	})
	page.Act("Choose", found.List("rows")[0].Text("key"))
	shown := page.Await("what goes", func(page Snapshot) bool { return page.Text("step") == "review" || page.Text("error_id") != "" })
	if !shown.Bool("can_erase") || !slices.ContainsFunc(shown.List("plan.goes"), func(line Snapshot) bool { return line.Text("id") == "messages" && 2 <= line.Number("count") }) {
		self.t.Fatalf("%s doesn't count what goes: %s", self.Name, shown)
	}
	page.Act("Erase", int64(shown.Number("plan.revision")))
	end := page.Await("the end of the erasure", func(page Snapshot) bool {
		step := page.Text("step")
		return step == "done" || step == "partial" || step == "failed"
	})
	if end.Text("step") != "done" || end.Number("erased_count") != shown.Number("plan.entry_count") {
		self.t.Fatalf("%s erased something else than it showed: %s, then %s", self.Name, shown, end)
	}
}

// Waits until no list and no search has the one session, and the other is where it was.
func (self *App) awaitErased(gone *bot, stays *bot) {
	self.t.Helper()
	if self.ur != nil {
		self.awaitUr("the session to be erased", func() bool {
			shown := self.Ur("harness", "runs")
			for _, line := range strings.Split(shown, "\n") {
				if strings.Contains(line, gone.run) && !strings.Contains(line, " erased") {
					return false
				}
			}
			return self.urRunOf(stays) != gone.run && !strings.Contains(shown, gone.name)
		})
		return
	}
	page := self.Open("RecordErase")
	defer page.Close()
	page.Await("the other session alone", func(page Snapshot) bool { return page.Text("read.state") == "content" && len(page.List("rows")) == 1 })
	for _, of := range []*bot{gone, stays} {
		page.Act("SetQuery", of.talk)
		page.Await("the search for "+of.talk, func(page Snapshot) bool {
			return page.Text("query") == of.talk && page.Text("search") == "complete" && (len(page.List("rows")) == 1) == (of == stays)
		})
	}
	sessions := self.Open("Sessions")
	defer sessions.Close()
	sessions.Await("the other session alone", func(page Snapshot) bool { return len(page.List("rows")) == 1 })
}
