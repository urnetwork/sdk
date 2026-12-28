//go:build sidecar_alone

package alone

// agents_test.go -- what a person sees of their agents beside the talk: the plan of a run and when it is due, all agents with
// what they say to each other, and what a run left open.

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// Waits until a command of ur's shows what is means.
func (self *App) awaitShown(what string, is func(shown string) bool, args ...string) {
	self.t.Helper()
	self.awaitUr(what, func() bool { return is(self.Ur(args...)) })
}

// The run of the session on the screen.
func (self *bot) runId() string {
	self.app.t.Helper()
	page := self.screen.Await("the run", func(page Snapshot) bool { return page.Text("session.run_id") != "" })
	return page.Text("session.run_id")
}

// The bot starts a helper, which has done its work and waits. talk is the helper's own, with a word more than its parent's.
func (self *bot) LaunchHelper() (name string, talk string) {
	self.app.t.Helper()
	talk = newTalk() + "helper"
	name = "counter-" + strings.ToLower(talk[4:10])
	self.Script(
		turn{After: "say", Has: "the leaves", Calls: []call{{Name: "agent_launch", Arguments: map[string]any{"name": name, "model": privateModelWhole, "instructions": "Count the leaves (" + talk + ")"}}}},
		turn{After: "result", Calls: []call{{Name: "agent_wait", Arguments: map[string]any{"agent": name}}}},
		turn{After: "result", Has: "There are seven leaves.", Text: "My helper counted seven."},
	)
	self.app.world.script(self.app.t, talk, turn{After: "say", Text: "There are seven leaves."})
	self.Say("How many are the leaves?")
	self.AwaitReply("My helper counted seven.")
	self.AwaitIdle()
	return name, talk
}

// The run's plan, opened from its bar.
func (self *bot) OpenPlan() *View {
	self.app.t.Helper()
	return self.app.Open("RunPlan", self.agentId, self.runId())
}

// A step of the plan by its title.
func stepOf(page Snapshot, title string) Snapshot {
	for _, step := range page.List("steps") {
		if step.Text("title") == title {
			return step
		}
	}
	return Snapshot{}
}

// The run's card: what the agent understood, and when it is due.
type runCard struct {
	bot  *bot
	page *View
}

func (self *bot) OpenCard() *runCard {
	self.app.t.Helper()
	card := &runCard{bot: self}
	if self.app.ur == nil {
		card.page = self.app.Open("RunDeadline")
		card.page.Act("SetAgent", self.agentId)
	}
	return card
}

func (self *runCard) Await(what string, is func(card Snapshot) bool) Snapshot {
	self.bot.app.t.Helper()
	page := self.page.Await(what, func(page Snapshot) bool {
		if page.Text("failed_act") != "" {
			self.bot.app.t.Fatalf("%s refuses a change of the run: %s", self.bot.app.Name, page)
		}
		card, _ := page["card"].(map[string]any)
		return page.Text("act") == "" && card != nil && is(card)
	})
	return page["card"].(map[string]any)
}

// The person says when the run is due.
func (self *runCard) SetDue(due time.Time) {
	app := self.bot.app
	app.t.Helper()
	if self.page == nil {
		app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "harness", "deadline", self.bot.name, "change", due.Format(time.RFC3339))
		if shown := app.Ur("harness", "deadline", self.bot.name); !strings.Contains(shown, due.Local().Format("3:04 pm")) {
			app.t.Fatalf("ur's run isn't due at %s: %s", due.Local().Format("3:04 pm"), shown)
		}
		return
	}
	card := self.Await("a run whose time can be changed", func(card Snapshot) bool { return card.Bool("can_change_due") })
	self.page.Act("SetDue", card.Text("run_id"), int64(card.Number("revision")), due.UnixMilli())
	self.Await("the person's time", func(card Snapshot) bool {
		return card.Text("due_from") == "person" && int64(card.Number("due_millis")) == due.UnixMilli()
	})
}

