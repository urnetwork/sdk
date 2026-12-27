//go:build sidecar_alone

package alone

// journey_mail_allowed_test.go -- mail to a domain whose mail server can't be authenticated (row mail-allowed of
// plan/w8/EVERY-APP.md; DESIGN.md §14.4, owner decisions 38 and 436; DESIGN-UI.md B12). It isn't sent, and the app says so. The
// person allows the domain for some days, sends the message to it again, and ends that before its time. On a computer without an
// approval key its own unlock is the yes (owner decision 1558), and until its end the choice stands among what lasts.

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// An old company's domain. Its mail comes in at the shop's mail server, under a name that no certificate there is for, and
// its DNS says nothing of how to tell the server.
const uncheckedDomain = "old-company.example"

// The address of the shop's mail server (MxAddress of the server's worldInternetSenderSettings).
const shopMailAddress = "192.0.2.25"

const allowsMail = "mail_tls_unauthenticated"

func TestJourneyAllowsAMailServerThatCantBeChecked(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		mailHost := "mx." + uncheckedDomain
		app.world.serveDomain(t, uncheckedDomain, []dnsRecord{
			{Name: uncheckedDomain, Type: "MX", Value: "10 " + mailHost + "."},
			{Name: mailHost, Type: "A", Value: shopMailAddress},
		})
		app.startMail()
		address := app.MakeAddress("dana")
		app.world.mailOnFor(t, app.NetworkId, 2)
		app.AllowReceiving()
		// a server that proves itself needs none of this
		app.SendApproved(&draft{from: address, to: "bookings@" + shopDomain, subject: "A table", text: "For two at eight, please."}, false)
		app.world.awaitArrival(t, address, "For two at eight, please.")

		offer := &draft{from: address, to: "sam@" + uncheckedDomain, subject: "The old files", text: "The files of 2019 are ready for you."}
		app.SendUnchecked(offer)
		app.requireNotThere(address, offer.text)

		app.AllowMailTo(uncheckedDomain, false)
		app.requireAllowed("")
		app.AllowMailTo(uncheckedDomain, true)
		app.requireAllowed(uncheckedDomain)
		app.Restart()
		app.AwaitOnline()
		app.requireAllowed(uncheckedDomain)
		app.SendToAllowed(offer)
		if arrival := app.world.awaitArrival(t, address, offer.text); arrival.Subject != offer.subject || !slices.Equal(arrival.To, []string{offer.to}) {
			t.Fatalf("the old company gets %q for %q", arrival.Subject, arrival.To)
		}

		app.TakeBack("mail_server", false)
		app.requireAllowed(uncheckedDomain)
		app.EndMailTo(uncheckedDomain)
		app.requireAllowed("")
		later := &draft{from: address, to: offer.to, subject: "The other files", text: "Those of 2020 are ready too."}
		app.SendUnchecked(later)
		app.requireNotThere(address, later.text)
	})
}

// Nothing with text reached the mail server.
func (self *App) requireNotThere(from string, text string) {
	self.t.Helper()
	for _, arrival := range self.world.arrivals(self.t, from) {
		if strings.Contains(arrival.Message, text) {
			self.t.Fatalf("%s sent mail to a server that nobody could check, and its person had not allowed it: %q", self.Name, arrival.Subject)
		}
	}
}

// Presses Send of a page of MailCompose until the message left it. The app asks for a yes, but where the person's key or
// another device gave one for this recipient before: a computer's unlock approves one message alone (owner decision 280).
func (self *App) sendOnce(page *View, domain string) {
	self.t.Helper()
	send := func() { page.Act("Send") }
	end := page.pressing("the message on its way", send, func(page Snapshot) bool { return sendingAt(page) != "" })
	if sendingAt(end) == "waiting" {
		self.Approve("mail_send", domain)
		end = page.pressingAnswered("the message, once approved", send, sendingAt)
	}
	if sendingAt(end) != "done" {
		self.t.Fatalf("%s doesn't send what its person approved: %s", self.Name, end)
	}
	self.requireNoRequest("mail_send")
}

// The row of what became of the message at domain.
func sentTo(page Snapshot, domain string) Snapshot { return page.Row("sent.domains", "domain", domain) }

// The person sends draft to the domain, which nobody allowed. It isn't sent, and the app says why: in ur a notice in the
// person's mail does.
func (self *App) SendUnchecked(draft *draft) {
	self.t.Helper()
	if self.ur != nil {
		notices := func() int {
			count := 0
			for _, message := range self.urMail() {
				if message.Subject == "Undelivered mail to "+uncheckedDomain {
					count += 1
				}
			}
			return count
		}
		before := notices()
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, self.urSend(draft)...)
		self.awaitUr("a notice that the message wasn't sent", func() bool { return before < notices() })
		self.ReadMail(self.awaitUrMail("Undelivered mail to "+uncheckedDomain), "could not be authenticated", draft.to)
		return
	}
	page := self.writeMail(draft, false)
	defer page.Close()
	self.sendOnce(page, uncheckedDomain)
	page.Await("that it wasn't sent since the server can't be checked, and that the person may allow it", func(page Snapshot) bool {
		row := sentTo(page, uncheckedDomain)
		return row.Text("outcome") == "tls_refused" && row.Bool("can_allow") && row.has("recipients", draft.to) && page.Text("sent.state") == "problem"
	})
}

