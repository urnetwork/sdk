//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_rules_view_controller_test.go -- Rules in Burner against a mailbox
// of the test's own: that a rule is turned on over the lists that showed and
// nothing else, that a device with no model says why and turns it off alone, and
// what shows after an answer that was lost.

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

type testMailRules struct {
	*testMailbox
	rule sidecarDeskMailRule
	// what the model says of each list, in order
	lists []*sidecarDeskMailRuleSender
	// the preview the core holds, and how far it is
	reviews int
	checked int
	// what the next one answers instead
	readErr    error
	previewErr error
	writeErr   error
	// it was done, and its answer was lost
	made    bool
	waiting time.Duration
	// another page begins a preview after each of this one's
	isReplaced bool

	reads    int
	previews []string
	writes   []string
}

func newTestMailRules() *testMailRules {
	rules := &testMailRules{
		testMailbox: newTestMailbox(0),
		rule:        sidecarDeskMailRule{id: SidecarMailRuleUnopenedLists, messageMinCount: 4, windowDays: 60, dayMaxCount: 10},
	}
	for _, name := range []string{"letters", "offers", "news"} {
		rules.lists = append(rules.lists, &sidecarDeskMailRuleSender{
			key: "list:" + name + ".example", name: name, address: "hello@" + name + ".example", verified: true, messageCount: 9, lastMillis: 1,
		})
	}
	return rules
}

func (self *testMailRules) readMailRules(ctx context.Context) ([]*sidecarDeskMailRule, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.reads += 1
	if self.readErr != nil {
		return nil, self.readErr
	}
	rule := self.rule
	return []*sidecarDeskMailRule{&rule}, nil
}

func (self *testMailRules) readMailRulePreview(ctx context.Context, ruleId string, review string) (*sidecarDeskMailRulePreview, error) {
	var delay time.Duration
	self.do(func() { delay = self.waiting })
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.previews = append(self.previews, review)
	if err := self.previewErr; err != nil {
		self.previewErr = nil
		return nil, err
	}
	if review == "" {
		self.reviews += 1
		self.checked = 0
	} else if review != fmt.Sprintf("r%d", self.reviews) {
		return nil, &sidecarReadError{id: sidecarMailCodeRuleChanged}
	} else {
		self.checked += 1
	}
	review = fmt.Sprintf("r%d", self.reviews)
	if self.isReplaced {
		self.reviews += 1
	}
	return &sidecarDeskMailRulePreview{
		review: review, lists: slices.Clone(self.lists[:self.checked]), checkedCount: self.checked, toCheckCount: len(self.lists),
		done: self.checked == len(self.lists),
	}, nil
}

