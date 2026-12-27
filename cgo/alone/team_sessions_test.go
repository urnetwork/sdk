//go:build sidecar_alone

package alone

// team_sessions_test.go -- what two people of a Team do about a session of one of them: show it to the Team, ask for it with a
// spending limit and an end, answer, give it a task, read what it answered before the other gets it, and end the access (the
// page of the Team's sessions, a session's own, Approvals; `ur agents`).

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	urSessionAsked  = regexp.MustCompile(`(?m)^asked: request (\S+)\. `)
	urSessionAsks   = regexp.MustCompile(`(?m)^(\S+)  (\S+) (?:on .* )?asks to use your session (.+)$`)
	urSessionAnswer = regexp.MustCompile(`(?m)^(\S+)  (.+) has an answer for (\S+)$`)
)

// How much a teammate is given of a session.
const (
	toLook   = "look"
	toPrompt = "prompt"
)

// A session of giver's, and the teammate who would use it.
type teamSession struct {
	giver *App
	guest *App
	bot   *bot
	// what both read it as
	name string
}

// The person's session on model, with their first words in it.
func (self *App) SessionFor(guest *App, model string) *teamSession {
	self.t.Helper()
	made := self.NewBot(model)
	made.Script(turn{After: "say", Has: "Are you there", Text: "I am here."})
	made.Say("Are you there?")
	made.AwaitReply("I am here.")
	made.AwaitIdle()
	name := made.name
	if made.terminal == nil {
		name = made.screen.Await("the session's name", func(page Snapshot) bool { return page.Text("session.name") != "" }).Text("session.name")
	}
	return &teamSession{giver: self, guest: guest, bot: made, name: name}
}

// The session's own page in its person's app, once it was read.
func (self *teamSession) openOwn() *View {
	self.giver.t.Helper()
	page := self.giver.Open("TeamAgents")
	page.Act("OpenPage", self.name)
	page.Await("the session's page", func(page Snapshot) bool {
		return page.Text("page.read_id") == "content" && page.Bool("page.can_manage")
	})
	return page
}

// The row of the session in the teammate's list of the Team's sessions, nil for none.
func (self *teamSession) row(page Snapshot) Snapshot {
	for _, row := range page.List("agents") {
		if row.Text("name") == self.name && row.Text("person_name") == self.giver.Address {
			return row
		}
	}
	return nil
}

// What ur lists of the session for the teammate, "" for nothing.
func (self *teamSession) urListed() string {
	self.guest.t.Helper()
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(self.name) + `  ` + regexp.QuoteMeta(self.giver.Address) + `.*\n(?:    .*\n)*`).
		FindString(self.guest.UrAnswering(nil, "agents", "team"))
}

// Waits until the teammate's row of the session is so; a row that isn't there is nil, and "" in ur.
func (self *teamSession) await(what string, is func(row Snapshot) bool, urIs func(listed string) bool) {
	self.guest.t.Helper()
	if self.guest.ur != nil {
		self.guest.Until(what, func() bool { return urIs(self.urListed()) })
		return
	}
	page := self.guest.Open("TeamAgents")
	defer page.Close()
	page.Await(what, func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("read.state")) && is(self.row(page))
	})
}

func (self *teamSession) AwaitUnseen() {
	self.guest.t.Helper()
	self.await("a list without the session", func(row Snapshot) bool { return row == nil }, func(listed string) bool { return listed == "" })
}

// The person shows the session to the Team. A no leaves it as it was.
func (self *teamSession) Share() {
	self.giver.t.Helper()
	if self.giver.ur != nil {
		if shown, err := self.giver.ur.enter(self.giver.t.Context(), []typed{urNo}, "agents", "share", self.name, "on"); err == nil {
			self.giver.t.Fatalf("ur shows the session without the yes: %s", shown)
		}
		if shown := self.giver.UrAnswering([]typed{urYes}, "agents", "share", self.name, "on"); !strings.Contains(shown, "your team sees this session now") {
			self.giver.t.Fatalf("ur doesn't show the session: %s", shown)
		}
	} else {
		page := self.openOwn()
		defer page.Close()
		page.Await("that it can be shown", func(page Snapshot) bool { return page.Bool("page.can_show") && !page.Bool("page.shown") })
		page.Act("SetShown", true)
		page.Await("that the Team sees it", func(page Snapshot) bool { return page.Bool("page.shown") })
	}
	self.await("the session in the Team's list", func(row Snapshot) bool { return row.Bool("can_ask") },
		func(listed string) bool { return strings.Contains(listed, "you can ask to use it") })
}

