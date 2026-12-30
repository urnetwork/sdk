//go:build sidecar_alone

package alone

import (
	"slices"
	"strings"
	"testing"
)

// What looks for spam, and who is told of it (B18, MAIL-6): the person's filter alone at first. They choose the device's own model, which this
// device hasn't got yet, so the page says that, offers to get it and keeps the choice for the devices that have one. A report to URnetwork waits until the person has read
// what one sends. All of it stands after a restart, and going back to the filter alone is one tap.
func TestJourneyChoosesWhatLooksForSpam(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		app.MakeAddress("dana")
		app.requireSpamChoice("", true)
		app.chooseSpamModel("device")
		app.readAndTurnOnReports()
		app.Restart()
		app.AwaitOnline()
		app.requireSpamChoice("device", false)
		app.chooseSpamModel("")
		app.requireSpamChoice("", false)
	})
}

func (self *App) spamPage() (page *View, shown Snapshot) {
	self.t.Helper()
	page = self.openToRead("MailSpam")
	return page, page.Await("the page Spam", func(page Snapshot) bool { return page.Text("read.state") == "content" })
}

func (self *App) requireSpamChoice(id string, reportsWait bool) {
	self.t.Helper()
	if self.ur != nil {
		shown := self.Ur("mail", "spam")
		says := "spam model: off"
		if id != "" {
			says = "spam model: this device's own"
		}
		if !strings.Contains(shown, says) || !strings.Contains(shown, "this device's model isn't downloaded") || strings.Contains(shown, "waits for you to read") != reportsWait {
			self.t.Fatalf("ur mail spam, %q chosen: %s", id, shown)
		}
		return
	}
	page, shown := self.spamPage()
	defer page.Close()
	device := slices.IndexFunc(shown.List("choices"), func(choice Snapshot) bool { return choice.Text("id") == "device" })
	if shown.Text("chosen_id") != id || shown.Bool("reports_wait") != reportsWait || !shown.Bool("has_reports") || !shown.Bool("reports") || shown.Bool("provider_reports") ||
		device < 0 || shown.List("choices")[device].Text("not_here_id") != "model_not_ready" || !shown.List("choices")[device].Bool("can_get_model") || shown.List("choices")[device].Bool("selected") != (id == "device") {
		self.t.Fatalf("%s, %q chosen: %s", self.Name, id, shown)
	}
}

func (self *App) chooseSpamModel(id string) {
	self.t.Helper()
	if self.ur != nil {
		word := id
		if word == "" {
			word = "off"
		}
		self.Ur("mail", "spam", "model", word)
		return
	}
	page, _ := self.spamPage()
	defer page.Close()
	page.Act("Choose", id)
	page.Await("the choice", func(page Snapshot) bool { return page.Text("chosen_id") == id && page.Text("refused_id") == "" })
}

func (self *App) readAndTurnOnReports() {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "mail", "spam", "report", "on")
		if !strings.Contains(shown, "never its text or attachments") || !strings.Contains(shown, "reports to URnetwork: on") {
			self.t.Fatalf("ur mail spam report on: %s", shown)
		}
		return
	}
	page, _ := self.spamPage()
	defer page.Close()
	page.Act("SetReports", true)
	page.Await("the reports", func(page Snapshot) bool { return page.Bool("reports") && !page.Bool("reports_wait") })
}
