//go:build sidecar_alone

package alone

// journey_agents_test.go -- journey D, beside the talk: the plan of a run and its time, several agents that a person speaks
// to by name, and what a run left open for its person.

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// The plan of the journeys, with the walls and the doors in these states.
func paintingPlan(walls string, doors string) call {
	step := func(id string, title string, state string, pass any) map[string]any {
		return map[string]any{"id": id, "title": title, "state": state, "estimate": 5, "pass": pass}
	}
	return call{Name: "work_plan", Arguments: map[string]any{
		"goal": "Paint the house", "ask": "Paint the house blue", "done": "Every wall is blue", "deadline": "propose", "estimate": 10,
		"first_pass": []string{"The walls", "The doors"}, "later": []map[string]any{{"text": "The fence", "why": "It can wait", "kind": "offer"}},
		"steps": []map[string]any{step("walls", "The walls", walls, 1), step("doors", "The doors", doors, 1),
			step("fence", "The fence", "todo", "later"), step("shed", "The shed", "todo", "later")},
	}}
}

// T25, T26, T27, T33: the person sees what the agent understood, its steps with the single items of one, and how far it is;
// they say when the run is due.
func TestJourneyFollowsThePlan(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Has: "the house", Calls: []call{paintingPlan("doing", "todo"), {Name: "work_items", Arguments: map[string]any{"step": "walls", "items": []map[string]any{
				{"id": "north", "name": "The north wall", "state": "done"}, {"id": "south", "name": "The south wall", "state": "failed", "note": "It is wet"}}}}}},
			turn{After: "result", Text: "I begin with the walls.\n", Hold: true},
		)
		bot.Say("Paint the house blue.")
		bot.AwaitReply("I begin with the walls.")
		card := bot.OpenCard()
		defer card.Close()
		if bot.terminal != nil {
			for _, words := range []string{"Paint the house", "The walls · 2 of 2 items finished · 1 failed", "The fence"} {
				bot.AwaitReply(words)
			}
			card.SetDue(time.Now().Add(3 * time.Hour).Truncate(time.Minute))
			app.world.letGo(t, bot.talk)
			return
		}
		understood := card.Await("what the agent understood", func(card Snapshot) bool { return card.Text("intent.goal") == "Paint the house" })
		if understood.Text("intent.done") != "Every wall is blue" || understood.Text("due_from") != "proposal" || len(understood.Texts("intent.first_pass")) != 2 {
			t.Fatalf("%s shows something else than the agent understood: %s", app.Name, understood)
		}
		card.SetDue(time.Now().Add(3 * time.Hour).Truncate(time.Minute))

		plan := bot.OpenPlan()
		defer plan.Close()
		page := plan.Await("the plan at work", func(page Snapshot) bool {
			return len(page.List("steps")) == 4 && stepOf(page, "The walls").Text("state") == "doing" && stepOf(page, "The doors").Text("state") == "todo"
		})
		plan.Act("OpenStep", stepOf(page, "The walls").Text("key"))
		plan.Await("both walls", func(page Snapshot) bool { return len(page.List("items.rows")) == 2 })
		plan.Act("SetItemsState", "failed")
		plan.Await("the wall that failed", func(page Snapshot) bool {
			rows := page.List("items.rows")
			return len(rows) == 1 && rows[0].Text("name") == "The south wall" && rows[0].Text("note") == "It is wet"
		})
		plan.Act("CloseStep")
		app.world.letGo(t, bot.talk)
		bot.AwaitIdle()

		bot.Script(
			turn{After: "say", Has: "and now", Calls: []call{paintingPlan("done", "done")}},
			turn{After: "result", Text: "The first part is done."},
		)
		bot.Say("How far are you, and now?")
		bot.AwaitReply("The first part is done.")
		plan.Await("the plan's progress", func(page Snapshot) bool {
			return stepOf(page, "The walls").Text("state") == "done" && stepOf(page, "The doors").Text("state") == "done" && 0 < len(page.List("changes"))
		})
	})
}

// T25: the later work goes in the order that the person gives it.
func TestJourneyOrdersThePlan(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.Script(
			turn{After: "say", Calls: []call{paintingPlan("doing", "todo")}},
			turn{After: "result", Text: "I begin with the walls.\n", Hold: true},
		)
		bot.Say("Paint the house blue.")
		bot.AwaitReply("I begin with the walls.")
		card := bot.OpenCard()
		defer card.Close()
		card.MoveStep("The shed", "The fence")
		app.world.letGo(t, bot.talk)
	})
}

// T5, T6, T8: an agent starts another one. The person sees both and which started the other, and speaks to it by its name.
func TestJourneySpeaksToAnAgentByItsName(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		name, helper := bot.LaunchHelper()
		feed := app.OpenFeed()
		defer feed.Close()
		feed.AwaitAgents(name)
		if app.ur == nil {
			page := app.Open("Agent", name)
			defer page.Close()
			page.Await("the helper's own page", func(page Snapshot) bool {
				return page.Text("facts.name") == name && page.Text("facts.parent_name") != "" && page.Bool("can_message")
			})
		}
		app.world.script(t, helper, turn{After: "say", Has: "without the brown", Text: "Then there are five."})
		feed.Tell(name, "And without the brown ones? ("+helper+")")
		heard := app.world.awaitHeard(t, helper, "the person's words to the helper", func(heard *modelHeard) bool { return heard.Left == 0 })
		if last := heard.Asks[len(heard.Asks)-1]; !strings.Contains(last.Text, "without the brown ones?") {
			t.Fatalf("%s's helper heard something else from its person: %+v", app.Name, last)
		}
	})
}