// The teammate asks for the session for a day: to look, or to give it tasks for at most dollars.
func (self *teamSession) Ask(level string, dollars int, reason string) {
	guest := self.guest
	guest.t.Helper()
	if guest.ur != nil {
		args := []string{"agents", "ask", self.name, "--for=24h", "--reason=" + reason}
		if level == toPrompt {
			args = append(args, "--prompt", "--limit="+strconv.Itoa(dollars))
		}
		if shown, err := guest.ur.enter(guest.t.Context(), []typed{urNo}, args...); err == nil || urSessionAsked.MatchString(shown) {
			guest.t.Fatalf("ur asks without the yes: %s", shown)
		}
		if shown := guest.UrAnswering([]typed{urYes}, args...); !urSessionAsked.MatchString(shown) {
			guest.t.Fatalf("ur doesn't ask: %s", shown)
		}
		return
	}
	page := guest.Open("TeamAgents")
	defer page.Close()
	key := self.row(page.Await("the session to ask for", func(page Snapshot) bool { return self.row(page).Bool("can_ask") })).Text("key")
	page.Act("StartAsk", key)
	ask := page.Await("the sheet", func(page Snapshot) bool { return page.Text("ask.state_id") == "edit" })
	if ask.Number("ask.hours") != 24 {
		guest.t.Errorf("%s asks for longer than a day to begin with: %s", guest.Name, ask)
	}
	id := ask.Number("ask.id")
	page.Act("SetAskLevel", id, level)
	page.Await("the choice to "+level, func(page Snapshot) bool { return page.Text("ask.level_id") == level })
	if level == toPrompt {
		page.Act("SetAskLimit", id, dollars)
		page.Await("the limit", func(page Snapshot) bool { return page.Number("ask.limit_usd") == float64(dollars) })
	}
	page.Act("SetAskReason", id, reason)
	page.Await("that it can be sent", func(page Snapshot) bool { return page.Bool("ask.can_send") && page.Text("ask.reason") == reason })
	page.Act("SendAsk", id)
	page.Await("that it was sent", func(page Snapshot) bool {
		return page.at("ask") == nil && self.row(page).Text("state_id") == "waiting"
	})
}

// Waits until what became of the teammate's request is state: waiting or denied.
func (self *teamSession) AwaitAsking(state string) {
	self.guest.t.Helper()
	said := map[string]string{"waiting": "waiting for an answer until ", "denied": ": denied"}[state]
	self.await("the request as "+state, func(row Snapshot) bool { return row.Text("state_id") == state },
		func(listed string) bool { return strings.Contains(listed, said) })
}

// Waits until the teammate has the session at level.
func (self *teamSession) AwaitGiven(level string) {
	self.guest.t.Helper()
	said := map[string]string{toLook: "you may see whether it's working", toPrompt: "you may give it tasks and stop it"}[level]
	self.await("the session as given to "+level, func(row Snapshot) bool {
		return row.Text("state_id") == "allowed" && row.Text("level_id") == level && row.Number("until_millis") != 0 && row.Bool("can_open")
	}, func(listed string) bool { return strings.Contains(listed, said) })
}

// Waits until the teammate has nothing of the session.
func (self *teamSession) AwaitEnded() {
	self.guest.t.Helper()
	self.await("the access as over", func(row Snapshot) bool { return row.Text("state_id") != "allowed" && !row.Bool("can_open") },
		func(listed string) bool { return !strings.Contains(listed, "you may ") })
}

// The session's person answers what the teammate asks for: they see who it is, which session, and the teammate's words.
func (self *teamSession) Answer(decision string, reason string) {
	giver := self.giver
	giver.t.Helper()
	shows := []string{self.guest.Address, self.name, reason}
	if giver.ur == nil {
		giver.decide("agent_request", decision, shows)
		return
	}
	requestId := ""
	giver.Until("the request", func() bool {
		for _, line := range urSessionAsks.FindAllStringSubmatch(giver.UrAnswering(nil, "agents", "asked"), -1) {
			if line[2] == self.guest.Address && line[3] == self.name {
				requestId = line[1]
			}
		}
		return requestId != ""
	})
	flag, answer := "--yes", giver.unlocking(true)
	if decision == no {
		flag, answer = "--no", urYes
	}
	shown := giver.UrAnswering([]typed{answer}, "agents", "answer", requestId, flag)
	for _, text := range shows {
		if !strings.Contains(shown, text) {
			giver.t.Errorf("ur asks to %s it and doesn't show %q: %s", decision, text, shown)
		}
	}
	if !strings.Contains(shown, requestId+": "+decision) {
		giver.t.Fatalf("ur doesn't %s %s: %s", decision, requestId, shown)
	}
}

