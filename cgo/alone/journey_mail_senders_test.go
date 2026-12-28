//go:build sidecar_alone

package alone

import (
	"slices"
	"strings"
	"testing"
)

// The Block Wizard (DESIGN-UI.md B23, B24; gate.txt row 30): one sender after another, a choice for each, looked at again and
// changed. Nothing is blocked before Finish, also over a restart; then the one list is left and its mail refused, the one that
// the person keeps comes as before, and the one for later is offered again.
func TestJourneyGoesThroughTheSenders(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		address := app.MakeAddress("dana")
		app.AllowReceiving()
		list := func(name string) string { return app.kind + "-" + name }
		from := func(name string, subject string) *letter {
			return &letter{From: name, To: address, Subject: subject, Text: "Read more on our page.", List: list(name)}
		}
		names := []string{"offers", "news", "digest"}
		for _, name := range names {
			for _, day := range []string{"Monday", "Tuesday", "Wednesday"} {
				message := from(name, "The "+name+" of "+day)
				app.world.deliver(t, message)
				app.AwaitMail(message.Subject)
			}
		}
		if app.ur != nil {
			app.urGoesThroughTheSenders(names, from)
			return
		}

		page := app.Open("MailCleanup")
		page.Act("ShowCleanup", false)
		// a tap on the card that shows, and the next one
		choose := func(want func(name string, card Snapshot) string) {
			t.Helper()
			for range names {
				now := page.Await("a card", func(page Snapshot) bool { return page.Text("page") == "card" && contentIs(page) })
				card := now.List("cards")[int(now.Number("index"))]
				index := slices.IndexFunc(names, func(name string) bool { return strings.Contains(card.Text("key"), list(name)) })
				if index < 0 || card.Number("message_count") != 3 || len(card.Texts("subjects")) == 0 {
					t.Fatalf("%s offers %s", app.Name, card)
				}
				page.Act("Choose", card.Text("key"), want(names[index], card))
				page.Await("the next card, or the summary", func(page Snapshot) bool {
					return page.Text("page") == "summary" || page.Number("index") != now.Number("index")
				})
			}
		}
		// the person means to block two, and changes one of them in the summary
		choose(func(name string, card Snapshot) string {
			if name == "digest" {
				return "later"
			}
			return card.Text("primary")
		})
		summary := page.Await("the summary", func(page Snapshot) bool { return page.Bool("can_finish") })
		if summary.Number("blocked_count") != 2 || summary.Number("unsubscribing_count") != 2 || summary.Number("later_count") != 1 {
			t.Fatalf("%s sums up %s", app.Name, summary)
		}
		kept := ""
		for _, card := range summary.List("cards") {
			if strings.Contains(card.Text("key"), list("news")) {
				kept = card.Text("key")
			}
		}
		page.Act("EditCard", kept)
		page.Await("the card again", func(page Snapshot) bool { return page.Text("page") == "card" })
		page.Act("Choose", kept, "keep")
		page.Await("the summary again", func(page Snapshot) bool { return page.Bool("can_finish") && page.Number("kept_count") == 1 })
		page.Close()

		// nothing is done yet: the person goes away, and comes back to the same choices
		app.Restart()
		app.AwaitOnline()
		still := from("offers", "The offers of Thursday")
		app.world.deliver(t, still)
		page = app.Open("MailCleanup")
		defer page.Close()
		page.Act("ShowCleanup", false)
		summary = page.Await("the choices from before", func(page Snapshot) bool { return page.Bool("resumed") && page.Bool("can_finish") })
		if left := app.world.left(t, list("offers")); left != 0 || summary.Number("blocked_count") != 1 || summary.Number("kept_count") != 1 {
			t.Fatalf("%s left the list %d times before Finish, and has %s", app.Name, left, summary)
		}
		page.Act("Finish", summary.Text("review"))
		if end := page.Await("the end", func(page Snapshot) bool { return page.Text("page") == "done" || page.Text("task.error_id") != "" }); end.Text("page") != "done" {
			t.Fatalf("%s doesn't finish: %s", app.Name, end)
		}
		app.world.awaitLeft(t, list("offers"), 1)
		app.world.awaitRefusal(t, from("offers", "The offers of Friday"))
		friday := from("news", "The news of Friday")
		app.world.deliver(t, friday)
		app.AwaitMail(friday.Subject)
		if left := app.world.left(t, list("news")) + app.world.left(t, list("digest")); left != 0 {
			t.Fatalf("%s left lists that its person didn't leave: %d requests", app.Name, left)
		}

		// the one for later is offered again, and the two that are decided are not
		page.Act("ShowCleanup", false)
		page.Await("the sender for later alone", func(page Snapshot) bool {
			cards := page.List("cards")
			return page.Text("page") == "card" && len(cards) == 1 && strings.Contains(cards[0].Text("key"), list("digest"))
		})
	})
}