// A step of a run's plan as ur harness plan shows it: its number, and its title without what follows it.
var planStepPattern = regexp.MustCompile(`(?m)^ +(\d+)  \[[^\]]+\] (.+?)(?: · .*)?\r?$`)

// The person moves the later step called title before another.
func (self *runCard) MoveStep(title string, before string) {
	app := self.bot.app
	app.t.Helper()
	if self.page == nil {
		// each step by the number in front of it, in the plan's order
		numbers := func(shown string) (numbers map[string]string, titles []string) {
			numbers = map[string]string{}
			for _, row := range planStepPattern.FindAllStringSubmatch(shown, -1) {
				numbers[row[2]], titles = row[1], append(titles, row[2])
			}
			return numbers, titles
		}
		shown := app.Ur("harness", "plan", self.bot.name)
		steps, _ := numbers(shown)
		if steps[title] == "" || steps[before] == "" {
			app.t.Fatalf("ur's plan has no step %q or %q: %s", title, before, shown)
		}
		app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "harness", "plan", self.bot.name, "move", steps[title], "--before="+steps[before])
		shown = app.Ur("harness", "plan", self.bot.name)
		if _, titles := numbers(shown); slices.Index(titles, title) < 0 || slices.Index(titles, title)+1 != slices.Index(titles, before) {
			app.t.Fatalf("ur didn't move %q before %q: %s", title, before, shown)
		}
		return
	}
	ids := map[string]string{}
	order := func(card Snapshot) (titles []string) {
		for _, step := range card.List("movable") {
			titles = append(titles, step.Text("title"))
			ids[step.Text("title")] = step.Text("step_id")
		}
		return titles
	}
	card := self.Await("the steps to move", func(card Snapshot) bool {
		titles := order(card)
		return slices.Contains(titles, title) && slices.Contains(titles, before)
	})
	self.page.Act("MoveStep", card.Text("run_id"), int64(card.Number("revision")), ids[title], ids[before])
	self.Await(title+" before "+before, func(card Snapshot) bool {
		titles := order(card)
		return slices.Index(titles, title)+1 == slices.Index(titles, before)
	})
}

func (self *runCard) Close() {
	self.bot.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}

// The feed: every agent of the person's, and what they say.
type feed struct {
	app  *App
	page *View
}

func (self *App) OpenFeed() *feed {
	self.t.Helper()
	made := &feed{app: self}
	if self.ur == nil {
		made.page = self.Open("AgentsFeed")
	}
	return made
}

func (self *feed) AwaitAgents(names ...string) {
	self.app.t.Helper()
	if self.page == nil {
		self.app.awaitShown("the agents "+strings.Join(names, ", "), func(shown string) bool {
			return !slices.ContainsFunc(names, func(name string) bool { return !strings.Contains(shown, name) })
		}, "agents", "ls")
		return
	}
	self.page.Await("the agents "+strings.Join(names, ", "), func(page Snapshot) bool {
		return !slices.ContainsFunc(names, func(name string) bool {
			return !slices.ContainsFunc(page.List("agents"), func(agent Snapshot) bool { return agent.Text("key") == name })
		})
	})
}

// The person writes to the agent called name, as its row's Message does.
func (self *feed) Tell(name string, text string) {
	self.app.t.Helper()
	if self.page == nil {
		self.app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "agents", "send", name, text)
		return
	}
	self.page.Act("MessageAgent", name)
	draft := self.page.Await("a message to "+name, func(page Snapshot) bool { return strings.HasPrefix(page.Text("draft"), "@"+name) })
	words := strings.TrimRight(draft.Text("draft"), " ") + " " + text
	self.page.Act("SetDraft", words, len(words))
	self.page.Await("a message for "+name+" alone", func(page Snapshot) bool {
		return page.Text("draft") == words && page.Bool("can_send") && slices.Equal(page.Texts("recipients.names"), []string{name})
	})
	self.page.Act("Send")
	end := self.page.Await("the message's way", func(page Snapshot) bool {
		return !page.Bool("sending") && page.Text("draft") != words || page.Text("send_outcome") != ""
	})
	if end.Text("send_outcome") != "" {
		self.app.t.Fatalf("%s's message doesn't reach %s: %s", self.app.Name, name, end)
	}
}

