//go:build sidecar_alone

package alone

// journey_mail_forward_test.go -- mail that goes on: all of an address's to another address, one message with its files, and an
// answer that leaves from a category; and the address that an agent has of its own.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// All mail of one address goes on to an address elsewhere, once the code that went there is entered (15-MAIL.md §15.10, decision
// 1593). What goes on comes from the person's own address and names whom to answer; the message stays in their inbox too; and
// nothing goes on after they turned it off, also after a restart.
func TestJourneySendsTheirMailOnToAnotherAddress(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		app.Pay(Pro)
		address, other := app.MakeAddress("dana"), "keep@"+shopDomain
		app.world.mailOnFor(t, app.NetworkId, 2)
		app.AllowReceiving()

		app.ForwardMail(address, other)
		first := &letter{From: "bookings", To: address, Subject: "Your booking", Text: "Table for two at eight."}
		app.world.deliver(t, first)
		copied := app.AwaitArrival(address, first.Text)
		if len(copied.To) != 1 || copied.To[0] != other || !strings.Contains(copied.Message, "(forwarded)") ||
			!strings.Contains(copied.Message, "bookings@"+shopDomain) || !strings.Contains(copied.Message, "List-Unsubscribe:") {
			t.Fatalf("%s sends on to %q: %s", app.Name, copied.To, copied.Message)
		}
		app.AwaitMail(first.Subject)

		app.EndForwarding()
		app.Restart()
		app.AwaitOnline()
		last := &letter{From: "bookings", To: address, Subject: "Your bill", Text: "Two menus of the day."}
		app.world.deliver(t, last)
		app.ReadMail(app.AwaitMail(last.Subject), last.Text)
		if slices.ContainsFunc(app.world.arrivals(t, address), func(arrival *arrival) bool { return strings.Contains(arrival.Message, last.Text) }) {
			t.Fatalf("%s sends mail on after its person turned that off", app.Name)
		}
	})
}

// Everything that comes to address goes on to other from now: the person asks for a code there, and enters it.
func (self *App) ForwardMail(address string, other string) {
	self.t.Helper()
	const before = "forward mail to this address: "
	code := func() string {
		_, after, _ := strings.Cut(self.AwaitArrival(address, before).Message, before)
		if fields := strings.Fields(after); len(fields) != 0 {
			return fields[0]
		}
		self.t.Fatalf("the code's message has no code: %q", after)
		return ""
	}
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, "mail", "forwarding", "to", other, "--of="+address)
		if shown := self.Ur("mail", "forwarding", "code", code()); !strings.Contains(shown, "forwarding to: "+other) {
			self.t.Fatalf("ur doesn't forward after the code: %s", shown)
		}
		return
	}
	page := self.Open("MailForwarding")
	defer page.Close()
	source := ""
	page.Await("the person's address", func(page Snapshot) bool {
		for _, row := range page.List("sources") {
			if row.Text("address") == address {
				source = row.Text("key")
			}
		}
		return source != "" && page.Text("state_id") == "off"
	})
	page.Act("EditAddress", other)
	page.Act("SetSource", source, true)
	page.Await("Send a code", func(page Snapshot) bool { return page.Bool("can_send_code") })
	self.approving(page, "mail_send", shopDomain, func() { page.Act("SendCode") }, func(page Snapshot) string {
		if page.Text("code_to") == other {
			return "done"
		}
		return taskAt(page, "task")
	})
	page.Act("Confirm", code())
	page.Await("forwarding as on", func(page Snapshot) bool { return page.Text("state_id") == "on" && page.Text("to") == other })
}

func (self *App) EndForwarding() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.Ur("mail", "forwarding", "off"); !strings.Contains(shown, "forwarding is off") {
			self.t.Fatalf("ur mail forwarding off: %s", shown)
		}
		return
	}
	page := self.Open("MailForwarding")
	defer page.Close()
	page.Await("Turn off", func(page Snapshot) bool { return page.Bool("can_turn_off") })
	page.Act("TurnOff")
	page.Await("forwarding as off", func(page Snapshot) bool { return page.Text("state_id") == "off" })
}

