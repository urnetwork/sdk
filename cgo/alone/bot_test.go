//go:build sidecar_alone

package alone

// bot_test.go -- the Bot as its person uses it: a model picked, a message typed, the answer read in the chat, a session
// opened again. ur has the line view of `ur harness`. A journey says beforehand what the model will say (Script), and what
// the app, its agent and its tools make of it is real.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type bot struct {
	app *App
	// the word that every message of this talk carries
	talk  string
	model string
	// ur's agent, by its name
	name string

	// the Bot's screen and its chat; ur has a terminal
	screen   *View
	thread   *View
	terminal *terminal
	// known once the first message was taken
	agentId string
	// the run that took its last message, by which the list of sessions has it once the app has started again
	lastRunId string
	// ur's run, once a journey asked for it
	run string
}

// What each app opens its Bot with (android BotRunPages.kt, apple BotRunController.swift, linux and windows RunScreen.cpp):
// the folder of a phone's agents, or none, where the agents have their own folder.
func (self *App) openBotScreen() *View {
	self.t.Helper()
	folder, mobile := "", false
	switch self.Name {
	case "browser":
		return self.Open("BotRun")
	case "ios", "android":
		folder, mobile = filepath.Join(self.directory, "caches", "harness"), true
		if err := os.MkdirAll(folder, 0o700); err != nil {
			self.t.Fatal(err)
		}
	}
	return self.Open("BotRun", folder, mobile)
}

// A person with an account, credits and the page of the privacy tiers read and accepted, before their Bot.
func (self *App) StartBot() *bot {
	self.t.Helper()
	return self.StartBotOn(Pro)
}

// StartBot on plan. On Compute alone do we keep the network's storage and rules: there a second device of theirs waits to be
// let in, where with less each begins with a storage of its own, and a budget can be raised.
func (self *App) StartBotOn(plan Plan) *bot {
	self.t.Helper()
	self.SignUp()
	self.Pay(plan)
	self.SetUp()
	self.AwaitOnline()
	self.world.credit(self.t, self.NetworkId, 5*usd)
	self.AcceptTiers()
	return self.NewBot(privateModel)
}

// Who can read your work: the page is read and accepted, before the first use of a model that isn't on this device. The proof of a
// model's hardware is read through the network, so somebody has to provide.
func (self *App) AcceptTiers() {
	self.t.Helper()
	self.world.openWeb(self.t)
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "or anything else for Not now: ", answer: "y"}}, "models", "tiers", "accept")
		return
	}
	page := self.Open("ModelTiers", "en")
	defer page.Close()
	start := page.Await("the page of the tiers", func(page Snapshot) bool { return page.Bool("can_accept") || page.Bool("accepted") })
	if start.Bool("accepted") {
		return
	}
	accept := func() Snapshot {
		self.t.Helper()
		page.Act("Accept", int64(start.Number("text_version")))
		return page.Await("the person's yes", func(page Snapshot) bool { return page.Bool("accepted") || page.Text("error_id") != "" })
	}
	end := accept()
	if self.Name == "browser" && end.Text("error_id") == "presence" {
		// this browser has no passkey yet, and the page says so: nothing is kept until the person made one and says yes again
		page.Act("ClearError")
		page.Await("no refusal", func(page Snapshot) bool { return page.Text("error_id") == "" && !page.Bool("accepted") })
		self.addPageKey()
		end = accept()
	}
	if !end.Bool("accepted") {
		self.t.Fatalf("%s doesn't take the person's yes to the tiers: %s", self.Name, end)
	}
}