// Where the choice for the domain that the page shows stands.
func allowingAt(page Snapshot) string {
	if page.Text("shown.act") != "allow" {
		return ""
	}
	return taskAt(page, "shown.task")
}

// The person lets mail go to domain for a week, and says yes to that or no.
func (self *App) AllowMailTo(domain string, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		confirms := []typed{{prompt: "[y/N] ", answer: "y"}}
		args := []string{"mail", "tls", "allow", domain, "--until=" + time.Now().UTC().AddDate(0, 0, 8).Format(time.DateOnly)}
		if !answer {
			self.urRefusing(allowsMail, confirms, args...)
			return
		}
		if shown := self.urApproving(domain, confirms, args...); !strings.Contains(shown, "allowed until") {
			self.t.Fatalf("ur mail tls allow: %s", shown)
		}
		return
	}
	page := self.Open("MailAllowed")
	defer page.Close()
	page.Act("ShowDomain", domain)
	page.Await("the domain, which nobody allowed", func(page Snapshot) bool {
		return isRead(page) && page.Text("shown.domain") == domain && page.Bool("shown.can_allow") && !page.Bool("shown.allowed")
	})
	end := int64(0)
	page.Read("EndMillis", &end, 7)
	if days := time.Until(time.UnixMilli(end)).Hours() / 24; days < 7 || 9 < days {
		self.t.Errorf("%s says that a week ends in %.1f days", self.Name, days)
	}
	allow := func() { page.Act("Allow", domain, 7) }
	if !answer {
		self.refusing(page, allowsMail, domain, allow, allowingAt)
		return
	}
	self.approving(page, allowsMail, domain, allow, allowingAt)
	page.Await("the domain, allowed for a week", func(page Snapshot) bool {
		return page.Bool("shown.allowed") && page.Number("shown.end_millis") == float64(end) && page.Bool("shown.can_end")
	})
}

// Mail goes from this app to domain alone though its server can't be checked, "" for to none.
func (self *App) requireAllowed(domain string) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.Ur("mail", "tls")
		if domain == "" && !strings.Contains(shown, "no domain:") || !strings.Contains(shown, domain+"  until ") && domain != "" {
			self.t.Fatalf("ur mail tls should list %q: %s", domain, shown)
		}
		return
	}
	page := self.Open("MailAllowed")
	defer page.Close()
	page.Await("the allowed domains: "+domain, func(page Snapshot) bool {
		domains := page.List("domains")
		if domain == "" {
			return page.Text("read.state") == "empty" && len(domains) == 0
		}
		return isRead(page) && len(domains) == 1 && domains[0].Text("domain") == domain && domains[0].Bool("allowed")
	})
}

// The person sends draft again, which wasn't sent, now that they allowed its domain: from the message in the Outbox, and in ur
// with the same command.
func (self *App) SendToAllowed(draft *draft) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.unlocking(true)}, self.urSend(draft)...)
		return
	}
	outbox := self.Open("MailOutbox")
	key := ""
	outbox.Await("the message that wasn't sent", func(page Snapshot) bool {
		row := page.Row("rows", "subject", draft.subject)
		key = row.Text("key")
		return row.Text("state") == "problem"
	})
	outbox.Close()
	page := self.Open("MailCompose")
	defer page.Close()
	page.Act("Continue", key)
	page.Await("the message that wasn't sent", func(page Snapshot) bool { return sentTo(page, uncheckedDomain).Bool("can_allow") })
	page.Act("SendToAllowed", uncheckedDomain)
	page.Await("the same message, not sent yet", func(page Snapshot) bool {
		return page.Text("state") == "form" && page.Bool("can_send") && page.Text("subject.text") == draft.subject && page.shows(draft.to)
	})
	self.sendOnce(page, uncheckedDomain)
	page.Await("that it is on its way", func(page Snapshot) bool {
		return page.Text("sent.state") == "on_way" || page.Text("sent.state") == "sent"
	})
}

// The person ends it before the week is over. That takes a right away, and needs no approval.
func (self *App) EndMailTo(domain string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "mail", "tls", "end", domain); !strings.Contains(shown, "now goes out only through") {
			self.t.Fatalf("ur mail tls end: %s", shown)
		}
		return
	}
	page := self.Open("MailAllowed")
	defer page.Close()
	page.Await("the domain", func(page Snapshot) bool { return page.Row("domains", "domain", domain).Bool("can_end") })
	page.Act("End", domain)
	page.Await("that it ended", func(page Snapshot) bool { return page.Text("read.state") == "empty" && len(page.List("domains")) == 0 })
	self.requireNoRequest(allowsMail)
}
