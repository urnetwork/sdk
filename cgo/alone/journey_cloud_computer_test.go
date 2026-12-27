//go:build sidecar_alone

package alone

// journey_cloud_computer_test.go -- a person rents a cloud computer of ours and works on it: an agent of theirs sends another one
// there, the person reads that one's session and talks to it, opens the computer to the internet, stops it and deletes it, and
// nothing is paid from then on (T2, T3, T67, B11; INTEGRATION.md ENC-1 and ENC-2; gate.txt kinds 19, 20 and 22). The yes and the
// no of each act that asks are both walked, but for the start's, whose no is TestJourneyRefusesAComputer's.
//
// The seller and the policy that names it are the server's own (server sidecare2e/alone_world_computers_test.go). The computer is
// not: what runs on it is the release's own room, on a machine that whoever runs the journeys brings (alone_world_room_test.go).
// Without one the server says so and the journey is red in every app.
//
// An app counts a computer as running once its own device has read the key of the computer's SSH server through its tunnel
// (sidecar enclave_provision.go, health; sdk device_sidecar_harness_route.go, harnessRoute). Of the programs that stand for the apps
// none has a tunnel (app/starts.go), so the journey is red there at that step until they do, and says it.

import (
	"strings"
	"testing"
	"time"
)

const (
	cloudComputer = "workshop"
	// the name that the container of a computer's agents gives its machine, which no device of a person's has
	cloudComputerHost = "ur-agents"
	// what is counted at once of a computer's time (sidecar model/compute_settings.go, EnclaveInterval). One that was still paid for
	// is charged again within it
	computerBilledTime = 10 * time.Minute
	// a computer reads its person's settings each half minute (sidecar enclave_egress_follow.go)
	computerInternetWait = 2 * time.Minute
)

// Waits until the app says that the computer runs. A room that has ended by itself says why.
func (self *App) awaitComputerRuns(name string) {
	self.t.Helper()
	state := ""
	for end := time.Now().Add(computerStartWait); ; time.Sleep(5 * time.Second) {
		if state = self.ComputerState(name); state == "running" {
			return
		}
		sold := self.world.computers(self.t, self.NetworkId)
		for _, each := range sold {
			if each.Error != "" {
				self.t.Fatalf("the computer that %s started has ended: %s", self.Name, each.Error)
			}
		}
		if !time.Now().Before(end) {
			self.t.Fatalf("%s says that %s is %q and never that it runs. The seller has %+v. An app reads the computer's key through its tunnel, which the journeys' programs don't have", self.Name, name, state, sold)
		}
	}
}

// Harnesses: the computer among the person's own, ready for work.
func (self *App) requireComputerListed(name string) {
	self.t.Helper()
	if self.ur != nil {
		self.awaitShown("the computer among the harnesses", func(shown string) bool { return strings.Contains(shown, name) }, "harness", "ls", "--enclave="+name)
		return
	}
	page := self.Open("Harnesses")
	defer page.Close()
	page.Await("the computer among the harnesses", func(page Snapshot) bool {
		row := page.Row("rows", "name", name)
		return row != nil && row.Text("kind") == "enclave" && (row.Text("status") == "ready" || row.Text("status") == "working")
	})
}

// A session of another agent's, on a computer of the person's.
type computerSession struct {
	app      *App
	talk     string
	page     *View
	terminal *terminal
}