// The teammate asks to give the session tasks, and gets it.
func (self *teamSession) GiveAway(dollars int, reason string) {
	self.guest.t.Helper()
	self.Ask(toPrompt, dollars, reason)
	self.Answer(yes, reason)
	self.AwaitGiven(toPrompt)
}

// The session in the teammate's app, open.
func (self *teamSession) openUse() *View {
	self.guest.t.Helper()
	page := self.guest.Open("TeamAgents")
	key := self.row(page.Await("the session to open", func(page Snapshot) bool { return self.row(page).Bool("can_open") })).Text("key")
	page.Act("OpenUse", key)
	page.Await("what the session does", func(page Snapshot) bool {
		return slices.Contains([]string{"works", "waits"}, page.Text("use.state_id"))
	})
	return page
}

// The teammate gives the session a task.
func (self *teamSession) Give(task string) {
	guest := self.guest
	guest.t.Helper()
	task += " (" + self.bot.talk + ")"
	if guest.ur != nil {
		if shown, err := guest.ur.enter(guest.t.Context(), []typed{urNo}, "agents", "use", self.name, task); err == nil {
			guest.t.Fatalf("ur gives a task without the yes: %s", shown)
		}
		if shown := guest.UrAnswering([]typed{urYes}, "agents", "use", self.name, task); !strings.Contains(shown, self.name+" has it. ") {
			guest.t.Fatalf("ur gives no task: %s", shown)
		}
		return
	}
	page := self.openUse()
	defer page.Close()
	use := page.Await("that it takes a task", func(page Snapshot) bool { return page.Bool("use.can_send") })
	page.Act("SendTask", use.Number("use.id"), task)
	end := page.Await("that it took the task", func(page Snapshot) bool {
		return page.Number("use.sent_count") == 1 || page.Text("notice.error_id") != ""
	})
	if id := end.Text("notice.error_id"); id != "" {
		guest.t.Fatalf("%s gives no task: %s", guest.Name, end)
	}
}

// The teammate can see whether the session works, and give it nothing.
func (self *teamSession) RequireOnlyLooking() {
	guest := self.guest
	guest.t.Helper()
	if guest.ur != nil {
		if shown, err := guest.ur.enter(guest.t.Context(), []typed{urYes}, "agents", "use", self.name, "Say hello"); err == nil || !strings.Contains(shown, "you can only see whether it's working") {
			guest.t.Fatalf("ur gives a task to a session that the person may only look at: %v: %s", err, shown)
		}
		return
	}
	page := self.openUse()
	defer page.Close()
	if use := page.Await("what the session does", func(page Snapshot) bool { return page.at("use") != nil }); use.Bool("use.can_send") || use.Bool("use.can_stop") {
		guest.t.Fatalf("%s offers a task for a session that the person may only look at: %s", guest.Name, use)
	}
}

// Waits until what came of the teammate's task is state: waiting, sent, not_sent. Only one that was sent has its text there.
func (self *teamSession) AwaitAnswer(state string, text string) {
	guest := self.guest
	guest.t.Helper()
	require := func(shown string) {
		if strings.Contains(shown, text) != (state == "sent") {
			guest.t.Fatalf("%s shows of an answer that is %s: %s", guest.Name, state, shown)
		}
	}
	if guest.ur != nil {
		said := map[string]string{"waiting": "it has an answer, and ", "sent": "its answer, which an AI wrote:", "not_sent": " didn't send its answer"}[state]
		shown := ""
		guest.Until("the answer as "+state, func() bool {
			shown = guest.UrAnswering(nil, "agents", "use", self.name)
			return strings.Contains(shown, said)
		})
		require(shown)
		return
	}
	page := self.openUse()
	defer page.Close()
	end := page.Await("the answer as "+state, func(page Snapshot) bool { return page.Text("use.answer.state_id") == state })
	if state == "sent" && end.Text("use.answer.text") != text {
		guest.t.Errorf("%s shows another answer than the one that was sent: %s", guest.Name, end)
	}
	require(end.String())
}

