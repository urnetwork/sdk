//go:build sidecar_alone

package alone

// share_test.go -- a share between two networks (plan/PORTING-SHARE-NET.md, owner decision 1434) as each side's person works
// it: the giver picks, invites and turns on, the taker looks, accepts and uses, and either of them ends it.

import (
	"regexp"
	"slices"
	"strings"
)

// "Shared with other networks", where this person may give and take.
func (self *App) openShares() (page *View) {
	self.t.Helper()
	page = self.Open("NetworkShares")
	shown := page.Await("the shares", func(page Snapshot) bool {
		return slices.Contains([]string{"content", "empty"}, page.Text("read.state")) && (page.Bool("may_share") || page.Text("blocked_id") != "")
	})
	if !shown.Bool("may_share") {
		self.t.Fatalf("%s can't share with another network: %s", self.Name, shown)
	}
	return page
}

// Shares the first thing that the page offers, and answers the code, which is shown once, and that thing's name.
func (self *App) InviteNetwork() (code string, target string) {
	self.t.Helper()
	if self.ur != nil {
		target = self.sidecarId()
		shown := self.UrAnswering(self.signs(), "bridge", "invite", target+"=192.168.77.0/24,tcp:8080")
		if code = shareCodePattern.FindString(shown); code == "" {
			self.t.Fatalf("ur shows no code: %s", shown)
		}
		return code, target
	}
	page := self.openShares()
	defer page.Close()
	page.Act("StartShare")
	offers := page.Await("what can be shared", func(page Snapshot) bool { return len(page.List("draft.candidates")) != 0 }).List("draft.candidates")
	key := offers[0].Text("key")
	target = offers[0].Text("name")
	page.Act("SetTarget", key, true)
	draft := page.Await("that it is picked", func(page Snapshot) bool {
		return page.Row("draft.candidates", "key", key).Bool("is_on") && page.Bool("draft.can_make")
	})
	page.Act("MakeInvite", draft.Number("draft.revision"))
	self.approveShare(page)
	code = page.Await("the code", func(page Snapshot) bool { return page.Text("invite.code") != "" }).Text("invite.code")
	page.Act("CloseInvite")
	left := page.Await("that the code is put away", func(page Snapshot) bool { return page.at("invite") == nil })
	if left.shows(code) {
		self.t.Errorf("%s still shows the code once it is closed", self.Name)
	}
	return code, target
}

var shareCodePattern = regexp.MustCompile(`\b[A-Za-z0-9_-]{32,}\b`)

// Gives the yes that the page says it waits for, where it does.
func (self *App) approveShare(page *View) {
	self.t.Helper()
	next := page.Await("what comes of it", func(page Snapshot) bool {
		return page.at("waiting") != nil || page.Text("invite.code") != "" || page.Text("notice.outcome_id") != ""
	})
	if next.at("waiting") == nil {
		return
	}
	id, action := next.Text("waiting.approval_id"), ""
	if self.Name == "browser" {
		self.await("the approval", &request{Op: "approvals"}, func(channel Snapshot) bool {
			action = channel.Row("items", "approval_id", id).Text("action")
			return action != ""
		})
	} else {
		approvals := self.Open("Approvals")
		approvals.Await("the approval", func(page Snapshot) bool {
			action = page.Row("rows", "key", id).Text("action_id")
			return action != ""
		})
		approvals.Close()
	}
	self.Approve(action)
}

// Types the code and reads what it offers, from which network. The page stays open for the answer.
func (self *App) lookAt(code string) (page *View, look Snapshot) {
	self.t.Helper()
	page = self.openShares()
	page.Act("Look", code)
	return page, page.Await("what the code offers", func(page Snapshot) bool {
		return !slices.Contains([]string{"", "reading"}, page.Text("look.state_id"))
	})
}

func (self *App) requireOffer(look Snapshot, target string) {
	self.t.Helper()
	if look.Text("look.state_id") != "ready" || look.Text("look.network_name") == "" || look.Row("look.targets", "name", target) == nil {
		self.t.Fatalf("%s doesn't show who offers what: %s", self.Name, look)
	}
}

// Reads what a code offers, and says no.
func (self *App) TurnShareDown(code string, target string) {
	self.t.Helper()
	self.requireShareWords("look at a code before accepting it")
	page, look := self.lookAt(code)
	defer page.Close()
	self.requireOffer(look, target)
	page.Act("CancelLook")
	after := page.Await("that the offer is put away", func(page Snapshot) bool { return page.at("look") == nil })
	if len(after.List("taken")) != 0 {
		self.t.Fatalf("%s took a share on a no: %s", self.Name, after)
	}
}

// What a code comes to that nobody can use.
func (self *App) LookInVain(code string) (state string) {
	self.t.Helper()
	self.requireShareWords("look at a code before accepting it")
	page, look := self.lookAt(code)
	defer page.Close()
	return look.Text("look.state_id")
}

func (self *App) AcceptShare(code string, target string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering(self.signs(), "bridge", "accept-invite", code)
		return
	}
	page, look := self.lookAt(code)
	defer page.Close()
	self.requireOffer(look, target)
	page.Act("Accept", look.Number("look.revision"))
	self.approveShare(page)
}

// ur has invite, accept-invite and activate alone today, and the plan names no words for the rest.
func (self *App) requireShareWords(does string) {
	self.t.Helper()
	if self.ur != nil {
		self.t.Fatalf("ur has no command to %s", does)
	}
}

// Waits until this app shows its one share on side (given or taken) as state.
func (self *App) AwaitShare(side string, state string) (share Snapshot) {
	self.t.Helper()
	self.requireShareWords("list what is shared with another network")
	page := self.openShares()
	defer page.Close()
	page.Await("a share that is "+state, func(page Snapshot) bool {
		rows := page.List(side)
		if len(rows) != 1 || rows[0].Text("state_id") != state {
			return false
		}
		share = rows[0]
		return true
	})
	return share
}

// Does act (turn_on, use, end or withdraw) to the one share on side: the question says what it does, and the person says yes to
// it or no.
func (self *App) ActOnShare(side string, act string, answer bool) {
	self.t.Helper()
	self.requireShareWords(strings.ReplaceAll(act, "_", " ") + " a share")
	page := self.openShares()
	defer page.Close()
	key := ""
	page.Await("that it offers "+act, func(page Snapshot) bool {
		if rows := page.List(side); len(rows) == 1 && slices.Contains(rows[0].Texts("act_ids"), act) {
			key = rows[0].Text("key")
		}
		return key != ""
	})
	page.Act("Ask", key, act)
	asks := page.Await("the question", func(page Snapshot) bool { return page.Text("review.act_id") == act && !page.Bool("review.is_reading") })
	if act == "turn_on" && (asks.Text("review.lifetime_id") != "week" || len(asks.List("review.share.targets")) == 0 || asks.Text("review.share.check_number") == "") {
		self.t.Errorf("%s doesn't say for how long, what and with which number: %s", self.Name, asks)
	}
	if !answer {
		page.Act("CancelReview")
		page.Await("that the question is gone", func(page Snapshot) bool { return page.at("review") == nil })
		return
	}
	page.Act("Confirm", asks.Number("review.revision"))
	self.approveShare(page)
	outcome := map[string]string{"turn_on": "on", "use": "using", "end": "ended", "withdraw": "withdrawn"}[act]
	end := page.Await("what came of it", func(page Snapshot) bool { return page.Text("notice.outcome_id") != "" })
	if end.Text("notice.outcome_id") != outcome {
		self.t.Fatalf("%s ends %s with %s", self.Name, act, end)
	}
}
