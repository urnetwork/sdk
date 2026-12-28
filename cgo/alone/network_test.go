//go:build sidecar_alone

package alone

// network_test.go -- the person's network in their app: its name, and what Bridge shows of its devices.

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What closes the address that ur opened.
var exposedPattern = regexp.MustCompile(`ur bridge close (\S+) withdraws it`)

// The network's name on the profile, as the server has it.
func (self *App) NetworkName() (name string) {
	self.t.Helper()
	if self.ur != nil {
		self.t.Fatalf("ur shows no profile of its own: %s", self.Ur("account"))
	}
	if err := json.Unmarshal(self.must(&request{Op: "network_name"}), &name); err != nil {
		self.t.Fatal(err)
	}
	return name
}

// Gives the network another name, and answers what the app says where it takes none.
func (self *App) RenameNetwork(name string) (refusal string) {
	self.t.Helper()
	if self.ur != nil {
		self.t.Fatalf("ur gives the network no name: %s", self.Ur("account"))
	}
	if err := json.Unmarshal(self.must(&request{Op: "rename_network", Args: []any{name}}), &refusal); err != nil {
		self.t.Fatal(err)
	}
	return refusal
}

// Whether the person's computer lists its own ports in Bridge: a phone and a browser have none.
func (self *App) hasPorts() bool {
	return self.Name == "windows" || self.Name == "linux" || self.Name == "mac" || self.ur != nil
}

// A server of the person's own on this computer, for as long as the test. Answers its port.
func (self *App) StartServer() (port int) {
	self.t.Helper()
	listener, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		self.t.Fatal(err)
	}
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("the person's page"))
	})}}
	server.Start()
	self.t.Cleanup(server.Close)
	return listener.Addr().(*net.TCPAddr).Port
}

// Bridge, once the person has read what it tells the network of this device and said yes to it.
func (self *App) openBridge() *View {
	self.t.Helper()
	page := self.Open("Bridge")
	start := page.Await("the network's devices", func(page Snapshot) bool {
		// a browser is no computer of the network's, so a person who has nothing else sees an empty list
		return page.Text("read.state") == "content" || page.at("live.disclosure") != nil || self.Name == "browser" && page.Text("read.state") == "empty"
	})
	// the text stays on the page once the person has said yes to it, and asks nothing more
	if self.Name != "browser" && start.at("live.disclosure") != nil && !start.Bool("live.disclosure.acknowledged") {
		version := start.Number("live.disclosure.version")
		page.Act("OpenDisclosure", version)
		page.Await("that the text is open", func(now Snapshot) bool {
			if changed := now.Number("live.disclosure.version"); changed != version {
				// it was read anew before the tap came, and the person taps once more
				version = changed
				page.Act("OpenDisclosure", version)
				return false
			}
			return now.Bool("live.can_acknowledge")
		})
		page.Act("AcknowledgeDisclosure", version)
	}
	return page
}

// port as ur lists it on the person's device that is whose, "this_device" or "own", nil where it doesn't. The first list asks the
// person what a page does in Bridge.
func (self *App) urListener(whose string, port int) (entry Snapshot) {
	self.t.Helper()
	self.UrAnswering([]typed{{prompt: "Not now: ", answer: "I understand", optional: true}, {prompt: "[y/N] ", answer: "y", optional: true}}, "listeners")
	shown, list := self.Ur("listeners", "--json", "--all"), Snapshot{}
	if err := json.Unmarshal([]byte(shown), &list); err != nil {
		self.t.Fatalf("ur lists no ports: %v: %s", err, shown)
	}
	for _, device := range list.List("devices") {
		for _, listed := range device.List("entries") {
			if device.Text("whose") == whose && int(listed.Number("port")) == port && listed.Text("badge") != "hidden" {
				entry = listed
			}
		}
	}
	return entry
}

// Waits until this app's Bridge lists port on the person's one other device, or doesn't.
func (self *App) AwaitPort(port int, listed bool) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("listing port "+strconv.Itoa(port), func() bool { return (self.urListener("own", port) != nil) == listed })
		return
	}
	page := self.openBridge()
	defer page.Close()
	device := page.Await("the other device", func(page Snapshot) bool { return page.Row("device_rows", "whose_id", "own") != nil })
	page.Act("OpenDevice", device.Row("device_rows", "whose_id", "own").Text("key"))
	page.Await("its ports", func(page Snapshot) bool {
		found := false
		for _, row := range page.List("endpoint_rows") {
			found = found || int(row.Number("port")) == port
		}
		return page.Bool("endpoints_open") && found == listed
	})
}