// A new session on model, picked as the person picks it. It starts with the first message.
func (self *App) NewBot(model string) *bot {
	self.t.Helper()
	if model == privateModel {
		self.world.openWeb(self.t)
	}
	talk := newTalk()
	made := &bot{app: self, talk: talk, model: model, name: "a" + strings.ToLower(talk[4:14])}
	self.bots = append(self.bots, made)
	if self.ur != nil {
		if model == privateModel {
			made.model = privateModelWhole
			// "can't be read right now. Try again later", while the computer has only just come online
			self.awaitUr("the model "+made.model, func() bool { return strings.Contains(self.Ur("models", "--all"), made.model) })
		}
		made.openTerminal()
		return made
	}
	made.screen = self.openBotScreen()
	made.screen.Await("the Bot", func(page Snapshot) bool { return page.Text("read.state") == "content" })
	made.pick(model)
	return made
}

func (self *bot) openTerminal() {
	self.app.t.Helper()
	self.terminal = self.app.Terminal("harness", "--plain", "--agent="+self.name, "--model="+self.model)
	self.terminal.Await("/help lists the commands.")
}

// The model of the next session, or of the next message.
func (self *bot) pick(model string) {
	self.app.t.Helper()
	chosen := self.app.PickModel(model)
	self.screen.Act("ChooseModel", chosen)
	self.screen.Await(model+" for the next message", func(page Snapshot) bool {
		return page.Text("next.model") == chosen || page.Text("model.name") == chosen
	})
}

// The model picker: the row of the model, its page where it has one, and Done. The answer is the model's whole name.
func (self *App) PickModel(model string) string {
	self.t.Helper()
	picker := self.Open("ModelPicker", "choice", "", "", "", "")
	defer picker.Close()
	row := Snapshot(nil)
	is := func(page Snapshot) bool {
		for _, each := range page.List("rows") {
			if each.Text("name") == model || slices.Contains(each.Texts("full_names"), model) {
				row = each
				return each.Bool("can_pick")
			}
		}
		return false
	}
	picker.Act("SetShowAll", true)
	picker.Await(model+" to pick", is)
	picker.Act("Pick", row.Text("key"), row.Text("revision"))
	end := picker.Await("the choice of "+model, func(page Snapshot) bool {
		return page.Text("chosen") != "" || page.Text("confirm.revision") != "" || page.Text("error_id") != ""
	})
	if end.Text("chosen") == "" && end.Text("error_id") == "" {
		picker.Act("ConfirmPick", end.Text("confirm.revision"))
		end = picker.Await("the choice of "+model, func(page Snapshot) bool { return page.Text("chosen") != "" || page.Text("error_id") != "" })
	}
	if end.Text("chosen") == "" {
		self.t.Fatalf("%s doesn't take %s: %s", self.Name, model, end)
	}
	return end.Text("chosen")
}

func (self *bot) Script(turns ...turn) {
	self.app.t.Helper()
	self.app.world.script(self.app.t, self.talk, plansFirst(turns)...)
}

// The tools that change nothing, of those that the journeys' models call.
var readingTools = []string{"read", "ls", "ask_person", "agent_wait", "mentor_ask", "skill_read", "web_fetch", "calendar_list", "evs_read",
	"evs_repos", "compute_balance", "compute_spend", "folder_list", "folder_read"}

// turns, with what the model understood before the first change of each run: the harness takes no change without it
// (DESIGN-COMPUTE 33.6). A script that has a plan of its own stays as it is.
func plansFirst(turns []turn) []turn {
	changes := func(run []turn) bool {
		found := false
		for _, next := range run {
			for _, call := range next.Calls {
				if call.Name == "work_plan" {
					return false
				}
				found = found || !slices.Contains(readingTools, call.Name)
			}
		}
		return found
	}
	planned := []turn{}
	for i, next := range turns {
		if next.After == "say" {
			end := i + 1
			for end < len(turns) && turns[end].After != "say" {
				end++
			}
			if changes(turns[i:end]) {
				planned = append(planned, turn{After: "say", Has: next.Has, Calls: []call{{Name: "work_plan", Arguments: map[string]any{
					"goal": "What the person asks for", "done": "They have it", "deadline": "propose", "estimate": 5,
					"first_pass": []string{"What they ask for"}, "steps": []any{}, "open_ended": true}}}})
				// a result of anything else is another turn's, as of what the agent reads while this one waits to be said
				next.After, next.Has = "result", "Work plan updated."
			}
		}
		planned = append(planned, next)
	}
	return planned
}