// T5, T8: the person ends an agent of theirs for good on the device that it works on, and it leaves their lists. No other
// agent can do that.
func TestJourneyEndsAnAgent(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		name, _ := bot.LaunchHelper()
		feed := app.OpenFeed()
		defer feed.Close()
		feed.AwaitAgents(name)
		bot.Hears([]call{{Name: "ur", Arguments: map[string]any{"command": "agents revoke " + name}}})
		bot.Hears([]call{{Name: "bash", Arguments: map[string]any{"command": "yes | ur agents revoke " + name}}})
		feed.End(name)
		app.Restart()
		app.AwaitOnline()
		again := app.OpenFeed()
		defer again.Close()
		again.AwaitGone(name)
	})
}

// T35, T36, T37: a run leaves two questions and a problem for its person. They drop a question and take it back, say that the
// problem is gone, and answer the other question after a restart: the same agent goes on with it.
func TestJourneyFinishesWhatIsLeftOpen(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		wall, hedge, ladder := "Which wall gets the ivy?", "When is the hedge cut?", "There is no ladder"
		bot.Script(
			turn{After: "say", Has: "the garden", Calls: []call{
				{Name: "thread_file", Arguments: map[string]any{"threads": []map[string]any{
					{"kind": "question", "title": wall, "why": "Both walls are free.", "next": "Name a wall"},
					{"kind": "question", "title": hedge, "why": "It began to rain.", "next": "Name a day"}}}},
				{Name: "report_problem", Arguments: map[string]any{"what": ladder, "why": "The top can't be reached.", "blocks": false}}}},
			turn{After: "result", Text: "The rest waits for you."},
		)
		bot.Say("Tidy the garden.")
		bot.AwaitReply("The rest waits for you.")
		bot.AwaitIdle()

		open := app.OpenLeftOpen()
		if app.ur == nil {
			open.page.Await("three things left open", func(page Snapshot) bool {
				return page.Number("question_count") == 2 && page.Number("problem_count") == 1
			})
		}
		open.Decide("Drop", hedge, "")
		open.Decide("Restore", hedge, "")
		open.Decide("Finish", ladder, "")
		open.Close()

		bot.Close()
		app.Restart()
		app.AwaitOnline()
		bot.Reopen()
		open = app.OpenLeftOpen()
		defer open.Close()
		bot.Script(turn{After: "say", Has: "The south wall", Text: "Then the ivy goes to the south."})
		open.Decide("Finish", wall, "The south wall")
		bot.AwaitReply("Then the ivy goes to the south.")
		if app.ur != nil {
			if shown := app.Ur("threads"); !strings.Contains(shown, hedge) {
				t.Fatalf("ur lost the question that its person took back: %s", shown)
			}
			return
		}
		open.Await(hedge, "open")
		open.Await(ladder, "finished")
		open.Await(wall, "finished")
	})
}

// T35, T36, T37, kind 32: a run leaves two branches. Their person sees what a merge does and approves it; the other one is dropped with what
// it holds, and comes back.
func TestJourneyFinishesABranchThatWasLeft(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		app.AddApprovalKey()
		leave := func(branch string, title string, content string) []call {
			return []call{
				git("-C", "book", "switch", "-c", branch, "main")[0], write("book/"+branch+".txt", content)[0], git("-C", "book", "add", "-A")[0],
				git("-C", "book", "commit", "-m", title)[0], git("-C", "book", "switch", "main")[0],
				{Name: "thread_file", Arguments: map[string]any{"threads": []map[string]any{{"kind": "work", "title": title, "why": "You decide.",
					"next": "Merge it", "where": map[string]any{"repository": "book", "branch": branch}}}}},
			}
		}
		first := []call{write("book/cake.txt", "Flour and eggs\n")[0], git("-C", "book", "init")[0], git("-C", "book", "add", "-A")[0], git("-C", "book", "commit", "-m", "Cake")[0]}
		bot.Script(
			turn{After: "say", Has: "two more recipes", Calls: slices.Concat(first, leave("plums", "A cake with plums", "Plums\n"), leave("pears", "A cake with pears", "Pears\n"))},
			turn{After: "result", Text: "Both wait for you."},
		)
		bot.Say("Write my cake down, and two more recipes that I may not want.")
		bot.AwaitReply("Both wait for you.")
		bot.AwaitIdle()
		open := app.OpenLeftOpen()
		defer open.Close()
		open.Merge("A cake with plums")
		open.Decide("Drop", "A cake with pears", "")
		open.Decide("Restore", "A cake with pears", "")
		bot.Script(
			turn{After: "say", Has: "which cakes", Calls: []call{git("-C", "book", "show", "main:plums.txt")[0], git("-C", "book", "log", "--oneline", "main")[0], git("-C", "book", "log", "--oneline", "pears")[0]}},
			turn{After: "result", Has: "A cake with pears", Text: "All three are there."},
		)
		bot.Say("Look which cakes there are.")
		bot.AwaitReply("All three are there.")
		for _, ask := range bot.AwaitScriptEnd().Asks {
			if strings.Contains(ask.Text, "fatal:") {
				t.Fatalf("%s's agent misses a branch: %+v", app.Name, ask)
			}
		}
	})
}