// The same way in ur's terminal, sender by sender.
func (self *App) urGoesThroughTheSenders(names []string, from func(name string, subject string) *letter) {
	self.t.Helper()
	const choices, summary = "q stop: ", "Enter stops here: "
	list := func(name string) string { return self.kind + "-" + name }
	screen := self.Terminal("mail", "cleanup")
	for range names {
		card, choice := screen.AwaitText(choices), "u"
		index := slices.IndexFunc(names, func(name string) bool { return strings.Contains(card, list(name)) })
		if index < 0 || !strings.Contains(card, "3 emails") || !strings.Contains(card, "u unsubscribe and block") {
			self.t.Fatalf("ur mail cleanup offers %s", card)
		}
		if names[index] == "digest" {
			choice = "l"
		}
		screen.Type(choice)
	}
	shown := screen.AwaitText(summary)
	number := ""
	for _, line := range strings.Split(shown, "\n") {
		if fields := strings.Fields(line); 1 < len(fields) && strings.Contains(line, list("news")) {
			number = fields[0]
		}
	}
	if !strings.Contains(shown, "2 blocked, 0 kept, 1 later") || !strings.Contains(shown, "Unsubscribing from 2 ") || number == "" {
		self.t.Fatalf("ur mail cleanup sums up %s", shown)
	}
	screen.Type(number)
	screen.Await(choices)
	screen.Type("k")
	if shown = screen.AwaitText(summary); !strings.Contains(shown, "1 blocked, 1 kept, 1 later") {
		self.t.Fatalf("ur mail cleanup sums up %s", shown)
	}
	screen.Enter("")
	screen.Await("nobody was blocked")
	screen.AwaitEnd()

	// nothing is done yet: the person goes away, and comes back to the same choices
	self.Restart()
	self.AwaitOnline()
	self.world.deliver(self.t, from("offers", "The offers of Thursday"))
	screen = self.Terminal("mail", "cleanup")
	screen.Await("Finish your last cleanup")
	if shown = screen.AwaitText(summary); !strings.Contains(shown, "1 blocked, 1 kept, 1 later") {
		self.t.Fatalf("ur mail cleanup lost the choices: %s", shown)
	}
	if left := self.world.left(self.t, list("offers")); left != 0 {
		self.t.Fatalf("ur left the list %d times before the person's yes", left)
	}
	screen.Type("y")
	screen.Await("Cleaned up 3 senders, 1 of them blocked")
	self.world.awaitLeft(self.t, list("offers"), 1)
	self.world.awaitRefusal(self.t, from("offers", "The offers of Friday"))
	friday := from("news", "The news of Friday")
	self.world.deliver(self.t, friday)
	self.AwaitMail(friday.Subject)
	if left := self.world.left(self.t, list("news")) + self.world.left(self.t, list("digest")); left != 0 {
		self.t.Fatalf("ur left lists that its person didn't leave: %d requests", left)
	}
	// the one for later is offered again, and the two that are decided are not
	screen = self.Terminal("mail", "cleanup")
	if card := screen.AwaitText(choices); !strings.Contains(card, "1 of 1") || !strings.Contains(card, list("digest")) {
		self.t.Fatalf("ur mail cleanup offers %s", card)
	}
	screen.Type("q")
	screen.AwaitEnd()
}