// Waits until the session does no more for the teammate, because of reason: limit.
func (self *teamSession) AwaitHeld(reason string) {
	guest := self.guest
	guest.t.Helper()
	if guest.ur != nil {
		said := map[string]string{"limit": "the spending limit for your tasks is reached"}[reason]
		guest.Until("held by its "+reason, func() bool { return strings.Contains(guest.UrAnswering(nil, "agents", "use", self.name), said) })
		return
	}
	page := self.openUse()
	defer page.Close()
	page.Await("that it is held by its "+reason, func(page Snapshot) bool { return page.Text("use.held_id") == reason })
}

// The session's person reads what it would answer to task, the whole of it, and sends it or keeps it.
func (self *teamSession) Decide(task string, text string, sends bool) {
	giver := self.giver
	giver.t.Helper()
	if giver.ur != nil {
		self.decideInUr(task, text, sends)
		return
	}
	page := self.openOwn()
	defer page.Close()
	answer := page.Await("the answer that waits", func(page Snapshot) bool { return page.Row("page.answers", "person_name", self.guest.Address) != nil }).
		Row("page.answers", "person_name", self.guest.Address)
	if answer.Text("text") != text || !strings.Contains(answer.Text("task_text"), task) || !answer.Bool("can_send") {
		giver.t.Fatalf("%s asks about another answer than %q to %q: %s", giver.Name, text, task, answer)
	}
	act := "KeepAnswer"
	if sends {
		act = "SendAnswer"
	}
	page.Act(act, answer.Text("id"))
	end := page.Await("the end of it", func(page Snapshot) bool {
		return page.Text("notice.error_id") != "" || page.Row("page.answers", "person_name", self.guest.Address) == nil
	})
	if id := end.Text("notice.error_id"); id != "" {
		giver.t.Fatalf("%s doesn't take the word on the answer: %s", giver.Name, end)
	}
}

func (self *teamSession) decideInUr(task string, text string, sends bool) {
	giver, answerId := self.giver, ""
	giver.t.Helper()
	giver.Until("the answer that waits", func() bool {
		for _, line := range urSessionAnswer.FindAllStringSubmatch(giver.UrAnswering(nil, "agents", "answers"), -1) {
			if line[2] == self.name && line[3] == self.guest.Address {
				answerId = line[1]
			}
		}
		return answerId != ""
	})
	flag, done := "--keep", "the answer wasn't sent"
	if sends {
		flag, done = "--send", "answer sent to "+self.guest.Address
	}
	if shown, err := giver.ur.enter(giver.t.Context(), []typed{urNo}, "agents", "answers", answerId, flag); err == nil {
		giver.t.Fatalf("ur decides about an answer without the yes: %s", shown)
	}
	shown := giver.UrAnswering([]typed{urYes}, "agents", "answers", answerId, flag)
	for _, each := range append(strings.Split(text, "\n"), task, done) {
		if !strings.Contains(shown, each) {
			giver.t.Fatalf("ur's word on the answer doesn't show %q: %s", each, shown)
		}
	}
}

// The session's person ends the teammate's access. A no leaves it.
func (self *teamSession) End() {
	giver := self.giver
	giver.t.Helper()
	if giver.ur != nil {
		if shown, err := giver.ur.enter(giver.t.Context(), []typed{urNo}, "agents", "end", self.name, self.guest.Address); err == nil {
			giver.t.Fatalf("ur ends the access without the yes: %s", shown)
		}
		if shown := giver.UrAnswering([]typed{urYes}, "agents", "end", self.name, self.guest.Address); !strings.Contains(shown, "can't use this session any more") {
			giver.t.Fatalf("ur doesn't end the access: %s", shown)
		}
		return
	}
	page := self.openOwn()
	defer page.Close()
	access := func(page Snapshot) Snapshot { return page.Row("page.access", "person_name", self.guest.Address) }
	given := access(page.Await("who has access", func(page Snapshot) bool { return access(page) != nil }))
	if given.Text("level_id") != toPrompt || given.Number("until_millis") == 0 || given.Text("limit_text") == "" {
		giver.t.Errorf("%s doesn't say what the teammate has: %s", giver.Name, given)
	}
	page.Act("AskEnd", given.Text("key"))
	page.Await("the question", func(page Snapshot) bool { return page.at("end") != nil })
	page.Act("CancelEnd")
	page.Await("the access as it was", func(page Snapshot) bool { return page.at("end") == nil && access(page) != nil })
	page.Act("AskEnd", given.Text("key"))
	page.Act("ConfirmEnd", page.Await("the question", func(page Snapshot) bool { return page.at("end") != nil }).Number("end.id"))
	page.Await("that it has ended", func(page Snapshot) bool { return access(page) == nil })
}

