//go:build sidecar_alone

package alone

// journey_wake_test.go -- what comes for the person while their app is closed (LIFE-7, HOME-9): a phone's system wakes the app
// (wake_test.go), which says what came and shows it once. The other apps have it at their next start.

import (
	"testing"
	"time"
)

// A message from outside, and a request of the person's own computer that only their yes ends.
func TestJourneyHearsOfWhatCameWhileItWasClosed(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		// the computer is in the network beside the app, so the network's storage is with us
		address := app.startHostedMail()
		app.takeFirstMail(address)
		computer := app.Beside("linux")
		computer.SignIn(app)
		app.LetIn(computer, computer.AwaitWaiting())
		computer.AwaitOnline()
		app.GiveWakeToken()

		app.Quit()
		sent := app.world.post(t, &letter{From: "news", To: address, Subject: "The doors open", Text: "Come at ten."})
		message := app.AwaitNoticeWhileClosed("mail")
		app.world.awaitPosted(t, sent, "taken")
		if id := app.AwaitMail(sent.letter.Subject); message != "" && message != id {
			t.Errorf("the notice of %s leads to %s, and the message is %s", app.Name, message, id)
		}

		app.Quit()
		page, site := computer.Open("NewCategory"), "tickets-"+app.Name+".example"
		defer page.Close()
		page.Act("EditSite", site)
		page.Await("Create", func(page Snapshot) bool { return page.Bool("can_create") })
		page.pressing("the question", func() { page.Act("Create") }, func(page Snapshot) bool { return taskAt(page, "task") == "waiting" })
		app.AwaitNoticeWhileClosed("approval")
		app.Approve("alias_create")
		made := page.pressingAnswered("the category", func() { page.Act("Create") }, func(page Snapshot) string {
			if page.Text("created.address") != "" {
				return "done"
			}
			return taskAt(page, "task")
		})
		if made.Text("created.address") == "" {
			t.Fatalf("%s makes no category that %s approved: %s", computer.Name, app.Name, made)
		}

		app.requireNoWakeOnceSignedOut(computer)
	})
}

// The person signs the phone out: what happens in their network is no longer told there.
func (self *App) requireNoWakeOnceSignedOut(computer *App) {
	self.t.Helper()
	if self.wakePlatform() == "" {
		return
	}
	self.SignOut(false)
	// what was on its way when they signed out
	time.Sleep(10 * time.Second)
	before := len(self.wakes())
	page := computer.Open("NewCategory")
	defer page.Close()
	page.Act("EditSite", "late-"+self.Name+".example")
	page.Await("Create", func(page Snapshot) bool { return page.Bool("can_create") })
	page.pressing("the question", func() { page.Act("Create") }, func(page Snapshot) bool { return taskAt(page, "task") == "waiting" })
	time.Sleep(30 * time.Second)
	if after := len(self.wakes()); after != before {
		self.t.Fatalf("%s is woken %d times after its person signed out", self.Name, after-before)
	}
}
