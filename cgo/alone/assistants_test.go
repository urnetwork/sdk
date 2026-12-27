//go:build sidecar_alone

package alone

// assistants_test.go -- Settings > Assistants (plan/PORTING-F-mcp.md): a computer of the person's serves its tools to the
// assistants outside URnetwork that they let in, and another company's assistant (server/sidecare2e/alone_world_assistant_test.go)
// that comes to it over our edge as Claude or ChatGPT would. A phone and a browser approve and remove; `ur assistants` is the
// computer's own there.

import (
	"net/url"
	"regexp"
	"strings"
)

var (
	urAssistantsAddress = regexp.MustCompile(`(?m)^Address: (\S+)$`)
	urAssistantsListed  = regexp.MustCompile(`(?m)^([0-9]+)  (.*)$`)
)

// What the page asks about actId, answered with yes.
func (self *App) assistantsSayYes(page *View, actId string) {
	self.t.Helper()
	asks := page.Await("the question before "+actId, func(page Snapshot) bool { return page.Text("review.act_id") == actId })
	page.Act("Confirm", asks.Text("review.revision"))
}

// At computer, which is a computer of the person's: turns Assistants on, says yes to it, and takes new assistants. Answers the
// address that they give to an assistant.
func (self *App) ServeAssistants(computer *App) (address string) {
	self.t.Helper()
	if computer.ur != nil {
		if shown := computer.UrAnswering([]typed{urNo}, "assistants", "on"); !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur serves assistants after a no: %s", shown)
		}
		computer.UrAnswering([]typed{urYes}, "assistants", "on")
		self.Until("having its address up", func() bool {
			shown := computer.Ur("assistants", "connect")
			if at := urAssistantsAddress.FindStringSubmatch(shown); at != nil && strings.Contains(shown, "Taking new assistants") {
				address = at[1]
			}
			return address != ""
		})
		return address
	}
	page := computer.Open("Assistants")
	defer page.Close()
	page.Await("Turn on", func(page Snapshot) bool { return page.Text("here.state_id") == "off" && page.Bool("here.can_turn_on") })
	page.Act("AskTurnOn")
	page.Await("the question before it", func(page Snapshot) bool { return page.Text("review.act_id") == "turn_on" })
	page.Act("CancelReview")
	page.Await("that a no leaves it off", func(page Snapshot) bool { return page.at("review") == nil && page.Text("here.state_id") == "off" })
	page.Act("AskTurnOn")
	computer.assistantsSayYes(page, "turn_on")
	page.Await("that it is on", func(page Snapshot) bool { return page.Bool("here.can_connect") })
	page.Act("Connect")
	taking := page.Await("that it takes new assistants", func(page Snapshot) bool { return page.Text("here.state_id") == "taking" })
	if address = taking.Text("here.address"); !strings.HasPrefix(address, "https://assistant-") || !strings.HasSuffix(address, "/mcp") {
		self.t.Fatalf("%s gives the address %q", computer.Name, address)
	}
	return address
}

// Turns Assistants off at computer, which removes every assistant of it.
func (self *App) ServeNoAssistants(computer *App) {
	self.t.Helper()
	if computer.ur != nil {
		if shown := computer.UrAnswering([]typed{urYes}, "assistants", "off"); !strings.Contains(shown, "Every assistant of this computer was removed") {
			self.t.Fatalf("ur doesn't turn it off: %s", shown)
		}
		return
	}
	page := computer.Open("Assistants")
	defer page.Close()
	page.Await("Turn off", func(page Snapshot) bool { return page.Bool("here.can_turn_off") })
	page.Act("AskTurnOff")
	computer.assistantsSayYes(page, "turn_off")
	page.Await("that it is off", func(page Snapshot) bool { return page.Text("here.state_id") == "off" })
}

// What this app says of a computer of theirs that serves: its address, on a device that can't serve itself.
func (self *App) AwaitAssistantsAt(computer *App, address string) {
	self.t.Helper()
	if self == computer {
		return
	}
	page := self.Open("Assistants")
	defer page.Close()
	page.Await("the computer that serves", func(page Snapshot) bool {
		row := page.Row("computers", "address", address)
		return row != nil && row.Text("device_id") != "" && page.Text("here.state_id") == "cant_serve" && !page.Bool("here.can_turn_on")
	})
}

// The assistants that this app lists by their names.
func (self *App) assistants() (names []string) {
	self.t.Helper()
	if self.ur != nil {
		for _, row := range urAssistantsListed.FindAllStringSubmatch(self.Ur("assistants"), -1) {
			names = append(names, strings.TrimSpace(row[2]))
		}
		return names
	}
	page := self.Open("Assistants")
	defer page.Close()
	read := page.Await("the assistants", func(page Snapshot) bool {
		return !page.Bool("assistants_unread") && page.at("read") != nil && page.Text("assistants_size_id") != ""
	})
	for _, row := range read.List("assistants") {
		names = append(names, row.Text("name"))
	}
	return names
}

// Another company's assistant, by the name that it gives itself. It is this person's: it knows their browser alone.
type outsideAssistant struct {
	app  *App
	name string
}

func (self *App) OutsideAssistant(name string) *outsideAssistant {
	return &outsideAssistant{app: self, name: name + " of " + self.Address}
}

func (self *outsideAssistant) ask(path string, values url.Values) string {
	self.app.t.Helper()
	values.Set("name", self.name)
	values.Set("browser", self.app.Address)
	return self.app.world.ask(self.app.t, "/assistant/"+path, values)
}

// The person gives it address and lets it read areas on the page that opens: the code that the page shows them.
func (self *outsideAssistant) Connect(address string, areas ...string) (code string) {
	self.app.t.Helper()
	return self.ask("connect", url.Values{"address": {address}, "areas": {strings.Join(areas, " ")}})
}

// What the page comes back to it with after the person's answer: "in", or "access_denied".
func (self *outsideAssistant) Finish() string {
	self.app.t.Helper()
	return self.ask("finish", url.Values{})
}

// What it reads from a tool. status is 0 where nothing answers, and 401 where it isn't let in.
type assistantAnswer struct {
	Status int    `json:"status"`
	Text   string `json:"text"`
	Failed bool   `json:"failed"`
}

func (self *outsideAssistant) Call(tool string, arguments string) assistantAnswer {
	self.app.t.Helper()
	return askWorld[assistantAnswer](self.app.t, self.app.world, "/assistant/call",
		url.Values{"name": {self.name}, "tool": {tool}, "arguments": {arguments}})
}
