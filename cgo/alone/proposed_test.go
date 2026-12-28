//go:build sidecar_alone

package alone

// proposed_test.go -- the events that an agent proposed and no calendar took, on their card in the talk.

import (
	"regexp"
)

var runIdPattern = regexp.MustCompile(`[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)

// The session of agent, as ur lists it.
func (self *App) urRunOf(agent *bot) (run string) {
	self.t.Helper()
	self.Until("the session of "+agent.name, func() bool {
		run = runIdPattern.FindString(self.Ur("harness", "runs", "--agent="+agent.name))
		return run != ""
	})
	return run
}

// What the talk's step carries for its card.
func (self *bot) AwaitProposed() (offer string) {
	self.app.t.Helper()
	self.thread.Await("the events that the agent proposed", func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if text := row.Text("tool.calendar_not_added.offer"); text != "" {
				offer = text
			}
		}
		return offer != ""
	})
	return offer
}

type proposed struct {
	app  *App
	page *View
}

func (self *App) OpenProposed(offer string) *proposed {
	self.t.Helper()
	return &proposed{app: self, page: self.Open("CalendarOffer", offer)}
}

// Waits until the event called title stands as state says, and answers it.
func (self *proposed) Await(title string, state string) (event Snapshot) {
	self.app.t.Helper()
	return self.page.Await(title+" "+state, func(page Snapshot) bool {
		row := page.Row("events", "title", title)
		return page.Text("read.state") == "content" && row != nil && row.Text("state_id") == state
	}).Row("events", "title", title)
}

// Add: the calendar app of the device gets the file, which answers what is in it.
func (self *proposed) Add(title string) (file string) {
	self.app.t.Helper()
	id := self.Await(title, "open").Text("id")
	self.page.Act("Add", id)
	file = self.page.Await("the event's file", func(page Snapshot) bool { return page.Text("file.event_id") == id }).Text("file.content")
	self.page.Act("FileOpened", id)
	self.Await(title, "opened")
	return file
}