// The person sends one message on, and its file goes with it (B12). An answer to mail of a category leaves from the category's
// address, and names the person's own nowhere (B6).
func TestJourneySendsAMessageOnAndAnswersFromACategory(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		address := app.MakeAddress("dana")
		_, category := app.MakeCategory(shopDomain)
		app.world.mailOnFor(t, app.NetworkId, 2)
		app.AllowReceiving()

		menu := &letter{From: "bookings", To: address, Subject: "The menu", Text: "The menu is attached.", FileName: "menu.txt", FileText: "Soup, then fish.\r\n"}
		app.world.deliver(t, menu)
		app.SendOn(app.AwaitMail(menu.Subject), "kitchen@"+shopDomain, "Can you cook this?")
		sent := app.AwaitArrival(address, "Can you cook this?")
		if len(sent.To) != 1 || sent.To[0] != "kitchen@"+shopDomain || !strings.Contains(sent.Message, menu.FileName) || !strings.Contains(sent.Message, menu.Text) {
			t.Fatalf("%s sends the message on to %q without all of it: %s", app.Name, sent.To, sent.Message)
		}

		order := &letter{From: "orders", To: category, Subject: "Your order", Text: "Which size do you need?"}
		app.world.deliver(t, order)
		id := ""
		if app.ur != nil {
			id = app.AwaitMail(order.Subject)
		} else {
			label, _, _ := strings.Cut(strings.SplitN(category, "@", 2)[1], ".")
			list := app.Open("MailList")
			list.Act("ShowCategory", label)
			id = app.awaitRow(list, order.Subject)
			list.Close()
		}
		app.SendApproved(&draft{answers: id, text: "Size nine, please."}, false)
		answer := app.AwaitArrival(category, "Size nine, please.")
		if len(answer.To) != 1 || answer.To[0] != "orders@"+shopDomain || strings.Contains(answer.Message, address) {
			t.Fatalf("%s answers %q from the category and shows whose it is: %s", app.Name, answer.To, answer.Message)
		}
	})
}

// The person sends the message on to to, with text above it and the files that it has.
func (self *App) SendOn(id string, to string, text string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)},
			"mail", "forward", id, "--to="+to, "--file="+self.file("on.txt", []byte(text+"\n")))
		return
	}
	page := self.Open("MailCompose")
	defer page.Close()
	page.Act("Forward", id)
	page.Await("its file", func(page Snapshot) bool {
		files := page.List("files")
		return page.Text("state") == "form" && len(files) == 1 && !files[0].Bool("reading") && !files[0].Bool("missing")
	})
	page.Act("SetRecipientText", "to", to, 1)
	page.Act("EnterRecipients", "to")
	page.Act("SetText", text, 1)
	page.Act("SetSendWhenApproved", false)
	page.Await("Send", func(page Snapshot) bool { return page.Bool("can_send") && !page.Bool("send_when_approved") })
	page.Act("Send")
	page.Await("it waits for the person", func(page Snapshot) bool { return page.Bool("waiting") })
	self.Approve("mail_send", shopDomain)
	if end := page.pressingAnswered("the message sent on, once approved", func() { page.Act("Send") }, sendingAt); sendingAt(end) != "done" {
		self.t.Fatalf("%s doesn't send on what its person approved: %s", self.Name, end)
	}
}

// An agent has an address of its own only by its person's yes, who sees it among theirs and deletes it (T8, B9).
func TestJourneyGivesAnAgentAnAddress(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		app.AddApprovalKey()
		_, domain, _ := strings.Cut(app.MakeAddress("dana"), "@")
		name, _ := bot.LaunchHelper()
		address := name + "@" + domain
		app.requireAgentAddress(name, address, false)
		app.MakeAgentAddress(name)
		app.requireAgentAddress(name, address, true)
		app.Restart()
		app.AwaitOnline()
		app.requireAgentAddress(name, address, true)
		app.RemoveAddress(address, yes)
		app.requireAgentAddress(name, address, false)
	})
}

// The agent's page has its address, or none. Burner's list has it only while it holds mail that nobody read.
func (self *App) requireAgentAddress(name string, address string, there bool) {
	self.t.Helper()
	if self.ur != nil {
		self.requireAddress(address, there)
		return
	}
	page := self.Open("AgentMailAddress", name)
	defer page.Close()
	page.Await(fmt.Sprintf("%s to be the agent's: %t", address, there), func(page Snapshot) bool {
		if !there {
			return page.Text("state_id") == "none"
		}
		return page.Text("state_id") == "own" && page.Text("address") == address
	})
}

// The part Email address of the agent's page: Create, and the person's yes.
func (self *App) MakeAgentAddress(name string) {
	self.t.Helper()
	if self.ur != nil {
		self.urApproving(name, nil, "id", "create", name, "--agent")
		return
	}
	page := self.Open("AgentMailAddress", name)
	defer page.Close()
	page.Await("Create", func(page Snapshot) bool { return page.Text("state_id") == "none" && page.Bool("can_create") })
	self.approving(page, "alias_create", name, func() { page.Act("Create") }, func(page Snapshot) string {
		if page.Text("state_id") == "own" {
			return "done"
		}
		return taskAt(page, "task")
	})
}