// The app answers a call that needs the person's yes at once, and a question too: the agent goes on without them. What became
// of it is a message that it gets later.
const (
	approvedAndRan = "it was approved and ran"
	refusedByThem  = "did not run"
	// a change of a file that the person had open, once they saved it
	savedAndRan = "the editor released the file and the checked write ran"
)

// What the model says while a call of its waits for the person's yes.
func waitsForYes() turn {
	return turn{After: "result", Has: `"parked"`, Text: "I wait for your yes."}
}

// Waits until the model has read that its last call waits. What becomes of the call reaches it as a message after that, and not in one
// breath with the wait.
func (self *bot) AwaitParked() {
	self.app.t.Helper()
	self.app.Until("the agent to go on while its call waits", func() bool {
		asks := self.Heard().Asks
		return len(asks) != 0 && strings.Contains(asks[len(asks)-1].Text, `"parked"`)
	})
}

// What the model says while its question waits for the person.
func waitsForAnswer() turn {
	return turn{After: "result", Has: `"asked"`, Text: "I wait for your answer."}
}

func (self *bot) Heard() *modelHeard {
	self.app.t.Helper()
	return self.app.world.heard(self.app.t, self.talk)
}

// The model has been asked all that the script answers.
func (self *bot) AwaitScriptEnd() *modelHeard {
	self.app.t.Helper()
	return self.app.world.awaitHeard(self.app.t, self.talk, "the end of its script", func(heard *modelHeard) bool { return heard.Left == 0 })
}

// The person's message is typed and sent. What becomes of it is for the caller to see.
func (self *bot) send(text string) {
	self.app.t.Helper()
	text += " (" + self.talk + ")"
	self.screen.Act("SetDraft", text)
	self.screen.Await("a message that can be sent", func(page Snapshot) bool { return page.Text("draft") == text && page.Bool("can_send") })
	self.screen.Act("Send")
}

// The person's message is typed and sent, and the run took it.
func (self *bot) Say(text string) {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Type(text + " (" + self.talk + ")")
		return
	}
	self.send(text)
	end := self.screen.Await("the run to take the message", func(page Snapshot) bool {
		return page.Text("draft") == "" && page.Text("sending_mode") == "" && page.Text("session.agent_id") != "" || page.Text("notice.failed_id") != ""
	})
	if id := end.Text("notice.failed_id"); id != "" {
		self.app.t.Fatalf("%s's Bot takes no message: %s: %s", self.app.Name, id, end)
	}
	self.lastRunId = end.Text("session.run_id")
	self.follow(end.Text("session.agent_id"))
}

// Shows the agent's chat, as the app does beside the Bot's screen.
func (self *bot) follow(agentId string) {
	self.app.t.Helper()
	if self.agentId == agentId && self.thread != nil {
		return
	}
	if self.thread != nil {
		self.thread.Close()
	}
	self.agentId, self.thread = agentId, self.app.Open("SessionThread", agentId, "")
}

// What the agent asks of its person, for a journey that has failed: an app that has ended says so, and nothing fails here.
func (self *bot) requests() string {
	if self.terminal != nil || self.agentId == "" {
		return "it hasn't started, or its terminal has it"
	}
	said := []string{}
	ask := func(request *request) json.RawMessage {
		value, err := self.app.process().send(request)
		if err != nil {
			said = append(said, err.Error())
		}
		return value
	}
	id := int64(0)
	if json.Unmarshal(ask(&request{Op: "open", Name: "RunRequests"}), &id) == nil {
		ask(&request{Op: "act", View: id, Name: "SetAgent", Args: []any{self.agentId}})
		page := Snapshot{}
		for range 5 {
			page = Snapshot{}
			json.Unmarshal(ask(&request{Op: "read", View: id}), &page)
			if requests := page.List("requests"); len(requests) != 0 {
				return fmt.Sprint(requests)
			}
			time.Sleep(time.Second)
		}
		said = append(said, page.String())
	}
	return strings.Join(append(said, "nothing"), "; ")
}