// The Bot sends an agent of its own to the computer, which runs a command there and says what came of it. The answer comes back to
// the person's talk.
func (self *bot) SendToComputer(computer string) (session *computerSession) {
	self.app.t.Helper()
	talk := newTalk() + "helper"
	name := "builder-" + strings.ToLower(talk[4:10])
	self.Script(
		turn{After: "say", Has: "Build it", Calls: []call{{Name: "agent_launch", Arguments: map[string]any{"name": name, "model": privateModelWhole,
			"where": "enclave:" + computer, "instructions": "Build it where you are (" + talk + ")"}}}},
		turn{After: "result", Calls: []call{{Name: "agent_wait", Arguments: map[string]any{"agent": name}}}},
		turn{After: "result", Has: "It is built.", Text: "The workshop has built it."},
	)
	self.app.world.script(self.app.t, talk, plansFirst([]turn{
		{After: "say", Has: "Build it", Calls: []call{{Name: "bash", Arguments: map[string]any{"command": "touch built && ls built && uname -n"}}}},
		// it only goes on where the command ran on the computer
		{After: "result", Has: cloudComputerHost, Text: "It is built."},
		{After: "say", Has: "Is it still there?", Calls: []call{{Name: "bash", Arguments: map[string]any{"command": "ls built && uname -n"}}}},
		{After: "result", Has: cloudComputerHost, Text: "Yes, it is still there."},
	})...)
	self.Say("Build it in the workshop.")
	self.AwaitReply("The workshop has built it.")
	self.AwaitIdle()
	self.AwaitScriptEnd()

	session = &computerSession{app: self.app, talk: talk}
	if self.app.ur != nil {
		session.terminal = self.app.Terminal("harness", "--enclave="+computer, "--plain")
		session.terminal.Await("Attached to remote agent ")
		return session
	}
	harnesses := self.app.Open("Harnesses")
	defer harnesses.Close()
	key, agentId := "", ""
	harnesses.Await("the session on the computer", func(page Snapshot) bool {
		row := page.Row("rows", "name", computer)
		if row == nil {
			return false
		}
		key = row.Text("key")
		if agent := row.Row("agents", "name", name); agent != nil {
			agentId = agent.Text("agent_id")
		}
		return agentId != ""
	})
	session.page = self.app.Open("HarnessThread", key, agentId, "")
	return session
}

// The person writes to the session on the computer, and reads its answer there.
func (self *computerSession) Ask(text string, answer string) {
	self.app.t.Helper()
	text += " (" + self.talk + ")"
	if self.terminal != nil {
		self.terminal.Type(text)
		self.terminal.Await(answer)
		return
	}
	self.page.Await("a session that takes a message", func(page Snapshot) bool { return page.Bool("can.prompt") })
	self.page.Act("Say", "prompt", text)
	self.page.Await("the answer "+answer, func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if !row.Bool("person") && strings.Contains(chatText(page, row.Text("key")), answer) {
				return true
			}
		}
		return false
	})
}

// The person leaves the session. It stays open on the computer.
func (self *computerSession) Close() {
	self.app.t.Helper()
	if self.terminal != nil {
		self.terminal.command.Process.Kill()
		<-self.terminal.ended
		return
	}
	self.page.Close()
}

// The person lets the computer reach the internet by itself, past the network, first with a no to the request and then with a yes.
func (self *App) openComputerToTheInternet(name string) {
	self.t.Helper()
	if self.ur == nil {
		self.openComputerToTheInternetOnItsPage(name)
		return
	}
	for _, decision := range []string{no, yes} {
		change := self.Terminal("enclave", "egress", name, "direct")
		change.Await("[y/N] ")
		change.Type("y")
		self.decide("enclave_egress_direct", decision, []string{name})
		change.AwaitEnd()
		shown := func(shown string) bool { return strings.Contains(shown, "egress direct") }
		if decision == yes {
			self.awaitShown("the computer reaching the internet by itself", shown, "enclave", "show", name)
		} else if listed := self.Ur("enclave", "show", name); shown(listed) {
			self.t.Errorf("ur opens the computer to the internet after its person's no: %s", listed)
		}
	}
}