// The teammate gives up what they have of the session.
func (self *teamSession) GiveUp() {
	guest := self.guest
	guest.t.Helper()
	if guest.ur != nil {
		if shown, err := guest.ur.enter(guest.t.Context(), []typed{urNo}, "agents", "end", self.name); err == nil {
			guest.t.Fatalf("ur gives the access up without the yes: %s", shown)
		}
		if shown := guest.UrAnswering([]typed{urYes}, "agents", "end", self.name); !strings.Contains(shown, "you gave up your access") {
			guest.t.Fatalf("ur doesn't give the access up: %s", shown)
		}
		return
	}
	page := guest.Open("TeamAgents")
	defer page.Close()
	page.Act("AskGiveUp", self.row(page.Await("the session", func(page Snapshot) bool { return self.row(page).Text("state_id") == "allowed" })).Text("key"))
	end := page.Await("the question", func(page Snapshot) bool { return page.at("end") != nil })
	if !end.Bool("end.is_own_access") {
		guest.t.Errorf("%s asks about somebody else's access: %s", guest.Name, end)
	}
	page.Act("ConfirmEnd", end.Number("end.id"))
	page.Await("that it is given up", func(page Snapshot) bool { return self.row(page).Text("state_id") != "allowed" })
}

// Nobody has access to the session on its person's page.
func (self *teamSession) AwaitNobodyHasIt() {
	giver := self.giver
	giver.t.Helper()
	if giver.ur != nil {
		giver.Until("a session that nobody else has", func() bool {
			shown, err := giver.ur.enter(giver.t.Context(), []typed{{prompt: "[y/N] ", answer: "n", optional: true}}, "agents", "end", self.name, self.guest.Address)
			return err != nil && strings.Contains(shown, " has no access to ")
		})
		return
	}
	page := self.openOwn()
	defer page.Close()
	page.Await("that nobody else has it", func(page Snapshot) bool { return len(page.List("page.access")) == 0 })
}

// The page of a session of the browser's own says nothing of sharing it: a browser lets nobody in, so nobody could use it.
func (self *teamSession) RequireNoSharing() {
	self.giver.t.Helper()
	page := self.giver.Open("TeamAgents")
	defer page.Close()
	page.Act("OpenPage", self.name)
	shown := page.Await("the session's page", func(page Snapshot) bool {
		return page.Text("page.read_id") != "" && page.Text("page.read_id") != "loading"
	})
	if shown.Bool("page.can_show") || shown.Bool("page.shown") || shown.Text("page.show_reason_id") != "" {
		self.giver.t.Errorf("%s offers to share a session that nobody can reach: %s", self.giver.Name, shown)
	}
}

// The key's model costs so much from now on that one question to it is more than the least limit that an app offers.
func (self *App) PriceOwnKeyDearly(name string) {
	self.t.Helper()
	const price, month = "900", "1000"
	slug := self.ownKeySlug(name)
	if self.ur != nil {
		self.UrAnswering([]typed{urYes}, "provider-key", "price", slug, ownKeyModel, price, price)
		self.UrAnswering([]typed{urYes}, "provider-key", "limit", slug, month)
		return
	}
	page := self.Open("ProviderKeys")
	defer page.Close()
	page.Await("the key's choices", func(page Snapshot) bool { return page.Row("keys", "key", slug).Bool("can_choose") })
	page.Act("Choose", slug)
	page.Await("the choices", func(page Snapshot) bool { return page.Text("step.kind") == "choices" })
	page.Act("SetModelPrice", ownKeyModel, price, price)
	page.Act("SetLimit", month)
	now := page.Await("choices to save", func(page Snapshot) bool { return page.Bool("step.can_save") && page.Text("step.limit_text") == month })
	page.Act("Proceed", now.Text("step.revision"))
	if end := page.Await("the end of the step", func(page Snapshot) bool { return page.at("step") == nil || page.Text("step.error_id") != "" }); end.at("step") != nil {
		self.t.Fatalf("%s saves no price: %s", self.Name, end)
	}
}
