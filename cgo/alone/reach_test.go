//go:build sidecar_alone

package alone

// reach_test.go -- another device of the person's by its private name, and whether their devices connect directly
// (journey_reach_test.go).

import (
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"testing"
)

// The calendar as a server at home has it, on the computer that the network calls name.
func (self *World) serveAtHome(t *testing.T, calendar *outsideCalendar, name string) *outsideCalendar {
	t.Helper()
	served, port := *calendar, askWorld[int](t, self, "/calendar/home", url.Values{})
	served.Url = "http://" + net.JoinHostPort(name, strconv.Itoa(port)) + "/"
	return &served
}

// The network's private name for the person's one other device, as this app shows it in Bridge once the person let their
// devices see it there.
func (self *App) PrivateName(other *App) (name string) {
	self.t.Helper()
	other.TellTheOthers()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "Not now: ", answer: "I understand", optional: true}, {prompt: "[y/N] ", answer: "y", optional: true}}, "listeners")
		self.Until("naming the other device", func() bool {
			list := Snapshot{}
			if err := json.Unmarshal([]byte(self.Ur("listeners", "--json", "--all")), &list); err != nil {
				self.t.Fatalf("ur lists no devices: %v", err)
			}
			for _, device := range list.List("devices") {
				if device.Text("whose") == "own" {
					name = device.Text("private_name")
				}
			}
			return name != ""
		})
		return name
	}
	page := self.openBridge()
	defer page.Close()
	page.Await("the private name of the other device", func(page Snapshot) bool {
		if row := page.Row("device_rows", "whose_id", "own"); row != nil {
			name = row.Text("private_name")
		}
		return name != ""
	})
	return name
}

var urDirectLinksPattern = regexp.MustCompile(`(?m)^direct_links:\s+(on|off):`)

func onOrOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// Waits until this app shows that the network's devices connect directly, or don't.
func (self *App) AwaitDirectConnections(on bool) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("direct connections "+onOrOff(on), func() bool {
			shown := urDirectLinksPattern.FindStringSubmatch(self.Ur("admin", "settings"))
			return shown != nil && shown[1] == onOrOff(on)
		})
		return
	}
	page := self.Open("DirectLinks")
	defer page.Close()
	page.Await("direct connections "+onOrOff(on), func(page Snapshot) bool {
		return page.Text("read.state") == "content" && !page.Bool("saving") && page.Bool("on") == on
	})
}

func (self *App) SetDirectConnections(on bool) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering(self.signs(), "admin", "settings", "--direct-links="+onOrOff(on))
		return
	}
	page := self.Open("DirectLinks")
	defer page.Close()
	page.Await("the switch", func(page Snapshot) bool { return page.Bool("can_change") && page.Bool("on") != on })
	page.Act("SetOn", on)
	end := page.Await("that it holds", func(page Snapshot) bool { return !page.Bool("saving") })
	if end.Text("error_id") != "" || end.Bool("on") != on {
		self.t.Fatalf("%s doesn't turn direct connections %s: %s", self.Name, onOrOff(on), end)
	}
}
