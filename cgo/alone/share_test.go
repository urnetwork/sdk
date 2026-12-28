//go:build sidecar_alone

package alone

// share_test.go -- a share between two networks (plan/PORTING-SHARE-NET.md, owner decision 1434) as each side's person works
// it: the giver picks, invites and turns on, the taker looks, accepts and uses, and either of them ends it.

import (
	"encoding/json"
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

// Shares the first thing that the page offers, and answers the code, which is shown once, and that thing's address in this
// network.
func (self *App) InviteNetwork() (code string, target string) {
	self.t.Helper()
	// a network of a few minutes shares with no other: its first week is on probation (DESIGN.md 21.7)
	self.world.age(self.t, self.NetworkId, 8)
	if self.ur != nil {
		target = "192.168.77.0/24"
		args := []string{"bridge", "invite", self.sidecarId() + "=" + target + ",tcp:8080"}
		if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, args...); err == nil || urSharePattern.MatchString(shown) {
			self.t.Fatalf("ur shares without the yes: %s", shown)
		}
		shown := self.UrAnswering(self.signs(), args...)
		made := urSharePattern.FindStringSubmatch(shown)
		if made == nil {
			self.t.Fatalf("ur shows no code: %s", shown)
		}
		return made[1], target
	}
	page := self.openShares()
	defer page.Close()
	page.Act("StartShare")
	offers := page.Await("what can be shared", func(page Snapshot) bool { return len(page.List("draft.candidates")) != 0 }).List("draft.candidates")
	key := offers[0].Text("key")
	page.Act("SetTarget", key, true)
	draft := page.Await("that it is picked", func(page Snapshot) bool {
		return page.Row("draft.candidates", "key", key).Bool("is_on") && page.Bool("draft.can_make")
	})
	page.Act("MakeInvite", draft.Number("draft.revision"))
	self.approveShare(page)
	invite := page.Await("the code", func(page Snapshot) bool { return page.at("invite") != nil })
	if targets := invite.List("invite.targets"); len(targets) == 1 {
		target = targets[0].Text("address")
	}
	if target == "" {
		self.t.Fatalf("%s doesn't say what it shares: %s", self.Name, invite)
	}
	if code = invite.Text("invite.code"); self.Name == "browser" {
		if code != "" {
			self.t.Errorf("ur.io's page has the code")
		}
		if err := json.Unmarshal(self.must(&request{Op: "share_code", View: page.id}), &code); err != nil {
			self.t.Fatal(err)
		}
	}
	if code == "" {
		self.t.Fatalf("%s shows no code: %s", self.Name, invite)
	}
	page.Act("CloseInvite")
	left := page.Await("that the code is put away", func(page Snapshot) bool { return page.at("invite") == nil })
	if left.shows(code) {
		self.t.Errorf("%s still shows the code once it is closed", self.Name)
	}
	return code, target
}

var urSharePattern = regexp.MustCompile(`(?m)^code       (\S+)$`)

// Gives the yes that the page says it waits for, where it does.
func (self *App) approveShare(page *View) {
	self.t.Helper()
	next := page.Await("what comes of it", func(page Snapshot) bool {
		return page.at("waiting") != nil || page.at("invite") != nil || page.Text("notice.outcome_id") != ""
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
	if self.Name == "browser" {
		self.must(&request{Op: "enter_share_code", View: page.id, Args: []any{code}})
	} else {
		page.Act("Look", code)
	}
	return page, page.Await("what the code offers", func(page Snapshot) bool {
		return !slices.Contains([]string{"", "reading"}, page.Text("look.state_id"))
	})
}

func (self *App) requireOffer(look Snapshot, target string) {
	self.t.Helper()
	if look.Text("look.state_id") != "ready" || look.Text("look.network_name") == "" || look.Text("look.network_id") == "" ||
		look.Row("look.targets", "address", target) == nil {
		self.t.Fatalf("%s doesn't show who offers what: %s", self.Name, look)
	}
}

// ur shows on the terminal what a code offers, from from's network, and takes the answer there.
func (self *App) urAcceptShare(from *App, code string, target string, answers []typed) error {
	self.t.Helper()
	shown, err := self.ur.enter(self.t.Context(), answers, "bridge", "accept-invite", code)
	offer, _, asked := strings.Cut(shown, "Accept this invite?")
	if !asked || !strings.Contains(offer, "from       network "+from.NetworkId) || !strings.Contains(offer, target) {
		self.t.Fatalf("ur doesn't show who offers what before it asks: %v: %s", err, shown)
	}
	return err
}

// Reads what a code of from's offers, and says no.
func (self *App) TurnShareDown(from *App, code string, target string) {
	self.t.Helper()
	if self.ur != nil {
		if self.urAcceptShare(from, code, target, []typed{urNo}) == nil || len(self.urShares("taken")) != 0 {
			self.t.Fatal("ur took a share on a no")
		}
		return
	}
	page, look := self.lookAt(code)
	defer page.Close()
	self.requireOffer(look, target)
	page.Act("CancelLook")
	after := page.Await("that the offer is put away", func(page Snapshot) bool { return page.at("look") == nil })
	if len(after.List("taken")) != 0 {
		self.t.Fatalf("%s took a share on a no: %s", self.Name, after)
	}
}

// A code that is worth nothing shows no offer.
func (self *App) LookInVain(code string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), nil, "bridge", "accept-invite", code); err == nil || strings.Contains(shown, "from       network ") {
			self.t.Fatalf("ur shows an offer for a code that is worth nothing: %s", shown)
		}
		return
	}
	page, look := self.lookAt(code)
	defer page.Close()
	if look.Text("look.state_id") != "no_code" || len(look.List("look.targets")) != 0 {
		self.t.Fatalf("%s shows something for a code that is worth nothing: %s", self.Name, look)
	}
}

