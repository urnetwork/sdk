//go:build sidecar_alone

package alone

// computers_test.go -- a cloud computer of ours, as its person starts one: New enclave on Account › Bridge and its form (T3,
// T67), or `ur enclave create`; the terms, the request for the start (kind 19) and what became of it.

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

type newComputer struct {
	app  *App
	name string
	// it takes the network's mail, and isn't for agents
	indexer     bool
	hourNanoUsd int64
	// what is set aside for 30 days, 0 for nothing
	monthNanoUsd int64

	// the form; ur has a terminal
	page     *View
	terminal *terminal
}

// What the screen shows now, which may be on its way to something else.
func (self *View) Now() (now Snapshot) {
	self.app.t.Helper()
	if err := json.Unmarshal(self.app.must(&request{Op: "read", View: self.id}), &now); err != nil {
		self.app.t.Fatal(err)
	}
	return now
}

// As Until, for what may take longer than a person waits before a screen.
func (self *App) UntilWithin(within time.Duration, what string, is func() bool) {
	self.t.Helper()
	for end := time.Now().Add(within); !is(); time.Sleep(5 * time.Second) {
		if !time.Now().Before(end) {
			self.t.Fatalf("%s: after %s still not %s", self.Name, within, what)
		}
	}
}

// Account › Bridge, New enclave: the first one opens the form. ur.io has the form on a page of its own.
func (self *App) openComputerForm() *View {
	self.t.Helper()
	bridge := self.openBridge()
	defer bridge.Close()
	offer := bridge.Await("New enclave", func(page Snapshot) bool { return page.at("new_enclave") != nil })
	opened := offer.Number("new_enclave.open_form")
	bridge.Act("MakeEnclave", int64(offer.Number("new_enclave.version")))
	bridge.Await("that the form opens", func(page Snapshot) bool { return opened < page.Number("new_enclave.open_form") })
	if self.Name == "browser" {
		page := self.Open("EnclaveLaunch")
		page.Act("Open", "task")
		return page
	}
	page := self.Open("ComputePlans")
	page.Act("OpenEnclave", "task")
	return page
}

// Burner, Mail indexer (B10): of its ways, the one of a computer of ours, which opens the form for the network's mail.
func (self *App) openIndexerForm() *View {
	self.t.Helper()
	ways := self.Open("MailIndexer")
	defer ways.Close()
	ways.Await("a computer of ours among the ways", func(page Snapshot) bool { return page.Row("options", "id", "sellers") != nil })
	if self.Name == "browser" {
		page := self.Open("EnclaveLaunch")
		page.Act("Open", "enclave")
		return page
	}
	page := self.Open("ComputePlans")
	page.Act("OpenEnclave", "enclave")
	return page
}

// Fills the form of a new computer, up to the terms that the person reads before the last button. month sets aside what 30 days cost.
func (self *App) ChooseComputer(name string, month bool) *newComputer {
	self.t.Helper()
	made := &newComputer{app: self, name: name}
	made.choose(month)
	return made
}

// As ChooseComputer, for one that takes the network's mail.
func (self *App) ChooseIndexer(name string, month bool) *newComputer {
	self.t.Helper()
	made := &newComputer{app: self, name: name, indexer: true}
	made.choose(month)
	return made
}

func (self *newComputer) choose(month bool) {
	self.app.t.Helper()
	if self.app.ur != nil {
		self.chooseInTerminal(month)
		return
	}
	if self.indexer {
		self.page = self.app.openIndexerForm()
	} else {
		self.page = self.app.openComputerForm()
	}
	self.page.Await("the sellers", func(page Snapshot) bool { return page.Text("launch.read.state") == "content" })
	self.page.Act("SetEnclaveName", self.name)
	self.page.Act("SetEnclaveShape", computerShape)
	form := self.page.Await("the seller of "+computerShape, func(page Snapshot) bool {
		return page.Text("launch.shape") == computerShape && page.Row("sellers", "provider", computerSeller) != nil
	})
	self.hourNanoUsd = int64(form.Row("sellers", "provider", computerSeller).Number("hour_nano_usd"))
	self.page.Act("ChooseSeller", computerSeller)
	self.page.Act("SetReserve", month)
	form = self.page.Await("a form that is filled", func(page Snapshot) bool {
		return page.Text("launch.provider") == computerSeller && page.Bool("launch.reserve") == month && page.Text("button.act") == "review" && page.Text("button.state") == "ready"
	})
	self.page.Act("Proceed", form.Text("button.offer_id"))
}

// The terms before the last button: they are the form's, and say who can read what the computer does.
func (self *newComputer) AwaitTerms() {
	self.app.t.Helper()
	if self.page == nil {
		self.terminal.Await("Request approval for this launch?")
		return
	}
	review := self.page.Await("the terms", func(page Snapshot) bool {
		if id := page.Text("launch.error_id"); id != "" {
			self.app.t.Fatalf("%s shows no terms: %s", self.app.Name, page)
		}
		return page.Text("launch.state") == "review"
	})
	if review.Text("launch.terms.name") != self.name || review.Text("launch.terms.shape") != computerShape || review.Text("launch.terms.provider") != computerSeller ||
		int64(review.Number("launch.terms.hour_nano_usd")) != self.hourNanoUsd || review.Text("launch.terms.tier_id") == "" {
		self.app.t.Errorf("%s shows other terms than those of the form: %s", self.app.Name, review)
	}
	self.monthNanoUsd = int64(review.Number("launch.terms.reserve_nano_usd"))
}

var urComputerPrice = regexp.MustCompile(`\$([0-9.]+) an hour`)