// Settings of this computer's own port in Bridge: its label, or whether the others see it.
func (self *App) changePort(port int, act func(page *View, key string)) {
	self.t.Helper()
	page := self.openBridge()
	defer page.Close()
	here := page.Await("this computer", func(page Snapshot) bool { return page.Row("device_rows", "whose_id", "this_device") != nil })
	page.Act("OpenDevice", here.Row("device_rows", "whose_id", "this_device").Text("key"))
	key, unconfirmed := "", false
	page.Await("its port", func(page Snapshot) bool {
		for _, row := range page.List("local.ports") {
			if int(row.Number("port")) == port {
				key = row.Text("key")
			}
		}
		unconfirmed = page.Bool("local.unconfirmed")
		return key != ""
	})
	if unconfirmed {
		page.confirmsDevice()
	}
	act(page, key)
}

// On Bridge, where this computer's own ports stand open: the person lets their other devices see them.
func (self *View) confirmsDevice() {
	self.app.t.Helper()
	again := float64(0)
	self.Act("ConfirmDevice")
	self.Await("that the others are told", func(now Snapshot) bool {
		id := now.Number("change.id")
		switch asks := now.Text("change.act_id") == "confirm_device"; {
		case asks && now.Text("change.state_id") == "confirm":
			// the page shows the ports that the others will see, and asks
			self.Act("ConfirmChange", id)
			return false
		case asks && now.Text("change.state_id") == "changed" && id != again:
			// a program opened or closed a port meanwhile, so the page has another list to say yes to
			again = id
			self.Act("ConfirmDevice")
			return false
		}
		return !now.Bool("local.unconfirmed")
	})
}

// The person lets their other devices see what this computer has, at the computer itself: before that it is one of theirs
// with no name and no port in Bridge.
func (self *App) TellTheOthers() {
	self.t.Helper()
	if self.ur != nil {
		self.urListener("this_device", 0)
		return
	}
	page := self.openBridge()
	defer page.Close()
	here := page.Await("this computer", func(page Snapshot) bool { return page.Row("device_rows", "whose_id", "this_device") != nil })
	page.Act("OpenDevice", here.Row("device_rows", "whose_id", "this_device").Text("key"))
	if page.Await("its own ports", func(page Snapshot) bool { return page.at("local") != nil }).Bool("local.unconfirmed") {
		page.confirmsDevice()
	}
}

func (self *App) LabelPort(port int, label string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("listing its own port", func() bool { return self.urListener("this_device", port) != nil })
		self.UrAnswering([]typed{urYes}, "listeners", "label", strconv.Itoa(port), label)
		self.Until("showing the label", func() bool { return strings.Contains(self.urListener("this_device", port).Text("desc"), label) })
		return
	}
	self.changePort(port, func(page *View, key string) {
		page.Act("SetPortLabel", key, label, "")
		page.Await("the label", func(page Snapshot) bool {
			row := page.Row("local.ports", "key", key)
			return row != nil && row.Text("label") == label
		})
	})
}

func (self *App) HidePort(port int, hide bool) {
	self.t.Helper()
	if self.ur != nil {
		if hide {
			self.Ur("listeners", "hide", strconv.Itoa(port))
			return
		}
		if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, "listeners", "unhide", strconv.Itoa(port)); err == nil {
			self.t.Fatalf("ur shows a port again after a no: %s", shown)
		}
		self.UrAnswering([]typed{urYes}, "listeners", "unhide", strconv.Itoa(port))
		return
	}
	self.changePort(port, func(page *View, key string) {
		page.Act("SetPortHidden", key, hide)
		page.Await("whether it is hidden", func(now Snapshot) bool {
			if now.Text("change.port_key") == key && now.Text("change.state_id") == "confirm" {
				// showing it again asks first
				page.Act("ConfirmChange", now.Number("change.id"))
				return false
			}
			row := now.Row("local.ports", "key", key)
			return row != nil && row.Bool("hidden") == hide
		})
	})
}

// Moves the network's storage from this device to us, on the page of the move: it lists what moves, and the person says yes.
func (self *App) MoveStorage() {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering(self.signs(), "storage", "migrate"); !strings.Contains(shown, "done: ") {
			self.t.Fatalf("ur doesn't move the storage: %s", shown)
		}
		return
	}
	page := self.startStorageMove("LookForPro")
	defer page.Close()
	page.awaitMove("that it moved", "done")
}

// The page of the move, as look opens it, once the person said yes to what it lists.
func (self *App) startStorageMove(look string) (page *View) {
	self.t.Helper()
	page = self.Open("StorageMove")
	page.Act(look)
	offer := page.Await("what moves", func(page Snapshot) bool { return page.Bool("move.can_start") || page.Text("move.blocked_id") != "" })
	if !offer.Bool("move.can_start") {
		self.t.Fatalf("%s can't move the storage: %s", self.Name, offer)
	}
	page.Act("StartMove", offer.Number("move.plan_version"), "")
	return page
}