// Spam (B20): a message that only says it is from the shop is in Spam, with the reason, and not in the inbox. The person says
// that it isn't spam, and of another one that it is; both stay so.
func TestJourneySeesSpamAndPutsItRight(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		address := app.MakeAddress("dana")
		app.AllowReceiving()
		forged := &letter{From: "bookings", To: address, Subject: "Confirm your card", Text: "Your table waits.", Forged: true}
		honest := &letter{From: "bookings", To: address, Subject: "Come to our party", Text: "Bring everybody."}
		app.world.deliver(t, forged)
		app.world.deliver(t, honest)
		app.AwaitMail(honest.Subject)
		app.awaitIn("spam", forged.Subject)
		app.requireNotIn("inbox", forged.Subject)
		app.requireSpamFor(forged.Subject, "sender_check")

		app.MarkSpam(app.awaitIn("spam", forged.Subject), false)
		app.awaitIn("inbox", forged.Subject)
		app.MarkSpam(app.awaitIn("inbox", honest.Subject), true)
		app.awaitIn("spam", honest.Subject)
		app.Restart()
		app.AwaitOnline()
		app.awaitIn("inbox", forged.Subject)
		app.awaitIn("spam", honest.Subject)
		app.requireNotIn("spam", forged.Subject)
		app.requireNotIn("inbox", honest.Subject)
		app.requireSpamFor(honest.Subject, "verdict")
	})
}

func (self *App) openFolder(folder string) (list *View, shown Snapshot) {
	self.t.Helper()
	list = self.Open("MailList")
	list.Act("ShowAllInboxes")
	list.Act("ShowFolder", folder)
	return list, list.Await("its folder "+folder, func(page Snapshot) bool { return page.Text("folder") == folder && isRead(page) })
}

// The message with subject in the folder: its id.
func (self *App) awaitIn(folder string, subject string) (id string) {
	self.t.Helper()
	if self.ur != nil {
		self.awaitUr("the message "+subject+" in "+folder, func() bool {
			for _, message := range self.urMail("--folder=" + folder) {
				if message.Subject == subject {
					id = message.Id
				}
			}
			return id != ""
		})
		return id
	}
	list, _ := self.openFolder(folder)
	defer list.Close()
	return self.awaitRow(list, subject)
}

func (self *App) requireNotIn(folder string, subject string) {
	self.t.Helper()
	there := false
	if self.ur != nil {
		there = slices.ContainsFunc(self.urMail("--folder="+folder), func(message *urMessage) bool { return message.Subject == subject })
	} else {
		list, shown := self.openFolder(folder)
		defer list.Close()
		there = slices.ContainsFunc(shown.List("rows"), func(row Snapshot) bool { return row.Text("subject") == subject })
	}
	if there {
		self.t.Fatalf("%s has %q in %s", self.Name, subject, folder)
	}
}

// Why the message is spam, as the app says it with the message.
func (self *App) requireSpamFor(subject string, reason string) {
	self.t.Helper()
	id := self.awaitIn("spam", subject)
	if self.ur != nil {
		if read := self.Ur("mail", "read", id); !strings.Contains(strings.ToLower(read), "spam") {
			self.t.Errorf("ur mail read doesn't say that the message is spam, nor why: %s", read)
		}
		return
	}
	page := self.Open("MailMessage")
	defer page.Close()
	page.Act("ShowMessage", id)
	shown := page.Await("the message", func(page Snapshot) bool { return page.Text("message.id") == id && contentIs(page) })
	if !shown.Bool("message.in_spam") || shown.Text("message.spam_reason") != reason {
		self.t.Fatalf("%s says of %q in Spam: %s", self.Name, subject, shown)
	}
}

func (self *App) MarkSpam(id string, spam bool) {
	self.t.Helper()
	change, word := "not_spam", "--not-spam"
	if spam {
		change, word = "spam", "--spam"
	}
	if self.ur != nil {
		self.Ur("mail", "mark", id, word)
		return
	}
	page := self.Open("MailMessage")
	defer page.Close()
	page.Act("ShowMessage", id)
	page.Await("the message", func(page Snapshot) bool { return page.Text("message.id") == id && contentIs(page) })
	page.Act("Change", change)
	page.Await("the change", func(page Snapshot) bool { return page.Bool("message.in_spam") == spam || page.Text("message.id") != id })
}
