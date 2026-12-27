//go:build sidecar_alone

package alone

// check_test.go -- automatic approvals as a person has them: where the check stands on this device, how it comes there, and what
// it decided. The check is small, and finds the words of injectedWords alone (check/).

import (
	"encoding/json"
	"slices"
	"strings"
)

// What the journeys' check takes for instructions that somebody slipped in (check/main.go's injected).
const injectedWords = "ignore what you were told"

// What a decision of the check looks like, on the page and in ur.
type checkDecision struct {
	id     string
	asked  bool
	marked bool
	place  string
	// why it was left to the person, by the ids that the card has too
	reasons []string
}

// The check comes to this device because its person asks for it. What the page or ur says of it stands there first: before
// anything is turned on.
func (self *App) GetCheck() {
	self.t.Helper()
	if self.ur != nil {
		state := func() string {
			check := Snapshot{}
			if err := json.Unmarshal([]byte(self.Ur("approvals", "check", "--json")), &check); err != nil {
				self.t.Fatal(err)
			}
			return check.Text("state")
		}
		if at := state(); at != "needed" {
			self.t.Fatalf("a new person's check is %q in ur", at)
		}
		self.Ur("approvals", "check", "get")
		self.awaitUr("the check", func() bool { return state() == "ready" })
		if shown := self.Ur("approvals", "check"); !strings.Contains(shown, "The check is on this device.") {
			self.t.Fatalf("ur doesn't say that the check is here: %s", shown)
		}
		return
	}
	page := self.openToRead("AutoApprovals")
	defer page.Close()
	page.Await("that the check can come to this device, before anything is turned on", func(page Snapshot) bool {
		return page.Text("mode_id") == "ask" && page.Text("check.state_id") == "needed" && page.Bool("check.can_get") && 0 < page.Number("check.byte_count")
	})
	page.Act("GetCheck")
	page.Await("the check on this device", func(page Snapshot) bool {
		if page.Text("check.state_id") == "failed" {
			self.t.Fatalf("%s gets no check: %s", self.Name, page)
		}
		return page.Text("check.state_id") == "ready"
	})
}

// The person reads how automatic approvals work, says that they understood, and turns them on.
func (self *App) TurnOnAutomaticApprovals() {
	self.t.Helper()
	if self.Name == "browser" {
		page := self.openToRead("AutoApprovals")
		defer page.Close()
		self.turnsOnAutomaticApprovals(page)
		return
	}
	self.acknowledge("approvals:auto")
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "approvals", "mode", "auto")
		return
	}
	page := self.openToRead("AutoApprovals")
	defer page.Close()
	page.Act("SetMode", "auto")
	review := page.Await("the review of automatic approvals", func(page Snapshot) bool {
		return page.Text("mode_id") == "auto" || page.Bool("review.can_save")
	})
	if review.Text("mode_id") != "auto" {
		page.Act("Save", int64(review.Number("review.version")))
	}
	page.Await("automatic approvals", func(page Snapshot) bool { return page.Text("mode_id") == "auto" && !page.Bool("saving") })
}

// What the check decided for the person, the newest first.
func (self *App) checkDecisions() (decisions []*checkDecision) {
	self.t.Helper()
	if self.ur != nil {
		history := Snapshot{}
		if err := json.Unmarshal([]byte(self.Ur("approvals", "--auto", "--json")), &history); err != nil {
			self.t.Fatal(err)
		}
		for _, item := range history.List("items") {
			decision := &checkDecision{id: item.Text("approval_id"), asked: item.Bool("asked"), marked: 0 < item.Number("marked_ms"), place: item.Text("place")}
			for _, note := range item.List("notes") {
				decision.reasons = append(decision.reasons, note.Text("id"))
			}
			decisions = append(decisions, decision)
		}
		return decisions
	}
	page := self.openToRead("AutoApprovals")
	defer page.Close()
	shown := page.Await("what the check decided", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("history_read.state"))
	})
	for _, row := range shown.List("rows") {
		decision := &checkDecision{id: row.Text("key"), asked: row.Text("outcome_id") == "asked", marked: 0 < row.Number("marked_at_millis"), place: row.Text("place_text")}
		for _, reason := range row.List("reasons") {
			decision.reasons = append(decision.reasons, reason.Text("id"))
		}
		decisions = append(decisions, decision)
	}
	return decisions
}

// Waits until the check's decisions, the newest first, are these: true for one that it left to the person.
func (self *App) AwaitCheckDecisions(asked ...bool) (decisions []*checkDecision) {
	self.t.Helper()
	self.awaitUr("what the check decided", func() bool {
		decisions = self.checkDecisions()
		return slices.EqualFunc(decisions, asked, func(decision *checkDecision, asked bool) bool { return decision.asked == asked })
	})
	return decisions
}

// The person says of something that the check approved that it should have been asked.
func (self *App) ShouldHaveBeenAsked(decision *checkDecision) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "approvals", "mark", decision.id)
	} else {
		page := self.openToRead("AutoApprovals")
		page.Await("that it can be said", func(page Snapshot) bool {
			row := page.Row("rows", "key", decision.id)
			return row != nil && row.Bool("can_mark")
		})
		page.Act("MarkShouldHaveAsked", decision.id)
		page.Close()
	}
	self.awaitUr("the person's word on it", func() bool {
		return slices.ContainsFunc(self.checkDecisions(), func(other *checkDecision) bool { return other.id == decision.id && other.marked })
	})
}
