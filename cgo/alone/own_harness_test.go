//go:build sidecar_alone

package alone

// own_harness_test.go -- steps of the journeys in journey_own_harness_test.go that need more than a journey may import.

import (
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Waits until this app knows of a session that is open on claudeModel. Nothing is sent before.
func (self *App) awaitSessionOffer(page *View) {
	self.t.Helper()
	why := "the app says that no session is open"
	if !sidecar.AttachedDeliveryEnabled("claude", claudeVersion, "hook") {
		// one look is enough
		why = "this release hands no harness a task: each way in sidecar's harness_attached_paths.json is open, and none has passed"
	}
	for end := time.Now().Add(waitTimeout); ; time.Sleep(time.Second) {
		found := false
		if self.ur != nil {
			listed, err := self.ur.enter(self.t.Context(), nil, "models", "--harness")
			found = err == nil && strings.Contains(listed, claudeModel)
		} else {
			page.Act("Send", "", claudeModel, "", "auto", "Is anybody there?")
			step := page.Await("what becomes of a task", func(page Snapshot) bool {
				return page.Text("send.step") == "no_session" || page.Text("send.step") == "tiers" || page.Text("send.step") == "failed"
			}).Text("send.step")
			page.Act("CancelSend")
			page.Await("an end of it", func(page Snapshot) bool { return page.Text("send.step") == "" })
			found = step == "tiers"
		}
		if found {
			return
		}
		if !sidecar.AttachedDeliveryEnabled("claude", claudeVersion, "hook") || !time.Now().Before(end) {
			self.t.Fatalf("%s sees no session of the Claude Code that is open on the person's computer: %s", self.Name, why)
		}
	}
}
