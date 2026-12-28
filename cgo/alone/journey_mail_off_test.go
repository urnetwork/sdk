//go:build sidecar_alone

package alone

import (
	"strings"
	"testing"
)

// Mail off on this device alone (DESIGN-UI.md B21): what comes meanwhile waits at its sender, also over a restart, and is here
// once the person turned mail on again and allowed it once more.
func TestJourneyTurnsMailOffHere(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		address := app.startReceiving()
		app.TurnMailOffHere()
		meanwhile := app.world.post(t, &letter{From: "orders", To: address, Subject: "While it was off", Text: "Is anybody there?"})
		app.Restart()
		app.AwaitOnline()
		app.awaitMailHere("off")
		app.world.requireWaiting(t, meanwhile)
		app.requireNoMail(meanwhile.letter.Subject)

		app.TurnMailOnHere()
		app.world.awaitPosted(t, meanwhile, "taken")
		app.ReadMail(app.AwaitMail(meanwhile.letter.Subject), "Is anybody there?")
	})
}

// Mail off for the whole network, which its Owner does (B21, owner decisions 1166 and 1257): the network refuses what comes, and
// what was there stays. On again, each device asks once more whether it may receive.
func TestJourneyTurnsMailOffForTheNetwork(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		address := app.startReceiving()
		app.TurnNetworkMail(false)
		app.world.awaitRefusal(t, &letter{From: "orders", To: address, Subject: "To nobody", Text: "Hello?"})
		app.Restart()
		app.AwaitOnline()
		app.awaitNetworkMail(false)
		app.awaitMailOffByOwner(true)
		app.AwaitMail("Before all this")

		app.TurnNetworkMail(true)
		app.Approve("listen")
		again := &letter{From: "orders", To: address, Subject: "Here again", Text: "Good to have you back."}
		app.world.deliver(t, again)
		app.ReadMail(app.AwaitMail(again.Subject), again.Text)
		app.requireNoMail("To nobody")
	})
}

// In a Team, everybody reads that an Owner turned mail off (B1; owner decision 1257). A colleague keeps what came before, writes
// nothing and can't turn it on; the Owner can.
func TestJourneyAColleagueReadsThatMailIsOff(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		owner := app.Beside(app.colleague())
		owner.StartTeam()
		owner.TakeIn(app, "member")
		owner.MakeAddress("office")
		app.AddApprovalKey()
		address := app.MakeAddress("dana")
		app.AllowReceiving()
		app.world.deliver(t, &letter{From: "orders", To: address, Subject: "Before all this", Text: "Your table is ready."})
		app.AwaitMail("Before all this")

		owner.TurnNetworkMail(false)
		app.awaitMailOffByOwner(true)
		app.world.awaitRefusal(t, &letter{From: "orders", To: address, Subject: "To nobody", Text: "Hello?"})
		app.ReadMail(app.AwaitMail("Before all this"), "Your table is ready.")
		app.requireNoMailSwitch()
		app.Restart()
		app.AwaitOnline()
		app.awaitMailOffByOwner(true)

		owner.TurnNetworkMail(true)
		app.awaitMailOffByOwner(false)
	})
}

// Burner's first page for somebody who has addresses there.
func (self *App) awaitMailOffByOwner(off bool) {
	self.t.Helper()
	if self.ur != nil {
		self.awaitUr("the Owner's word on mail", func() bool {
			return strings.Contains(self.Ur("mail", "status"), "an Owner or Admin turned it off for the whole network") == off
		})
		return
	}
	home := self.Open("BurnerHome")
	defer home.Close()
	home.Await("the Owner's word on mail", func(page Snapshot) bool {
		return page.Text("body") == "mail" && page.Bool("turned_off") == off && page.Bool("can_write") != off
	})
}

// Who isn't an Owner or Admin has no switch for the network's mail.
func (self *App) requireNoMailSwitch() {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.UrTrySigningIn(self.signs(), "admin", "mail", "enable"); err == nil {
			self.t.Fatalf("ur turns the network's mail on for a Member: %s", shown)
		}
		return
	}
	page := self.Open("MailRecords")
	defer page.Close()
	shown := page.Await("that mail is off", func(page Snapshot) bool { return page.Text("mail_state") == "off" && page.Bool("turned_off") })
	if shown.Bool("can_turn_on") || shown.Bool("can_turn_off") {
		self.t.Fatalf("%s offers a Member the network's switch: %s", self.Name, shown)
	}
	page.Act("TurnOnMail")
	page.Await("that nothing changed", func(page Snapshot) bool {
		return page.Text("mail_state") == "off" && page.Text("task.state") != "running"
	})
}