// The same on the computer's page: the way is chosen, its warning read and the request answered. What the page then calls the
// computer's way is what the computer says itself.
func (self *App) openComputerToTheInternetOnItsPage(name string) {
	self.t.Helper()
	page, id := self.openComputerCard(name)
	defer page.Close()
	for _, decision := range []string{no, yes} {
		var direct Snapshot
		card := page.Await("a way straight to the internet", func(page Snapshot) bool {
			direct = page.Row("enclave.internet.choices", "mode_id", "direct")
			return page.Text("enclave.internet.state_id") == "ready" && page.Bool("enclave.internet.can_change") && direct != nil && direct.Bool("is_available")
		})
		page.Act("ChooseEnclaveInternet", id, int64(card.Number("enclave.version")), direct.Text("key"))
		page.Await("the question before it changes", func(page Snapshot) bool {
			return page.Text("enclave.internet.step_id") == "confirm" && page.Text("enclave.internet.asked_id") == "direct" && page.Text("enclave.internet.warning_id") == "provider_sees"
		})
		if self.Name == "browser" {
			// the page asks on the key's own origin, as it opens
			self.says(decision == yes)
			defer self.says(true)
			page.Act("ConfirmEnclaveInternet", id)
		} else {
			page.Act("ConfirmEnclaveInternet", id)
			self.decide("enclave_egress_direct", decision, []string{name})
		}
		end := page.Await("the end of the change", func(page Snapshot) bool { return page.Text("enclave.internet.step_id") != "working" })
		if end.Text("enclave.internet.step_id") == "failed" {
			self.t.Fatalf("%s's %s to the change fails: %s", self.Name, decision, end)
		}
		if decision == no {
			if end.Text("enclave.internet.chosen_id") != "auto" {
				self.t.Errorf("%s changes the computer's internet access after its person's no: %s", self.Name, end)
			}
			continue
		}
		self.UntilWithin(computerInternetWait, "told by the computer that it reaches the internet by itself", func() bool {
			return page.Now().Text("enclave.internet.mode_id") == "direct"
		})
	}
}

// The page of the computer in Bridge.
func (self *App) openComputerCard(name string) (page *View, id string) {
	self.t.Helper()
	page = self.openBridge()
	row := page.Await("the computer", func(page Snapshot) bool { return page.Row("device_rows", "name", name) != nil }).Row("device_rows", "name", name)
	page.Act("OpenDevice", row.Text("key"))
	card := page.Await("the computer's page", func(page Snapshot) bool { return page.Text("enclave.name") == name })
	return page, card.Text("enclave.id")
}

// Answers what ur's change of a computer asks at its terminal after the person's y: the computer's unlock where the act signs.
func (self *terminal) unlockUntil(end string) {
	self.app.t.Helper()
	if self.AwaitOne("Password: ", end) != end {
		typeHidden(self.screen, password(self.app.t))
		self.Await(end)
	}
}

// Stop, and the yes to its question. The app says that the computer is stopped, and the seller has no machine for it any more.
func (self *App) StopComputer(name string) {
	self.t.Helper()
	if self.ur != nil {
		stop := self.Terminal("enclave", "stop", name)
		stop.Await("[y/N] ")
		stop.Type("y")
		stop.unlockUntil("stop requested for enclave ")
		stop.AwaitEnd()
	} else {
		page, id := self.openComputerCard(name)
		defer page.Close()
		card := page.Await("Stop", func(page Snapshot) bool { return page.Bool("enclave.can_stop") })
		page.Act("StopEnclave", id, int64(card.Number("enclave.version")))
		page.Await("the question before it stops", func(page Snapshot) bool { return page.Text("enclave.stop_step_id") == "confirm" })
		page.Act("ConfirmStopEnclave", id)
		if end := page.Await("the end of the stop", func(page Snapshot) bool { return page.Text("enclave.stop_step_id") != "working" }); end.Text("enclave.stop_step_id") == "failed" {
			self.t.Fatalf("%s doesn't stop the computer: %s", self.Name, end)
		}
	}
	self.UntilWithin(computerStartWait, "shown that the computer is stopped", func() bool { return self.ComputerState(name) == "stopped" })
}