func (self *testMailRules) write(ctx context.Context, what string, on bool) ([]*sidecarDeskMailRule, error) {
	var delay time.Duration
	self.do(func() {
		self.writes = append(self.writes, what)
		delay = self.waiting
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	err := self.writeErr
	self.writeErr = nil
	if err == nil || self.made {
		self.rule.on = on
	}
	if err != nil {
		return nil, err
	}
	rule := self.rule
	return []*sidecarDeskMailRule{&rule}, nil
}

func (self *testMailRules) turnOnMailRule(ctx context.Context, review string, keepKeys []string) ([]*sidecarDeskMailRule, error) {
	return self.write(ctx, fmt.Sprintf("on %s %q", review, keepKeys), true)
}

func (self *testMailRules) turnOffMailRule(ctx context.Context, ruleId string) ([]*sidecarDeskMailRule, error) {
	return self.write(ctx, "off "+ruleId, false)
}

func (self *testMailRules) checkWrites(t *testing.T, writes ...string) {
	t.Helper()
	var got []string
	self.do(func() {
		got = self.writes
		self.writes = nil
	})
	if !slices.Equal(got, writes) {
		t.Fatalf("wrote %q, not %q", got, writes)
	}
}

func openTestMailRules(ctx context.Context, rules *testMailRules) *SidecarMailRulesViewController {
	desk := newSidecarMailDesk(ctx, rules, defaultSidecarMailDeskSettings())
	view := newSidecarMailRulesViewController(ctx, rules, desk, defaultSidecarMailRulesSettings())
	view.Start()
	sidecarViewSettle()
	return view
}

// The lists come one after another, the person takes one out, and the rule is
// turned on over that very preview, once.
func TestMailRulesTurnOnOverWhatShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		rules := newTestMailRules()
		view := openTestMailRules(ctx, rules)
		snapshot := view.GetSnapshot()
		rule := snapshot.Rules.Get(0)
		if snapshot.Rules.Len() != 1 || rule.Id != SidecarMailRuleUnopenedLists || rule.On || !rule.CanTurnOn || rule.CanTurnOff || rule.NotHereId != "" ||
			rule.MessageMinCount != 4 || rule.WindowDays != 60 || rule.DayMaxCount != 10 || snapshot.Preview != nil || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("it opens as %+v, %+v", snapshot, rule)
		}
		// nothing showed that it could be turned on over
		view.TurnOn(SidecarMailRuleUnopenedLists, 0)
		view.Preview("another")
		rules.do(func() { rules.waiting = time.Second })
		view.Preview(SidecarMailRuleUnopenedLists)
		time.Sleep(2500 * time.Millisecond)
		preview := view.GetSnapshot().Preview
		if preview == nil || preview.Read.State != SidecarReadLoading || preview.Rows.Len() != 1 || preview.CheckedCount != 1 || preview.ToCheckCount != 3 || preview.CanTurnOn {
			t.Fatalf("while the model reads it is %+v", preview)
		}
		view.TurnOn(SidecarMailRuleUnopenedLists, preview.Version)
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		preview = snapshot.Preview
		if preview.Read.State != SidecarReadContent || preview.Rows.Len() != 3 || preview.LeaveCount != 3 || preview.TodayCount != 3 || !preview.CanTurnOn ||
			preview.Rows.Get(0).Address != "hello@letters.example" || !preview.Rows.Get(0).Leave {
			t.Fatalf("it shows %+v", preview)
		}
		rules.checkWrites(t)

		held := snapshot.Version
		view.Leave("list:offers.example", false)
		view.Leave("list:never.example", false)
		sidecarViewSettle()
		snapshot = view.GetSnapshotSince(held)
		if snapshot.Preview.List.Reset || snapshot.Preview.Rows.Len() != 1 || snapshot.Preview.Rows.Get(0).Leave || snapshot.Preview.LeaveCount != 2 ||
			snapshot.Preview.Version != preview.Version {
			t.Fatalf("with one taken out it is %+v, %+v", snapshot.Preview, snapshot.Preview.List)
		}
		view.TurnOn(SidecarMailRuleUnopenedLists, preview.Version)
		view.TurnOn(SidecarMailRuleUnopenedLists, preview.Version)
		view.Leave("list:news.example", false)
		view.CancelPreview()
		time.Sleep(time.Millisecond)
		if snapshot := view.GetSnapshot(); !snapshot.Rules.Get(0).Working || snapshot.Preview == nil || !snapshot.Preview.Working || snapshot.Preview.CanTurnOn {
			t.Fatalf("while it is turned on it is %+v", snapshot)
		}
		sidecarViewSettle()
		rules.checkWrites(t, `on r1 ["list:offers.example"]`)
		snapshot = view.GetSnapshot()
		if rule := snapshot.Rules.Get(0); snapshot.Preview != nil || snapshot.ErrorId != "" || !rule.On || rule.CanTurnOn || !rule.CanTurnOff || rule.Working {
			t.Fatalf("on it is %+v, %+v", snapshot, rule)
		}

		view.Preview(SidecarMailRuleUnopenedLists)
		view.TurnOff(SidecarMailRuleUnopenedLists)
		view.TurnOff(SidecarMailRuleUnopenedLists)
		sidecarViewSettle()
		rules.checkWrites(t, "off "+SidecarMailRuleUnopenedLists)
		if snapshot := view.GetSnapshot(); snapshot.Rules.Get(0).On || snapshot.Preview != nil {
			t.Fatalf("off it is %+v", snapshot)
		}
	})
}

// Lists that changed turn nothing on: they are read again, and what was taken out
// stays out.
func TestMailRulesReadAChangedPreviewAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		rules := newTestMailRules()
		view := openTestMailRules(ctx, rules)
		view.Preview(SidecarMailRuleUnopenedLists)
		view.Leave("list:letters.example", false)
		sidecarViewSettle()
		view.Leave("list:letters.example", false)
		sidecarViewSettle()
		version := view.GetSnapshot().Preview.Version
		rules.do(func() {
			rules.writeErr = &sidecarMailRefusal{code: sidecarMailCodeRuleChanged}
			rules.lists = rules.lists[:2]
		})
		view.TurnOn(SidecarMailRuleUnopenedLists, version)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.ErrorId != SidecarMailRuleErrorChanged || snapshot.Rules.Get(0).On || snapshot.Preview == nil || snapshot.Preview.Version == version ||
			snapshot.Preview.Rows.Len() != 2 || snapshot.Preview.Rows.Get(0).Leave || !snapshot.Preview.Rows.Get(1).Leave || !snapshot.Preview.CanTurnOn {
			t.Fatalf("it is %+v, %+v", snapshot, snapshot.Preview)
		}
		// a page that is behind
		view.TurnOn(SidecarMailRuleUnopenedLists, version)
		sidecarViewSettle()
		rules.checkWrites(t, `on r1 ["list:letters.example"]`)
		if snapshot := view.GetSnapshot(); snapshot.ErrorId != SidecarMailRuleErrorChanged {
			t.Fatalf("for an old page it is %+v", snapshot)
		}
		view.ClearError()
		view.TurnOn(SidecarMailRuleUnopenedLists, snapshot.Preview.Version)
		sidecarViewSettle()
		rules.checkWrites(t, `on r2 ["list:letters.example"]`)
		if snapshot := view.GetSnapshot(); snapshot.ErrorId != "" || !snapshot.Rules.Get(0).On {
			t.Fatalf("on it is %+v", snapshot)
		}
	})
}