func (self *newComputer) chooseInTerminal(month bool) {
	self.app.t.Helper()
	listed := self.app.Ur("enclave", "create", "--machines")
	for _, line := range strings.Split(listed, "\n") {
		if fields := strings.Fields(line); 1 < len(fields) && fields[0] == computerSeller && fields[1] == computerShape {
			if price := urComputerPrice.FindStringSubmatch(line); price != nil {
				dollars, err := strconv.ParseFloat(price[1], 64)
				if err != nil {
					self.app.t.Fatal(err)
				}
				self.hourNanoUsd = int64(dollars*float64(usd) + 0.5)
			}
		}
	}
	if self.hourNanoUsd == 0 {
		self.app.t.Fatalf("ur has no price for %s from %s: %s", computerShape, computerSeller, listed)
	}
	reserve, role := "--no-reserve-month", "--role=agents"
	if month {
		reserve = "--reserve-month"
	}
	if self.indexer {
		role = "--role=indexer"
	}
	self.terminal = self.app.Terminal("enclave", "create", self.name, "--shape="+computerShape, "--provider="+computerSeller, role, reserve)
	self.terminal.AwaitOne(sidecar.EnclavePriceText(uint64(self.hourNanoUsd)) + " an hour")
}

// The last button: it asks for the start.
func (self *newComputer) Start() {
	self.app.t.Helper()
	self.AwaitTerms()
	if self.page == nil {
		self.terminal.Type("y")
		return
	}
	if self.app.Name == "browser" {
		// the passkey is asked for with the button itself
		self.app.awaitApprovalKey()
	}
	review := self.page.Await("the last button", func(page Snapshot) bool {
		return page.Text("button.act") == "start" && page.Text("button.state") == "ready"
	})
	self.page.Act("Proceed", review.Text("button.offer_id"))
}

// The person's yes to the start, after they read what it is.
func (self *newComputer) Approve() {
	self.app.t.Helper()
	if self.app.Name != "browser" {
		self.Start()
		self.app.Approve("enclave_create", self.name, computerShape)
		return
	}
	self.app.says(true)
	self.Start()
}

// The person's no. The computer isn't made, and nothing asks for it any more.
func (self *newComputer) Refuse() {
	self.app.t.Helper()
	if self.app.Name != "browser" {
		self.Start()
		self.app.Refuse("enclave_create", self.name, computerShape)
	} else {
		self.app.says(false)
		self.Start()
	}
	self.AwaitNotStarted(waitTimeout)
	self.app.says(true)
	self.app.requireNoRequest("enclave_create")
	if state := self.app.ComputerState(self.name); state != "" {
		self.app.t.Errorf("%s lists a computer that its person refused as %s", self.app.Name, state)
	}
}

// The app says that the start ended without a computer, and never that there is one.
func (self *newComputer) AwaitNotStarted(within time.Duration) {
	self.app.t.Helper()
	if self.page == nil {
		select {
		case <-self.terminal.ended:
		case <-time.After(within):
			self.app.t.Fatalf("%s has not ended, and shows %s", self.terminal.name, self.terminal.unread())
		}
		if shown := self.terminal.unread(); self.terminal.err == nil || strings.Contains(shown, " started") {
			self.app.t.Errorf("ur says that a computer started which didn't: %s", shown)
		}
		return
	}
	end := Snapshot(nil)
	self.app.UntilWithin(within, "told that the computer didn't start", func() bool {
		end = self.page.Now()
		state := end.Text("launch.state")
		return state != "starting" && state != "checking" && state != "review"
	})
	if end.Text("launch.state") == "started" || end.Text("launch.error_id") == "" {
		self.app.t.Errorf("%s doesn't say that the computer didn't start: %s", self.app.Name, end)
	}
}

func (self *newComputer) Close() {
	self.app.t.Helper()
	if self.page != nil {
		self.page.Close()
	}
}

// `ur enclave ls`, the line of one: box (<id>), incarnation 1, creating
var urComputerLine = regexp.MustCompile(`(?m)^(\S+) \([0-9a-f-]+\), incarnation \d+, (\w+)`)

// ur's words for a computer on its way. Its others are the apps' own.
var urComputerStarts = []string{"requested", "creating", "made", "attesting", "provisioned", "joining"}

// Where the app says that the person's computer name is: starting, running, stopping, stopped or failed, "" where it
// lists none.
func (self *App) ComputerState(name string) string {
	self.t.Helper()
	if self.ur != nil {
		for _, line := range urComputerLine.FindAllStringSubmatch(self.Ur("enclave", "ls"), -1) {
			if line[1] == name && slices.Contains(urComputerStarts, line[2]) {
				return "starting"
			}
			if line[1] == name {
				return line[2]
			}
		}
		return ""
	}
	page := self.openBridge()
	defer page.Close()
	// the devices and the computers are read apart
	shown := page.Await("New enclave", func(page Snapshot) bool { return page.at("new_enclave") != nil && !page.Bool("read.refreshing") })
	if row := shown.Row("device_rows", "name", name); row != nil {
		return row.Text("enclave_state_id")
	}
	return ""
}

// Nothing was paid, nothing is held back, and the seller has no computer of this network's any more.
func (self *App) requireNoComputer(bar *balance, credited int64) {
	self.t.Helper()
	self.UntilWithin(computerStartWait, "rid of its computers at the seller", func() bool {
		for _, sold := range self.world.computers(self.t, self.NetworkId) {
			if !sold.Deleted && sold.State != "deleted" && sold.State != computerNoRoom {
				return false
			}
		}
		return true
	})
	bar.requireWhole(bar.Await("the whole of the credits again", func(now Snapshot) bool {
		return now.Number("used_nano_usd") == 0 && now.Number("set_aside_nano_usd") == 0 && now.Number("available_nano_usd") == float64(credited)
	}), credited)
}
