//go:build sidecar_alone

package alone

// lasting_test.go -- Settings > Approvals > Lasting approvals: what the person allowed for longer than one time, and Take back.
// ur has `ur approvals lasting` and `ur approvals take-back` for it.

import (
	"encoding/json"
	"strings"
)

// The one approval of kind (program_share) that stands in this app's list.
type lasting struct {
	Id   string `json:"id"`
	Kind string `json:"kind"`
}

// ur's list of kind.
func (self *App) urLasting(kind string) (approvals []lasting) {
	self.t.Helper()
	shown := self.Ur("approvals", "lasting", "--json")
	reading := struct {
		Approvals []lasting `json:"approvals"`
		Unread    []string  `json:"unread"`
	}{}
	if err := json.Unmarshal([]byte(shown), &reading); err != nil {
		self.t.Fatalf("ur approvals lasting: %v: %s", err, shown)
	}
	for _, unread := range reading.Unread {
		if unread == kind {
			self.t.Fatalf("ur can't read what lasts of %s: %s", kind, shown)
		}
	}
	for _, approval := range reading.Approvals {
		if approval.Kind == kind {
			approvals = append(approvals, approval)
		}
	}
	return approvals
}

// The person takes back the one approval of kind that stands: the question says what it ends, and they say yes to it or no. With
// a yes it is in the list no more.
func (self *App) TakeBack(kind string, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		rows := []lasting{}
		self.Until("listing what lasts of "+kind, func() bool { rows = self.urLasting(kind); return len(rows) == 1 })
		if !answer {
			if shown := self.UrAnswering([]typed{urNo}, "approvals", "take-back", rows[0].Id); !strings.Contains(shown, "nothing changed") || len(self.urLasting(kind)) != 1 {
				self.t.Fatalf("ur goes on after a no to a take back: %s", shown)
			}
			return
		}
		if shown := self.UrAnswering([]typed{urYes}, "approvals", "take-back", rows[0].Id); !strings.Contains(shown, "taken back") || len(self.urLasting(kind)) != 0 {
			self.t.Fatalf("ur takes nothing back: %s", shown)
		}
		return
	}
	page := self.Open("StandingApprovals")
	defer page.Close()
	of := func(page Snapshot) (rows []Snapshot) {
		for _, row := range page.List("approvals") {
			if row.Text("kind_id") == kind {
				rows = append(rows, row)
			}
		}
		return rows
	}
	key := ""
	page.Await("what lasts of "+kind+", with Take back", func(page Snapshot) bool {
		if rows := of(page); len(rows) == 1 && rows[0].Bool("can_take_back") {
			key = rows[0].Text("key")
		}
		return key != ""
	})
	page.Act("AskTakeBack", key)
	asks := page.Await("the question", func(page Snapshot) bool { return page.Text("review.approval.key") == key })
	if !answer {
		page.Act("CancelReview")
		if left := page.Await("that the question is gone", func(page Snapshot) bool { return page.at("review") == nil }); len(of(left)) != 1 {
			self.t.Fatalf("%s takes back what the person kept: %s", self.Name, left)
		}
		return
	}
	page.Act("Confirm", asks.Text("review.revision"))
	end := page.Await("what came of it", func(page Snapshot) bool { return page.Text("notice.outcome_id") != "" })
	if id := end.Text("notice.outcome_id"); id != "done" && id != "done_untold" || len(of(end)) != 0 {
		self.t.Fatalf("%s takes nothing back: %s", self.Name, end)
	}
}