// A device that runs no model shows why, and turns the rule off alone.
func TestMailRulesWithNoModelHere(t *testing.T) {
	for _, notHereId := range []string{SidecarMailRuleNoModel, SidecarMailRuleModelNotReady, SidecarMailRuleModelUnread} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			rules := newTestMailRules()
			rules.rule.notHereId = notHereId
			view := openTestMailRules(ctx, rules)
			rule := view.GetSnapshot().Rules.Get(0)
			if rule.NotHereId != notHereId || rule.CanTurnOn || rule.CanTurnOff || rule.CanGetModel != (notHereId == SidecarMailRuleModelNotReady) {
				t.Fatalf("off it is %+v", rule)
			}
			view.Preview(SidecarMailRuleUnopenedLists)
			sidecarViewSettle()
			if view.GetSnapshot().Preview != nil || len(testMailHeld(rules, &rules.previews)) != 0 {
				t.Fatal("it looks through the mail with no model")
			}
			// turned on at another device
			rules.do(func() { rules.rule.on = true })
			view.Refresh()
			sidecarViewSettle()
			if rule := view.GetSnapshot().Rules.Get(0); !rule.On || rule.NotHereId != notHereId || !rule.CanTurnOff {
				t.Fatalf("on it is %+v", rule)
			}
			view.TurnOff(SidecarMailRuleUnopenedLists)
			sidecarViewSettle()
			rules.checkWrites(t, "off "+SidecarMailRuleUnopenedLists)
		})
	}
}

// The model went away while it read: the rule says why, and no preview stays open.
func TestMailRulesPreviewLosesItsModel(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		rules := newTestMailRules()
		view := openTestMailRules(ctx, rules)
		rules.do(func() {
			rules.previewErr = &sidecarReadError{id: sidecarMailCodeRuleNotHere}
			rules.rule.notHereId = SidecarMailRuleModelNotReady
		})
		view.Preview(SidecarMailRuleUnopenedLists)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Preview != nil || !snapshot.Rules.Get(0).CanGetModel || snapshot.Rules.Get(0).CanTurnOn {
			t.Fatalf("it is %+v, %+v", snapshot, snapshot.Rules.Get(0))
		}
	})
}

// A preview that failed goes on where it was, one that stood too long begins
// again, and one with no list can be turned on for those to come.
func TestMailRulesPreviewGoesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		rules := newTestMailRules()
		view := openTestMailRules(ctx, rules)
		rules.do(func() { rules.waiting = time.Second })
		view.Preview(SidecarMailRuleUnopenedLists)
		time.Sleep(1500 * time.Millisecond)
		rules.do(func() { rules.previewErr = &sidecarReadError{id: sidecarMailCodeBusy} })
		sidecarViewSettle()
		preview := view.GetSnapshot().Preview
		if preview.Read.State != SidecarReadFailed || !preview.Read.CanRetry || preview.CanTurnOn {
			t.Fatalf("failed it is %+v, %+v", preview, preview.Read)
		}
		view.Refresh()
		// hidden and shown, the read that was out is asked again
		time.Sleep(500 * time.Millisecond)
		view.Stop()
		sidecarViewSettle()
		view.Start()
		sidecarViewSettle()
		if preview := view.GetSnapshot().Preview; preview.Rows.Len() != 3 || !preview.CanTurnOn {
			t.Fatalf("it goes on as %+v", preview)
		}
		if previews := testMailHeld(rules, &rules.previews); !slices.Equal(previews, []string{"", "r1", "r1", "r1", "r1"}) {
			t.Fatalf("it asked %q", previews)
		}
		view.CancelPreview()
		sidecarViewSettle()
		if view.GetSnapshot().Preview != nil {
			t.Fatal("a closed preview shows")
		}

		view.Preview(SidecarMailRuleUnopenedLists)
		time.Sleep(1500 * time.Millisecond)
		version := view.GetSnapshot().Preview.Version
		// the mail's process began again
		rules.do(func() { rules.reviews += 1 })
		sidecarViewSettle()
		if preview := view.GetSnapshot().Preview; preview.Version == version || preview.Rows.Len() != 3 {
			t.Fatalf("begun again it is %+v", preview)
		}
		view.CancelPreview()

		rules.do(func() { rules.lists = nil })
		view.Preview(SidecarMailRuleUnopenedLists)
		sidecarViewSettle()
		preview = view.GetSnapshot().Preview
		if preview.Read.State != SidecarReadEmpty || !preview.CanTurnOn || preview.LeaveCount != 0 {
			t.Fatalf("with no list it is %+v, %+v", preview, preview.Read)
		}
		view.TurnOn(SidecarMailRuleUnopenedLists, preview.Version)
		sidecarViewSettle()
		if !view.GetSnapshot().Rules.Get(0).On {
			t.Fatal("it is off")
		}
	})
}

