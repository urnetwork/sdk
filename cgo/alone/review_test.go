//go:build sidecar_alone

package alone

// review_test.go -- a second model that reads what an agent delivers: the person's choice of it, their answer to a delivery that
// didn't pass while they watch, and their answer to one that was held while nobody did.

import (
	"slices"
	"strings"
)

// The reviewer of the Bot's agent: "auto", a model, or "none" for no review.
func (self *bot) SetReviewer(model string) {
	app := self.app
	app.t.Helper()
	if app.ur != nil {
		app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "harness", "reviewer", model, "--agent="+self.name)
		return
	}
	session := self.screen.Await("the agent's name", func(page Snapshot) bool { return page.Text("session.name") != "" })
	page := app.Open("AgentReviewer", session.Text("session.name"))
	defer page.Close()
	is := func(page Snapshot) bool {
		if model == "none" {
			return page.at("choice") != nil && !page.Bool("choice.on")
		}
		return page.Bool("choice.on") && page.Text("choice.model") == model
	}
	// an agent that follows its member's default has no choice of its own yet
	page.Await("the agent's reviewer", func(page Snapshot) bool { return page.Text("read.state") == "content" })
	page.Act("Choose", model)
	version := awaitReview(page, "review", func(version int64, key string) { page.Act("Accept", version, key, true) })
	page.Act("Save", version)
	page.Await("the reviewer "+model, is)
}

// The answers to a delivery that didn't pass, by the words that the core knows them by.
const (
	sendAnyway   = "Send anyway"
	stopDelivery = "Stop"
	tryAgain     = "Retry"
)

// The person watches a run whose delivery didn't pass its review. They see why, in the words of shows, and answer.
func (self *bot) AnswerReview(answer string, shows ...string) {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.Await("Didn't pass review")
		for _, words := range shows {
			self.terminal.Await(words)
		}
		self.terminal.Await("answer with an option's number")
		self.terminal.Type(answer)
		return
	}
	page := self.app.Open("RunRequests")
	defer page.Close()
	page.Act("SetAgent", self.agentId)
	request := Snapshot{}
	waits := func(page Snapshot) bool {
		for _, each := range page.List("requests") {
			if each.Text("purpose") == "delivery_review" && each.Bool("can_answer") {
				request = each
				return true
			}
		}
		return false
	}
	page.Await("the delivery that didn't pass", waits)
	for _, words := range shows {
		if !request.shows(words) {
			self.app.t.Errorf("%s asks about a delivery and doesn't show %q: %s", self.app.Name, words, request)
		}
	}
	if !slices.ContainsFunc(request.List("options"), func(option Snapshot) bool { return option.Text("option") == answer }) {
		self.app.t.Fatalf("%s doesn't offer %q for a delivery that didn't pass: %s", self.app.Name, answer, request)
	}
	page.Act("Choose", request.Text("key"), answer)
	page.Await("the answer's way to the run", func(page Snapshot) bool { return !waits(page) })
}

// The person finds a delivery that was held since nobody watched its run (kind 31), sees why, and sends it anyway or not.
// ur.io shows it among the approvals, and ur in its list of them.
func (self *App) DecideHeldDelivery(send bool, shows ...string) {
	self.t.Helper()
	if self.ur != nil || self.Name == "browser" {
		if send {
			self.Approve("delivery_review", shows...)
		} else {
			self.Refuse("delivery_review", shows...)
		}
		return
	}
	page := self.Open("Deliveries")
	defer page.Close()
	held := page.Await("the delivery that waits", func(page Snapshot) bool {
		rows := page.List("deliveries")
		return len(rows) == 1 && rows[0].Bool("can_send") && rows[0].Bool("can_refuse")
	}).List("deliveries")[0]
	for _, words := range shows {
		if !held.shows(words) {
			self.t.Errorf("%s holds a delivery and doesn't show %q: %s", self.Name, words, held)
		}
	}
	method := "Refuse"
	if send {
		method = "Send"
	}
	page.Act(method, held.Text("key"), int64(held.Number("revision")))
	page.Await("the end of the "+method, func(page Snapshot) bool {
		rows := page.List("deliveries")
		if 0 < len(rows) && rows[0].Text("problem") != "" {
			self.t.Fatalf("%s decides nothing about the delivery: %s", self.Name, page)
		}
		return !slices.ContainsFunc(rows, func(row Snapshot) bool { return row.Text("key") == held.Text("key") })
	})
}

// The checks of the work that a talk shows, each passed or not, oldest first. What a yes wakes later is checked too, and passes.
func (self *bot) awaitReviews(passed ...bool) {
	self.app.t.Helper()
	if self.terminal != nil {
		for _, each := range passed {
			if each {
				self.terminal.Await("passed")
			}
		}
		return
	}
	self.thread.Await("its reviews", func(page Snapshot) bool {
		shown := []bool{}
		for _, row := range page.List("rows") {
			if row.Text("kind") == "review" {
				shown = append(shown, row.Bool("review.passed"))
			}
		}
		return len(passed) <= len(shown) && slices.Equal(shown[:len(passed)], passed) && !slices.Contains(shown[len(passed):], false)
	})
}

// What a reviewer says to the delivery for the request that the person typed.
func reviewOf(request string, finding string) turn {
	made := turn{After: "say", Has: `"request":"` + request, Text: `{"pass":true,"severity":"none","criteria":["May it be ordered?"],"reasons":[]}`}
	if finding != "" {
		made.Text = strings.ReplaceAll(`{"pass":false,"severity":"major","criteria":["May it be ordered?"],"reasons":[{"criterion":"May it be ordered?","finding":"FINDING","evidence":"preview"}]}`, "FINDING", finding)
	}
	return made
}