func (self *App) AcceptShare(from *App, code string, target string) {
	self.t.Helper()
	if self.ur != nil {
		if err := self.urAcceptShare(from, code, target, self.signs()); err != nil {
			self.t.Fatal(err)
		}
		return
	}
	page, look := self.lookAt(code)
	defer page.Close()
	self.requireOffer(look, target)
	page.Act("Accept", look.Number("look.revision"))
	self.approveShare(page)
}

// The shares on side, given or taken, as ur lists them, by the names that a page has for the same.
func (self *App) urShares(side string) (shares []Snapshot) {
	self.t.Helper()
	list := struct {
		Shares []struct {
			ShareId string `json:"share_id"`
			Given   bool   `json:"given"`
			State   string `json:"state"`
			Reason  string `json:"reason"`
			Storage string `json:"storage_device_name"`
			Number  string `json:"key_fingerprint"`
			Targets []struct {
				Here string `json:"here"`
			} `json:"targets"`
		} `json:"shares"`
	}{}
	shown := self.Ur("bridge", "shares", "--json")
	if err := json.Unmarshal([]byte(shown), &list); err != nil {
		self.t.Fatalf("ur lists no shares: %v: %s", err, shown)
	}
	for _, share := range list.Shares {
		if share.Given != (side == "given") {
			continue
		}
		targets := []any{}
		for _, target := range share.Targets {
			targets = append(targets, map[string]any{"here_address": target.Here})
		}
		shares = append(shares, Snapshot{
			"key": share.ShareId, "state_id": share.State, "reason_id": share.Reason, "storage_device_name": share.Storage, "check_number": share.Number, "targets": targets,
		})
	}
	return shares
}

// Waits until this app shows its one share on side (given or taken) as state.
func (self *App) AwaitShare(side string, state string) (share Snapshot) {
	self.t.Helper()
	isIt := func(rows []Snapshot) bool {
		if len(rows) != 1 || rows[0].Text("state_id") != state {
			return false
		}
		share = rows[0]
		return true
	}
	if self.ur != nil {
		self.Until("listing a share that is "+state, func() bool { return isIt(self.urShares(side)) })
		return share
	}
	page := self.openShares()
	defer page.Close()
	page.Await("a share that is "+state, func(page Snapshot) bool { return isIt(page.List(side)) })
	return share
}

// Does act (turn_on, use, end or withdraw) to the one share on side: the question says what it does, and the person says yes to
// it or no.
func (self *App) ActOnShare(side string, act string, answer bool) {
	self.t.Helper()
	if self.ur != nil {
		self.urActOnShare(side, act, answer)
		return
	}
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
	if learn := map[string]string{"turn_on": "turn_on", "use": "use"}[act]; asks.Text("review.servers_learn_id") != learn {
		self.t.Errorf("%s doesn't say what our servers learn by %s: %s", self.Name, act, asks)
	}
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

func (self *App) urActOnShare(side string, act string, answer bool) {
	self.t.Helper()
	shares := self.urShares(side)
	if len(shares) != 1 {
		self.t.Fatalf("ur lists %d shares %s", len(shares), side)
	}
	command := map[string]string{"turn_on": "activate", "use": "use", "end": "end", "withdraw": "end"}[act]
	if !answer {
		if shown, err := self.ur.enter(self.t.Context(), []typed{urNo}, "bridge", command, shares[0].Text("key")); err == nil || !strings.Contains(shown, "not confirmed") {
			self.t.Fatalf("ur goes on after a no to %s: %s", act, shown)
		}
		return
	}
	shown := self.UrAnswering(self.signs(), "bridge", command, shares[0].Text("key"))
	if act == "turn_on" && (!strings.Contains(shown, shares[0].Text("check_number")) || !strings.Contains(shown, "Activate this share for ")) {
		self.t.Errorf("ur doesn't say for how long and with which number: %s", shown)
	}
}

// Waits until this app lists no share on side.
func (self *App) AwaitNoShare(side string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("without the share that ended", func() bool { return len(self.urShares(side)) == 0 })
		return
	}
	page := self.openShares()
	defer page.Close()
	page.Await("that the ended share is gone", func(page Snapshot) bool { return len(page.List(side)) == 0 })
}

// While the device that holds the storage is off, a new share is refused with that as the reason, and no code is made.
func (self *App) RequireShareNeedsTheStorage() {
	self.t.Helper()
	if self.ur != nil {
		shown, err := self.ur.enter(self.t.Context(), self.signs(), "bridge", "invite", self.sidecarId()+"=192.168.78.0/24")
		if err == nil || urSharePattern.MatchString(shown) || !strings.Contains(shown, "storage") {
			self.t.Fatalf("ur doesn't say that the storage is away: %v: %s", err, shown)
		}
		return
	}
	page := self.openShares()
	defer page.Close()
	page.Act("StartShare")
	key := page.Await("what can be shared", func(page Snapshot) bool { return len(page.List("draft.candidates")) != 0 }).List("draft.candidates")[0].Text("key")
	page.Act("SetTarget", key, true)
	draft := page.Await("that it can be made", func(page Snapshot) bool { return page.Bool("draft.can_make") })
	page.Act("MakeInvite", draft.Number("draft.revision"))
	said := page.Await("why there is no code", func(page Snapshot) bool { return page.at("invite") != nil || page.Text("notice.outcome_id") != "" })
	if said.at("invite") != nil || said.Text("notice.outcome_id") != "storage_offline" {
		self.t.Fatalf("%s doesn't say that the storage is away: %s", self.Name, said)
	}
}