// A person whose mail comes in: their address, and one message there.
func (self *App) startReceiving() (address string) {
	self.t.Helper()
	self.startMail()
	address = self.MakeAddress("dana")
	self.takeFirstMail(address)
	return address
}

func (self *App) takeFirstMail(address string) {
	self.t.Helper()
	self.AllowReceiving()
	self.world.deliver(self.t, &letter{From: "orders", To: address, Subject: "Before all this", Text: "Your table is ready."})
	self.AwaitMail("Before all this")
}

// Burner settings' switch for this device, whose page says before it what becomes of the mail.
func (self *App) TurnMailOffHere() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "mail", "disable"); !strings.Contains(shown, "nothing changed") {
			self.t.Fatalf("ur mail disable, on a no: %s", shown)
		}
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "mail", "disable")
		return
	}
	page := self.Open("MailRecords")
	defer page.Close()
	page.Await("the switch, and who else receives", func(page Snapshot) bool { return page.Bool("can_turn_off_here") && page.Text("others") == "none" })
	page.pressing("mail off here", func() { page.Act("TurnOffHere") }, func(page Snapshot) bool {
		return page.Text("here_state") == "off" && page.Text("task.state") != "running"
	})
}

func (self *App) TurnMailOnHere() {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "mail", "enable")
	} else {
		page := self.Open("MailRecords")
		defer page.Close()
		page.Await("the switch", func(page Snapshot) bool { return page.Bool("can_turn_on_here") })
		page.pressing("mail on here", func() { page.Act("TurnOnHere") }, func(page Snapshot) bool { return taskAt(page, "task") != "" })
	}
	self.Approve("listen")
	self.awaitMailHere("on")
}

func (self *App) awaitMailHere(state string) {
	self.t.Helper()
	if self.ur != nil {
		self.awaitUr("mail "+state+" on this computer", func() bool {
			return strings.Contains(self.Ur("mail", "status"), "off on this device") == (state == "off")
		})
		return
	}
	page := self.Open("MailRecords")
	defer page.Close()
	page.Await("mail "+state+" here", func(page Snapshot) bool { return page.Text("here_state") == state })
}

// The network's mail, off or on by its Owner, who confirms what the page says of it. ur.io asks with the person's own sign-in.
func (self *App) TurnNetworkMail(on bool) {
	self.t.Helper()
	act, word := "TurnOffMail", "disable"
	if on {
		act, word = "TurnOnMail", "enable"
	}
	switch self.Name {
	case "ur":
		if !on {
			if shown := self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "admin", "mail", word, "--device"); !strings.Contains(shown, "nothing changed") {
				self.t.Fatalf("ur admin mail %s, on a no: %s", word, shown)
			}
		}
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}, self.signingIn("admin")}, "admin", "mail", word, "--device")
	case "browser":
		self.awaitNetworkMail(!on)
		page := self.Open("SidecarNetworkMail")
		defer page.Close()
		page.Act(strings.TrimSuffix(act, "Mail"))
		if end := page.Await("the switch", func(page Snapshot) bool { return page.Text("state_id") == "done" || page.Text("state_id") == "failed" }); end.Text("state_id") != "done" {
			self.t.Fatalf("ur.io doesn't switch the network's mail: %s", end)
		}
	default:
		page := self.Open("MailRecords")
		defer page.Close()
		page.Await("the network's switch", func(page Snapshot) bool { return page.Bool("can_turn_off") && !on || page.Bool("can_turn_on") && on })
		if end := page.pressing("the answer", func() { page.Act(act) }, func(page Snapshot) bool { return taskAt(page, "task") != "" }); taskAt(end, "task") != "done" {
			self.t.Fatalf("%s doesn't switch the network's mail: %s", self.Name, end)
		}
	}
	self.awaitNetworkMail(on)
}

func (self *App) awaitNetworkMail(on bool) {
	self.t.Helper()
	if self.ur != nil {
		self.awaitUr("the network's mail", func() bool {
			first, _, _ := strings.Cut(self.Ur("mail", "status"), "\n")
			return strings.Contains(first, "off") != on
		})
		return
	}
	page := self.Open("MailRecords")
	defer page.Close()
	page.Await("the network's mail", func(page Snapshot) bool {
		return page.Text("mail_state") == "on" && on || page.Text("mail_state") == "off" && page.Bool("turned_off") && !on
	})
}