// Delete, its question, and the approval that it files, with a yes or a no.
func (self *App) deleteComputer(name string, decision string) {
	self.t.Helper()
	if self.ur != nil {
		removal := self.Terminal("enclave", "rm", name)
		removal.Await("[y/N] ")
		removal.Type("y")
		self.decide("enclave_delete", decision, []string{name})
		if decision == yes {
			removal.unlockUntil("removed enclave ")
		}
		if removal.AwaitEnd(); decision == no && removal.err == nil {
			self.t.Errorf("ur says that it removed a computer after its person's no: %s", removal.all())
		}
		return
	}
	page, id := self.openComputerCard(name)
	defer page.Close()
	card := page.Await("Delete", func(page Snapshot) bool { return page.Bool("enclave.can_delete") })
	page.Act("DeleteEnclave", id, int64(card.Number("enclave.version")))
	page.Await("the question before it is deleted", func(page Snapshot) bool { return page.Text("enclave.delete_step_id") == "confirm" })
	if self.Name == "browser" {
		// the page asks on the key's own origin, as it opens
		self.says(decision == yes)
		defer self.says(true)
		page.Act("ConfirmDeleteEnclave", id)
	} else {
		page.Act("ConfirmDeleteEnclave", id)
		self.decide("enclave_delete", decision, []string{name})
	}
	end := page.Await("the end of the deletion", func(page Snapshot) bool {
		return page.at("enclave") == nil || page.Text("enclave.delete_step_id") != "working"
	})
	if end.Text("enclave.delete_step_id") == "failed" {
		self.t.Fatalf("%s's %s to the deletion fails: %s", self.Name, decision, end)
	}
}

// The seller has the computer no more, nothing is held back for it, and the balance stays as it is for longer than the time that is
// counted at once.
func (self *App) requireNothingPaidAnyMore(bar *balance, credited int64) {
	self.t.Helper()
	for _, sold := range self.world.computers(self.t, self.NetworkId) {
		if !sold.Deleted {
			self.t.Errorf("the seller still has a computer that %s stopped: %+v", self.Name, sold)
		}
	}
	left := bar.Await("a balance with nothing set aside", func(now Snapshot) bool { return now.Number("set_aside_nano_usd") == 0 })
	bar.requireWhole(left, credited)
	used := left.Number("used_nano_usd")
	if used <= 0 {
		self.t.Errorf("%s shows nothing paid for a computer that ran: %s", self.Name, left)
	}
	for end := time.Now().Add(computerBilledTime + time.Minute); time.Now().Before(end); time.Sleep(30 * time.Second) {
		now := bar.Await("the balance", func(Snapshot) bool { return true })
		if now.Number("used_nano_usd") != used || now.Number("set_aside_nano_usd") != 0 {
			self.t.Fatalf("%s goes on paying after the computer is gone: %s, and before %s", self.Name, now, left)
		}
	}
}

func TestJourneyUsesAComputerInTheCloud(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()
		app.world.computersDo(t, app.NetworkId, computerRuns)

		made := app.ChooseComputer(cloudComputer, false)
		defer made.Close()
		made.Approve()
		app.awaitSold()
		app.awaitComputerRuns(cloudComputer)
		app.requireComputerListed(cloudComputer)

		session := app.NewBot(privateModel).SendToComputer(cloudComputer)
		session.Ask("Is it still there?", "Yes, it is still there.")
		session.Close()
		app.openComputerToTheInternet(cloudComputer)

		app.StopComputer(cloudComputer)
		app.deleteComputer(cloudComputer, no)
		if state := app.ComputerState(cloudComputer); state != "stopped" {
			t.Fatalf("%s says that the computer is %q after its person's no to delete it", app.Name, state)
		}
		app.deleteComputer(cloudComputer, yes)
		app.Until("rid of the computer in its list", func() bool { return app.ComputerState(cloudComputer) == "" })
		app.requireNothingPaidAnyMore(bar, 5*usd)
	})
}