// The agent of the feed's strip called name.
func agentOf(page Snapshot, name string) Snapshot {
	for _, agent := range page.List("agents") {
		if agent.Text("key") == name {
			return agent
		}
	}
	return nil
}

// The person ends the agent called name, as the button on its page does once they said yes.
func (self *feed) End(name string) {
	app := self.app
	app.t.Helper()
	if self.page == nil {
		app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "agents", "revoke", name)
		self.AwaitGone(name)
		return
	}
	self.page.Await("the end of "+name+" to choose", func(page Snapshot) bool { return agentOf(page, name).Bool("can_end") })
	page := app.Open("Agent", name)
	defer page.Close()
	page.Await("End agent", func(page Snapshot) bool { return page.Bool("can_end") })
	page.Act("End")
	end := page.Await("what came of the end", func(page Snapshot) bool { return page.Text("end_outcome") != "" })
	if end.Text("end_outcome") != "done" {
		app.t.Fatalf("%s doesn't end %s: %s", app.Name, name, end)
	}
	page.Await("an agent that has ended", func(page Snapshot) bool {
		return page.Bool("facts.retired") && !page.Bool("can_end") && !page.Bool("can_message")
	})
	self.AwaitGone(name)
}

// Waits until no agent called name is among the person's.
func (self *feed) AwaitGone(name string) {
	self.app.t.Helper()
	if self.page == nil {
		self.app.awaitShown("no agent "+name, func(shown string) bool {
			return !slices.ContainsFunc(strings.Split(shown, "\n"), func(line string) bool { return strings.HasPrefix(line, name) })
		}, "agents", "ls")
		return
	}
	self.page.Await("no agent "+name, func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("agents_read.state")) && agentOf(page, name) == nil
	})
}

func (self *feed) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}

// What is left open, by its title.
type leftOpen struct {
	app  *App
	page *View
}

func (self *App) OpenLeftOpen() *leftOpen {
	self.t.Helper()
	made := &leftOpen{app: self}
	if self.ur == nil {
		made.page = self.Open("LeftOpen")
		made.page.Act("SetLooking", true)
	}
	return made
}

func openItemOf(page Snapshot, title string) Snapshot {
	for _, row := range page.List("rows") {
		if row.Text("title") == title {
			return row
		}
	}
	return Snapshot{}
}

// Waits until the item called title stands there with that state: open, finished or dropped.
func (self *leftOpen) Await(title string, state string) Snapshot {
	self.app.t.Helper()
	row := Snapshot{}
	self.page.Await(title+", "+state, func(page Snapshot) bool {
		row = openItemOf(page, title)
		return row.Text("state") == state
	})
	return row
}

// The id that ur gives the item, which stands before its title.
func (self *leftOpen) urId(title string) string {
	self.app.t.Helper()
	id := ""
	self.app.awaitShown("the open item "+title, func(shown string) bool {
		for _, line := range strings.Split(shown, "\n") {
			// a problem says that it is one
			if before, _, found := strings.Cut(strings.Replace(line, "  Problem: ", "  ", 1), "  "+title); found {
				id = strings.TrimSpace(before)
				return id != ""
			}
		}
		return false
	}, "threads")
	return id
}

// One choice about an item: Finish, Drop or Restore, reviewed and then confirmed. words are the answer to a question.
func (self *leftOpen) Decide(verb string, title string, words string) {
	self.app.t.Helper()
	if self.page == nil {
		answers := []typed{}
		if words != "" {
			answers = append(answers, typed{prompt: "Enter your answer or leave blank to cancel. ", answer: words})
		}
		answers = append(answers, typed{prompt: "Confirm " + strings.ToLower(verb) + "? [y/N] ", answer: "y"})
		self.app.UrAnswering(answers, "threads", strings.ToLower(verb), self.urId(title))
		return
	}
	self.review(verb, title)
	if words != "" {
		self.page.Await("a question to answer", func(page Snapshot) bool { return page.Text("review.need_id") == "answer" })
		self.page.Act("SetAnswer", words)
		review := self.page.Await("the answer to look at", func(page Snapshot) bool {
			return page.Text("review.answer") == words && page.Bool("review.can_review_answer")
		})
		self.page.Act("ReviewAnswer", int64(review.Number("review.version")))
	}
	self.requireDone(verb, title, self.confirm(verb))
}

