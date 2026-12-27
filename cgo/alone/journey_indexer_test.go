//go:build sidecar_alone

package alone

// journey_indexer_test.go -- mail that comes in while the app is closed (DESIGN-UI.md B10, B11; INTEGRATION.md ENC-3, ENC-4):
// a computer of ours that takes it for a person who has only this app, or another computer of their own that does.

import (
	"testing"
)

// A person whose mail stands with us, with an address of theirs.
func (self *App) startHostedMail() (address string) {
	self.t.Helper()
	self.SignUp()
	// before anything reads how old the account is
	self.world.age(self.t, self.NetworkId, 8)
	self.world.boughtData(self.t, self.NetworkId)
	self.Pay(Compute)
	self.SetUp()
	self.AddApprovalKey()
	self.AwaitOnline()
	return self.MakeAddress("dana")
}

// The person starts an enclave of ours for their network's mail, after its warning. It gets as far as the seller, as every computer does here
// (journey_computers_test.go).
func TestJourneyStartsAnEnclaveForTheNetworksMail(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startHostedMail()
		app.world.credit(t, app.NetworkId, 10*usd)
		app.AcceptTiers()
		app.world.computersDo(t, app.NetworkId, computerNever)
		made := app.ChooseIndexer("post", true)
		defer made.Close()
		made.Approve()
		app.awaitSold()
	})
}

// Another computer of the person's, with ur, takes the mail that comes while this app is closed, and the app has it once it
// is back.
func TestJourneyOtherComputerTakesTheMailWhileTheAppIsClosed(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		address := app.startHostedMail()
		computer := app.Beside("ur")
		computer.SignIn(app)
		app.LetIn(computer, computer.AwaitWaiting())
		computer.AwaitOnline()
		unlock := computer.unlocking(true)
		unlock.optional = true
		// the network's other device first gives it the key of the mail
		app.Until("having its other computer take mail", func() bool {
			_, err := computer.ur.enter(t.Context(), []typed{unlock}, "mail", "enable")
			return err == nil
		})
		if app.ur == nil {
			page := app.Open("MailIndexer")
			page.Await("the computer that takes the mail", func(page Snapshot) bool { return page.Text("receiver") != "" && page.Bool("receiver_online") })
			page.Close()
		}
		dates := &letter{From: "news", To: address, Subject: "Our spring dates", Text: "We open again in March."}
		app.away(func() { app.world.deliver(t, dates) })
		app.AwaitOnline()
		app.ReadMail(app.AwaitMail(dates.Subject), dates.Text)
	})
}
