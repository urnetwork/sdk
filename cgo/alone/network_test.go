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
	return self.Name == "windows" || self.Name == "linux" || self.Name == "mac"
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
		return page.Text("read.state") == "content" || page.at("live.disclosure") != nil
	})
	if self.Name != "browser" && start.at("live.disclosure") != nil {
		version := start.Number("live.disclosure.version")
		page.Act("OpenDisclosure", version)
		page.Await("that the text is open", func(page Snapshot) bool { return page.Bool("live.can_acknowledge") })
		page.Act("AcknowledgeDisclosure", version)
	}
	return page
}

// Waits until this app's Bridge lists port on the person's one other device, or doesn't.
func (self *App) AwaitPort(port int, listed bool) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("listing port "+strconv.Itoa(port), func() bool {
			return strings.Contains(self.Ur("bridge", "devices"), strconv.Itoa(port)) == listed
		})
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
		page.Act("ConfirmDevice")
		page.Await("that the others are told", func(page Snapshot) bool { return !page.Bool("local.unconfirmed") })
	}
	act(page, key)
}

func (self *App) LabelPort(port int, label string) {
	self.t.Helper()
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
	page := self.Open("StorageMove")
	defer page.Close()
	page.Act("LookForPro")
	offer := page.Await("what moves", func(page Snapshot) bool { return page.Bool("move.can_start") || page.Text("move.blocked_id") != "" })
	if !offer.Bool("move.can_start") {
		self.t.Fatalf("%s can't move the storage: %s", self.Name, offer)
	}
	page.Act("StartMove", offer.Number("move.plan_version"), "")
	end := page.Await("that it moved", func(page Snapshot) bool {
		return slices.Contains([]string{"done", "failed"}, page.Text("move.step_id"))
	})
	if end.Text("move.step_id") != "done" {
		self.t.Fatalf("%s doesn't move the storage: %s", self.Name, end)
	}
}