// What the model was asked, one line each, for a journey that has failed.
func (self *bot) asked() string {
	heard := self.Heard()
	said := []string{fmt.Sprintf("%d turns left", heard.Left)}
	for _, ask := range append(heard.Asks, heard.Beside...) {
		answered := "answered"
		if !ask.Answered {
			answered = "NO TURN"
		}
		said = append(said, fmt.Sprintf("%s, %s, message %d: %.300q", answered, ask.Role, ask.Messages, ask.Text))
	}
	return strings.Join(said, "\n")
}

// What the chat shows at key, "" for nothing.
func chatText(page Snapshot, key string) string {
	for _, text := range page.List("texts") {
		if text.Text("key") == key {
			return text.Text("text")
		}
	}
	return ""
}

// Waits until the model's words show in the chat. They are never words that the person typed.
func (self *bot) AwaitReply(text string) {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await(text)
		return
	}
	self.thread.Await("the answer "+text, func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("rows"), func(row Snapshot) bool {
			return !row.Bool("person") && strings.Contains(chatText(page, row.Text("key")), text)
		})
	})
}

// Waits until the agent has nothing left to do.
func (self *bot) AwaitIdle() {
	self.app.t.Helper()
	if self.terminal != nil {
		// a line says so after each turn
		return
	}
	self.screen.Await("the end of the turn", func(page Snapshot) bool { return !page.Bool("session.running") && page.Text("sending_mode") == "" })
}

// Stop, in the middle of an answer.
func (self *bot) Stop() {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Type("/abort")
		return
	}
	self.screen.Await("a turn to stop", func(page Snapshot) bool { return page.Bool("can_stop") })
	self.screen.Act("StopTurn")
	self.AwaitIdle()
}

// The question's card, where one waits.
func (self *bot) awaitQuestion() {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await("How many guests come?")
		return
	}
	page := self.app.Open("RunQuestions")
	defer page.Close()
	page.Act("SetAgent", self.agentId)
	page.Await("the agent's question", func(page Snapshot) bool { return page.Number("waiting_count") == 1 })
}

// The person answers the one question of the agent's: with the option called choice, or in their own words.
func (self *bot) Answer(choice string, words string) {
	self.app.t.Helper()
	if self.terminal != nil {
		self.answerInTerminal(choice, words)
		return
	}
	page := self.app.Open("RunQuestions")
	defer page.Close()
	page.Act("SetAgent", self.agentId)
	key, option := "", int64(-1)
	page.Await("the agent's question", func(page Snapshot) bool {
		for _, question := range page.List("questions") {
			parts := question.List("parts")
			if question.Text("state") != "waiting" || len(parts) != 1 {
				continue
			}
			key = question.Text("key")
			for _, each := range parts[0].List("options") {
				if each.Text("label") == choice {
					option = int64(each.Number("option"))
				}
			}
			return words != "" || 0 <= option
		}
		return false
	})
	if words != "" {
		page.Act("SetOther", key, 0, true, words)
	} else {
		page.Act("Choose", key, 0, option, true)
	}
	mine := func(page Snapshot) Snapshot {
		for _, question := range page.List("questions") {
			if question.Text("key") == key {
				return question
			}
		}
		return Snapshot{}
	}
	page.Await("an answer to send", func(page Snapshot) bool { return mine(page).Bool("can_send") })
	page.Act("Send", key)
	page.Await("the answer's way to the agent", func(page Snapshot) bool { return mine(page).Text("state") != "waiting" })
}

func (self *bot) answerInTerminal(choice string, words string) {
	self.app.t.Helper()
	self.terminal.Await("How many guests come?")
	if words != "" {
		self.terminal.Await("or type Other: followed by your answer.")
		self.terminal.Type("Other: " + words)
		return
	}
	// the options are numbered in the order that the agent gave
	number := map[string]string{"Four": "1", "Twelve": "2"}[choice]
	self.terminal.Await(choice)
	self.terminal.Type(number)
}