// Another page's preview takes this one's place each time: it says that it failed after a few, and "Try again" reads it.
func TestMailRulesPreviewDoesNotBeginForEver(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		rules := newTestMailRules()
		rules.isReplaced = true
		view := openTestMailRules(ctx, rules)
		view.Preview(SidecarMailRuleUnopenedLists)
		sidecarViewSettle()
		preview := view.GetSnapshot().Preview
		if preview == nil || preview.Read.State != SidecarReadFailed || !preview.Read.CanRetry || preview.CanTurnOn {
			t.Fatalf("replaced again and again it is %+v", preview)
		}
		if previews := testMailHeld(rules, &rules.previews); len(previews) != 2*(1+sidecarMailRulePreviewAgainMaxCount) {
			t.Fatalf("it asked %q", previews)
		}
		rules.do(func() { rules.isReplaced = false })
		view.Refresh()
		sidecarViewSettle()
		if preview := view.GetSnapshot().Preview; preview == nil || preview.Rows.Len() != 3 || !preview.CanTurnOn {
			t.Fatalf("tried again it is %+v", preview)
		}
	})
}

// An answer that was lost, a mail that is away, and one that failed.
func TestMailRulesAfterAFailure(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		rules := newTestMailRules()
		view := openTestMailRules(ctx, rules)
		view.Preview(SidecarMailRuleUnopenedLists)
		sidecarViewSettle()
		for errorId, err := range map[string]error{
			SidecarMailRuleErrorOffline: &sidecarMailRefusal{code: sidecarMailCodeHolderOffline},
			SidecarMailRuleErrorFailed:  &sidecarMailRefusal{code: sidecarMailCodeRefused},
		} {
			rules.do(func() { rules.writeErr = err })
			view.TurnOn(SidecarMailRuleUnopenedLists, view.GetSnapshot().Preview.Version)
			sidecarViewSettle()
			snapshot := view.GetSnapshot()
			if snapshot.ErrorId != errorId || snapshot.Rules.Get(0).On || snapshot.Preview == nil || !snapshot.Preview.CanTurnOn {
				t.Fatalf("%s is %+v", errorId, snapshot)
			}
		}
		rules.do(func() {
			rules.writeErr = &sidecarMailRefusal{code: sidecarMailCodeUnavailable, unknown: true}
			rules.made = true
		})
		view.TurnOn(SidecarMailRuleUnopenedLists, view.GetSnapshot().Preview.Version)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.ErrorId != "" || snapshot.Preview != nil || !snapshot.Rules.Get(0).On {
			t.Fatalf("done, its answer lost, it is %+v", snapshot)
		}
		// what may be old is not acted on
		rules.do(func() {
			rules.writes = nil
			rules.readErr = &sidecarReadError{offline: true}
		})
		view.Refresh()
		sidecarViewSettle()
		view.TurnOff(SidecarMailRuleUnopenedLists)
		sidecarViewSettle()
		if rule := view.GetSnapshot().Rules.Get(0); !rule.On || rule.CanTurnOff {
			t.Fatalf("offline it is %+v", rule)
		}
		rules.checkWrites(t)
	})
}

// With the rule on, mail that comes may be what it did.
func TestMailRulesFollowTheMail(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		rules := newTestMailRules()
		view := openTestMailRules(ctx, rules)
		reads := testMailHeld(rules, &rules.reads)
		rules.tell(false)
		sidecarViewSettle()
		if now := testMailHeld(rules, &rules.reads); now != reads {
			t.Fatalf("off it was read %d times more", now-reads)
		}
		rules.do(func() { rules.rule.on = true })
		view.Refresh()
		sidecarViewSettle()
		rules.do(func() { rules.rule.doneCount, rules.rule.todayCount, rules.rule.lastRunMillis = 1, 1, 5 })
		rules.tell(false)
		sidecarViewSettle()
		if rule := view.GetSnapshot().Rules.Get(0); rule.DoneCount != 1 || rule.TodayCount != 1 || rule.LastRunMillis != 5 {
			t.Fatalf("it is %+v", rule)
		}
	})
}
