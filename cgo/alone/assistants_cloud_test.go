//go:build sidecar_alone

package alone

// assistants_cloud_test.go -- the same as assistants_test.go on a cloud computer of the person's (owner decision 1613): it is
// turned on from whichever app they have, and their yes under Approvals is what turns it on.

import (
	"strings"
)

// The row of the cloud computer name on the page, once until says yes to it.
func (self *App) awaitAssistantsCloud(page *View, name string, what string, until func(row Snapshot) bool) Snapshot {
	self.t.Helper()
	found := Snapshot(nil)
	page.Await(what, func(page Snapshot) bool {
		row := page.Row("clouds", "name", name)
		if page.Bool("clouds_unread") || row == nil || !until(row) {
			return false
		}
		found = row
		return true
	})
	return found
}

// Turns Assistants on at the cloud computer name: first a no to the question, then a yes, and then the yes under Approvals,
// before which it serves nobody. Answers the address that the person gives to an assistant.
func (self *App) ServeAssistantsInTheCloud(name string) (address string) {
	self.t.Helper()
	if self.ur != nil {
		on := []string{"assistants", "on", "--enclave=" + name}
		if shown := self.UrAnswering([]typed{urNo}, on...); !strings.Contains(shown, "nothing changed") || !strings.Contains(shown, "Cathedral") {
			self.t.Fatalf("ur doesn't say who runs the computer, or serves after a no: %s", shown)
		}
		if shown := self.UrAnswering([]typed{urYes}, on...); !strings.Contains(shown, "waits for your approval") || urAssistantsAddress.MatchString(shown) {
			self.t.Fatalf("ur doesn't ask for the person's approval: %s", shown)
		}
		self.Approve("publish", "assistant-")
		self.Until("having the cloud computer's address up", func() bool {
			shown := self.Ur("assistants", "--enclave="+name)
			if at := urAssistantsAddress.FindStringSubmatch(shown); at != nil && strings.Contains(shown, "Taking new assistants") {
				address = at[1]
			}
			return address != ""
		})
		return address
	}
	page := self.Open("Assistants")
	defer page.Close()
	key := self.awaitAssistantsCloud(page, name, "Turn on for the cloud computer", func(row Snapshot) bool {
		return row.Text("status.state_id") == "off" && row.Bool("status.can_turn_on")
	}).Text("key")
	page.Act("AskTurnOnCloud", key)
	asks := page.Await("the question before it", func(page Snapshot) bool { return page.Text("review.act_id") == "turn_on" })
	if asks.Text("review.cloud.name") != name || asks.Text("review.warning_id") != "cathedral" {
		self.t.Errorf("%s doesn't say which computer it asks about, or who runs it: %s", self.Name, asks)
	}
	page.Act("CancelReview")
	page.Await("that a no asks nobody", func(page Snapshot) bool {
		return page.at("review") == nil && page.Row("clouds", "name", name).Text("status.state_id") == "off"
	})
	page.Act("AskTurnOnCloud", key)
	self.assistantsSayYes(page, "turn_on")
	self.awaitAssistantsCloud(page, name, "that it waits for the approval", func(row Snapshot) bool {
		return row.Text("status.state_id") == "asked" && row.Text("status.address") == ""
	})
	self.Approve("publish", "assistant-")
	taking := self.awaitAssistantsCloud(page, name, "that the cloud computer takes new assistants", func(row Snapshot) bool {
		return row.Text("status.state_id") == "taking"
	})
	if address = taking.Text("status.address"); !strings.HasPrefix(address, "https://assistant-") || !strings.HasSuffix(address, "/mcp") {
		self.t.Fatalf("%s gives the address %q", self.Name, address)
	}
	return address
}

// Turns it off there, which removes every assistant of that computer.
func (self *App) ServeNoAssistantsInTheCloud(name string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering([]typed{urYes}, "assistants", "off", "--enclave="+name); !strings.Contains(shown, "Every assistant of this cloud computer was removed") {
			self.t.Fatalf("ur doesn't turn it off: %s", shown)
		}
		return
	}
	page := self.Open("Assistants")
	defer page.Close()
	key := self.awaitAssistantsCloud(page, name, "Turn off for the cloud computer", func(row Snapshot) bool { return row.Bool("status.can_turn_off") }).Text("key")
	page.Act("AskTurnOffCloud", key)
	self.assistantsSayYes(page, "turn_off")
	self.awaitAssistantsCloud(page, name, "that it is off", func(row Snapshot) bool { return row.Text("status.state_id") == "off" })
}