// Go on, where the app ended while the agent was at work.
func (self *bot) GoOn() {
	self.app.t.Helper()
	words := "Go on (" + self.talk + ")"
	if self.terminal != nil {
		self.terminal.Type(words)
		return
	}
	self.screen.Await("a session that was cut off", func(page Snapshot) bool { return page.Bool("session.cut_off") && page.Bool("can_go_on") })
	self.screen.Act("GoOn", words)
}

// The person leaves the Bot.
func (self *bot) Close() {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Type("/quit")
		self.terminal.AwaitEnd()
		return
	}
	self.thread.Close()
	self.screen.Close()
}

// The person comes back to this session after the app has ended: from the list of sessions, whose row they press, with its
// page where it goes on with something they have to see. ur continues the run.
func (self *bot) Reopen() {
	self.app.t.Helper()
	if self.terminal != nil {
		self.openTerminal()
		return
	}
	self.screen, self.thread = self.app.openBotScreen(), nil
	self.screen.Await("the Bot", func(page Snapshot) bool { return page.Text("read.state") == "content" })
	sessions := self.app.Open("Sessions")
	defer sessions.Close()
	row := Snapshot(nil)
	sessions.Await("the session in the list", func(page Snapshot) bool {
		for _, each := range page.List("rows") {
			if each.Text("agent_id") == self.agentId || each.Text("key") == self.lastRunId {
				row = each
				return each.Text("action") != "unavailable"
			}
		}
		return false
	})
	sessions.Act("Choose", row.Text("key"), int64(row.Number("version")))
	end := sessions.Await("the session", func(page Snapshot) bool {
		return page.Text("open_agent_id") != "" || page.Bool("switching.can_switch") || page.Text("switching.error_id") != ""
	})
	if end.Text("open_agent_id") == "" && end.Bool("switching.can_switch") {
		sessions.Act("ConfirmSwitch", int64(end.Number("switching.plan")))
		end = sessions.Await("the session", func(page Snapshot) bool {
			return page.Text("open_agent_id") != "" || page.Text("switching.error_id") != ""
		})
	}
	if end.Text("open_agent_id") == "" {
		self.app.t.Fatalf("%s doesn't open the session again: %s", self.app.Name, end)
	}
	agentId := end.Text("open_agent_id")
	sessions.Act("OpenTaken")
	self.screen.Act("SetAgent", agentId)
	self.screen.Await("the session on the screen", func(page Snapshot) bool { return page.Text("session.agent_id") == agentId })
	self.follow(agentId)
}

// Three digits, so that no number is the start of another.
func ordinal(i int) string {
	return fmt.Sprintf("%03d", i)
}

// How much of a talk a screen may hold.
const threadHeldMaxByteCount = 1 << 20

// Goes up from the newest words to the first, as a person scrolls, and holds that no more than a screen's part is in memory.
func (self *bot) requireAllReadable(talkCount int) {
	self.app.t.Helper()
	self.thread.Act("GoToNewest")
	next := talkCount - 1
	for next >= 0 {
		question := "question " + ordinal(next) + "."
		last := Snapshot{}
		self.thread.Await("the person's "+question, func(page Snapshot) bool {
			held := 0
			for _, text := range page.List("texts") {
				held += len(text.Text("text"))
			}
			if threadHeldMaxByteCount < held {
				self.app.t.Fatalf("%s holds %d bytes of a long talk at once", self.app.Name, held)
			}
			for _, text := range page.List("texts") {
				if strings.Contains(text.Text("text"), question) {
					last = page
					return true
				}
			}
			if page.Bool("list.has_older") {
				self.thread.Act("LoadOlder")
			}
			return false
		})
		for next >= 0 && slices.ContainsFunc(last.List("texts"), func(text Snapshot) bool { return strings.Contains(text.Text("text"), "question "+ordinal(next)+".") }) {
			next--
		}
	}
}