// What the work is called that a run left on its own branch as it ended.
var savedPattern = regexp.MustCompile(`Work saved on ur/[0-9a-f]{32}/open`)

// Waits until a run's saved work stands there beside known, and answers its title.
func (self *leftOpen) awaitSaved(known []string) (title string) {
	self.app.t.Helper()
	saved := func(titles []string) bool {
		at := slices.IndexFunc(titles, func(title string) bool { return !slices.Contains(known, title) })
		if 0 <= at {
			title = titles[at]
		}
		return 0 <= at
	}
	if self.page == nil {
		self.app.awaitShown("the work that a run left", func(shown string) bool { return saved(savedPattern.FindAllString(shown, -1)) }, "threads")
		return title
	}
	self.page.Await("the work that a run left", func(page Snapshot) bool {
		titles := []string{}
		for _, row := range page.List("rows") {
			titles = append(titles, savedPattern.FindAllString(row.Text("title"), 1)...)
		}
		return saved(titles)
	})
	return title
}

// Finish for a branch: the person takes a merge where they are asked how it goes in, sees what it does, and approves it with the
// device's unlock.
func (self *leftOpen) Merge(title string, asks bool) {
	self.app.t.Helper()
	const kind = "threads_finish"
	if self.page == nil {
		screen := self.app.Terminal("threads", "finish", self.urId(title))
		if asks {
			screen.Await("Choose merge or pull. Leave blank to cancel.")
			screen.Type("merge")
		}
		screen.Await("Confirm finish? [y/N]")
		screen.Type("y")
		self.app.Approve(kind)
		screen.AwaitEnd()
		return
	}
	self.review("Finish", title)
	if asks {
		review := self.page.Await("how to finish the branch", func(page Snapshot) bool {
			return page.Text("review.need_id") == "practice" && page.Bool("review.can_set_practice")
		})
		self.page.Act("SetPractice", int64(review.Number("review.version")), "merge")
	}
	self.page.Await("what a merge does", func(page Snapshot) bool {
		return page.Text("review.practice") == "merge" && page.Number("review.step_count") == 1
	})
	before := self.confirm("Finish")
	self.app.Approve(kind)
	self.requireDone("Finish", title, before)
}

// Opens the review of a choice.
func (self *leftOpen) review(verb string, title string) {
	self.app.t.Helper()
	row := self.Await(title, map[string]string{"Finish": "open", "Drop": "open", "Restore": "dropped"}[verb])
	self.page.Act(verb, row.Text("key"), row.Text("revision"))
}

// Confirms the review as it stands. The answer is the number of the last outcome before it.
func (self *leftOpen) confirm(verb string) float64 {
	self.app.t.Helper()
	review := self.page.Await("what "+verb+" does", func(page Snapshot) bool {
		return page.Bool("review.can_confirm") || page.Text("review.blocked_id") != ""
	})
	if !review.Bool("review.can_confirm") {
		self.app.t.Fatalf("%s can't %s: %s", self.app.Name, strings.ToLower(verb), review)
	}
	self.page.Act("Confirm", int64(review.Number("review.version")))
	return review.Number("outcome.number")
}

func (self *leftOpen) requireDone(verb string, title string, before float64) {
	self.app.t.Helper()
	end := self.page.Await("what came of "+verb, func(page Snapshot) bool {
		return page.Text("review.outcome_id") != "" || before < page.Number("outcome.number")
	})
	if end.Text("review.outcome_id") != "" || end.Text("outcome.outcome_id") != "done" {
		self.app.t.Fatalf("%s doesn't %s %s: %s", self.app.Name, strings.ToLower(verb), title, end)
	}
}

func (self *leftOpen) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}