// Waits until the move is at stepId, and not failed.
func (self *View) awaitMove(what string, stepId string) {
	self.app.t.Helper()
	if end := self.Await(what, func(page Snapshot) bool {
		return slices.Contains([]string{stepId, "failed"}, page.Text("move.step_id"))
	}); end.Text("move.step_id") != stepId {
		self.app.t.Fatalf("%s doesn't move the storage: %s", self.app.Name, end)
	}
}

// The page of a colleague's port in Bridge, once it is shown as badge says.
func (self *App) openEntry(port int, badges ...string) (page *View, shown Snapshot) {
	self.t.Helper()
	page = self.openBridge()
	device := page.Await("the colleague's computer", func(page Snapshot) bool { return page.Row("device_rows", "whose_id", "member") != nil })
	page.Act("OpenDevice", device.Row("device_rows", "whose_id", "member").Text("key"))
	key := ""
	page.Await("the colleague's port", func(page Snapshot) bool {
		for _, row := range page.List("endpoint_rows") {
			if int(row.Number("port")) == port {
				key = row.Text("key")
			}
		}
		return key != ""
	})
	page.Act("OpenEntry", key)
	return page, page.Await("the port to be "+strings.Join(badges, " or "), func(page Snapshot) bool {
		return slices.Contains(badges, page.Text("entry.badge_id"))
	})
}

// Waits until Bridge shows the colleague's port as one of badges.
func (self *App) AwaitEntry(port int, badges ...string) {
	self.t.Helper()
	page, _ := self.openEntry(port, badges...)
	page.Close()
}

// The Team has access rules of its own from here on. A network that began as a Team has them since then (sidecar's
// planFirstTeamAcl); one that became a Team later has those that count for every network, until somebody starts its own.
func (self *App) StartRules() {
	self.t.Helper()
	if self.ur != nil {
		if strings.Contains(self.Ur("acl", "show"), "ur acl start") {
			self.UrAnswering(self.signs(), "acl", "start")
		}
		return
	}
	rules := self.Open("TeamRules")
	shown := rules.Await("the access rules", func(page Snapshot) bool {
		return page.Text("read.state") == "content" || page.Text("read.state") == "empty"
	})
	rules.Close()
	if !shown.Bool("has_policy") {
		self.changeRules(func(rules *View) { rules.Act("StartPolicy") })
	}
}

// The id of ur's rule with note, whose lines stand under it.
func (self *App) urRule(note string) (id string) {
	self.t.Helper()
	self.Until("listing the rule", func() bool {
		id = ""
		for _, line := range strings.Split(self.Ur("acl", "show"), "\n") {
			if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
				id = strings.Fields(line)[0]
			} else if strings.TrimSpace(line) == "note: "+note {
				return id != ""
			}
		}
		return false
	})
	return id
}

// Opens the colleague's port, which the page says is blocked, by the one rule that the page shows for it.
func (self *App) OpenPort(port int) {
	self.t.Helper()
	page, _ := self.openEntry(port, "blocked")
	defer page.Close()
	plan := page.Await("the rule that would open it", func(page Snapshot) bool {
		return page.Bool("rule.can_add") || page.Text("rule.unplanned_id") != ""
	})
	if !plan.Bool("rule.can_add") || plan.Text("rule.rule") == "" {
		self.t.Fatalf("%s offers no rule: %s", self.Name, plan)
	}
	page.Act("AddRule", plan.Text("rule.id"))
	page.Await("that the rule is added", func(page Snapshot) bool { return page.Text("rule.step_id") == "added" })
}

// The rules that reach port and that aren't among those before.
func (self *App) rulesSince(before []string) (keys []string) {
	self.t.Helper()
	rules := self.Open("TeamRules")
	defer rules.Close()
	shown := rules.Await("the access rules", func(page Snapshot) bool { return page.Text("read.state") == "content" })
	for _, row := range shown.List("rows") {
		if !slices.Contains(before, row.Text("key")) {
			keys = append(keys, row.Text("key"))
		}
	}
	return keys
}

// Takes the rules of keys out of the access rules.
func (self *App) RemoveRules(keys []string) {
	self.t.Helper()
	self.changeRules(func(rules *View) {
		for _, key := range keys {
			rules.Act("RemoveRule", key)
			rules.Await("that the rule goes", func(page Snapshot) bool { return page.Row("rows", "key", key).Text("mark_id") == "removed" })
		}
		rules.Act("Review")
	})
}
