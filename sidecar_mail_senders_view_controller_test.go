//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_senders_view_controller_test.go -- the Block Wizard, one sender and
// Blocked senders against a mailbox of the test's own: that nobody is blocked but
// whom the summary showed, that Finish is made once, and what shows after an
// answer that was lost.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// A mailbox with senders to decide on.
type testMailSenders struct {
	*testMailbox
	open *sidecarDeskBlockBatch
	// the sender of a message
	sender *sidecarDeskBlockCard
	// newest first
	history []*sidecarDeskBlockEntry
	reviews int

	// what the next writes answer; they are made all the same where made is true
	writeErr error
	made     bool
	// changes the sender between the preview and the block
	moved   func(card *sidecarDeskBlockCard)
	readErr error
	reads   int
	writes  []string
	waiting time.Duration
}

func testMailCard(key string, kind string, unsubscribe string) *sidecarDeskBlockCard {
	return &sidecarDeskBlockCard{
		key: key, name: strings.ToUpper(key), kind: kind, messageCount: 9, openedCount: 1, subjects: []string{"One", "Two"},
		reasonIds: []string{"unopened"}, unsubscribe: unsubscribe,
	}
}

func newTestMailSenders() *testMailSenders {
	return &testMailSenders{
		testMailbox: newTestMailbox(0),
		open: &sidecarDeskBlockBatch{
			review: "r0",
			cards: []*sidecarDeskBlockCard{
				testMailCard("shop", "list", "post"), testMailCard("junk", "spam", ""), testMailCard("aunt", "person", ""),
			},
			leftCount: 4,
		},
		sender: testMailCard("shop", "list", "mailto"),
	}
}

func (self *testMailSenders) write(ctx context.Context, what string, change func()) error {
	var delay time.Duration
	self.do(func() {
		self.writes = append(self.writes, what)
		delay = self.waiting
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.writeErr == nil || self.made {
		change()
	}
	return self.writeErr
}

// The next review of what is open.
func (self *testMailSenders) reviewWithLock() {
	self.reviews += 1
	self.open.review = fmt.Sprintf("r%d", self.reviews)
}

func (self *testMailSenders) readBlockBatch(ctx context.Context, spam bool) (*sidecarDeskBlockBatch, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.reads += 1
	if self.readErr != nil {
		return nil, self.readErr
	}
	if self.open == nil {
		return &sidecarDeskBlockBatch{}, nil
	}
	batch := *self.open
	return &batch, nil
}

func (self *testMailSenders) previewBlockSender(ctx context.Context, messageId string) (*sidecarDeskBlockBatch, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.open != nil {
		return nil, &sidecarReadError{id: "MAIL_INVALID"}
	}
	return &sidecarDeskBlockBatch{cards: []*sidecarDeskBlockCard{self.sender}}, nil
}

func (self *testMailSenders) beginBlockSender(ctx context.Context, messageId string) (*sidecarDeskBlockBatch, error) {
	var batch sidecarDeskBlockBatch
	err := self.write(ctx, "begin "+messageId, func() {
		card := *self.sender
		if self.moved != nil {
			self.moved(&card)
		}
		self.open = &sidecarDeskBlockBatch{cards: []*sidecarDeskBlockCard{&card}}
		self.reviewWithLock()
		batch = *self.open
	})
	return &batch, err
}

func (self *testMailSenders) decideBlock(ctx context.Context, key string, choice string) error {
	return self.write(ctx, "decide "+key+" "+choice, func() {
		if self.open == nil {
			// a decision of the history, changed
			for _, entry := range self.history {
				if entry.card.key == key {
					self.open = &sidecarDeskBlockBatch{cards: []*sidecarDeskBlockCard{entry.card.with(choice)}}
				}
			}
		} else {
			open := *self.open
			open.cards = slices.Clone(open.cards)
			for i, card := range open.cards {
				if card.key == key {
					open.cards[i] = card.with(choice)
				}
			}
			self.open = &open
		}
		self.reviewWithLock()
	})
}

func (self *testMailSenders) finishBlock(ctx context.Context, review string) (*sidecarDeskBlockBatch, error) {
	var done sidecarDeskBlockBatch
	same := true
	err := self.write(ctx, "finish "+review, func() {
		if self.open == nil || self.open.review != review {
			same = false
			return
		}
		for _, card := range self.open.cards {
			state := map[string]string{"keep": "kept", "block": "blocked", "unsubscribe_block": "pending"}[card.choice]
			if state != "" {
				self.history = append([]*sidecarDeskBlockEntry{{card: card, state: state, timeMillis: 1}}, self.history...)
			}
		}
		done = *self.open
		done.done = true
		self.open = nil
	})
	if !same {
		return nil, &sidecarMailRefusal{code: "MAIL_INVALID"}
	}
	return &done, err
}

func (self *testMailSenders) unblock(ctx context.Context, key string) error {
	return self.write(ctx, "unblock "+key, func() {
		self.history = slices.Clone(self.history)
		for i, entry := range self.history {
			if entry.card.key == key {
				unblocked := *entry
				unblocked.state = SidecarMailBlockedUnblocked
				self.history[i] = &unblocked
			}
		}
	})
}

func (self *testMailSenders) keepRuleList(ctx context.Context, key string, keep bool) error {
	return self.write(ctx, fmt.Sprintf("keep %s %t", key, keep), func() {
		self.history = slices.Clone(self.history)
		for i, entry := range self.history {
			if entry.card.key == key {
				kept := *entry
				kept.kept = keep
				self.history[i] = &kept
			}
		}
	})
}

func (self *testMailSenders) readBlockHistory(ctx context.Context) (*sidecarDeskBlockHistory, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.reads += 1
	if self.readErr != nil {
		return nil, self.readErr
	}
	history := &sidecarDeskBlockHistory{entries: self.history}
	for _, entry := range self.history {
		if entry.filter() == SidecarMailBlockedFilterBlocked {
			history.blockedCount += 1
		}
	}
	return history, nil
}

func (self *testMailSenders) checkWrites(t *testing.T, writes ...string) {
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

func openTestMailCleanup(ctx context.Context, senders *testMailSenders, show func(cleanup *SidecarMailCleanupViewController)) *SidecarMailCleanupViewController {
	cleanup := newSidecarMailCleanupViewController(ctx, senders, senders, defaultSidecarMailCleanupSettings())
	show(cleanup)
	cleanup.Start()
	sidecarViewSettle()
	return cleanup
}

func testMailWizard(cleanup *SidecarMailCleanupViewController) {
	cleanup.ShowCleanup(false)
}

func testMailChoices(snapshot *SidecarMailCleanupSnapshot) string {
	choices := []string{}
	for i := range snapshot.Cards.Len() {
		card := snapshot.Cards.Get(i)
		choices = append(choices, card.Key+"="+card.Choice)
	}
	return fmt.Sprintf("%s %d %s", snapshot.Page, snapshot.Index, strings.Join(choices, " "))
}

func TestMailCleanupBlocksWhatItsSummaryShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		cleanup := openTestMailCleanup(ctx, senders, testMailWizard)
		snapshot := cleanup.GetSnapshot()
		if choices := testMailChoices(snapshot); choices != "card 0 shop= junk= aunt=" || snapshot.CanBack || snapshot.LeftCount != 4 || snapshot.CanFinish {
			t.Fatalf("it opens as %q, %+v", choices, snapshot)
		}
		if list, spam := snapshot.Cards.Get(0), snapshot.Cards.Get(1); list.Primary != SidecarMailCleanupUnsubscribe || spam.Primary != SidecarMailCleanupBlock {
			t.Fatalf("the main buttons are %q and %q", list.Primary, spam.Primary)
		}

		// the next card at once, the choice behind it
		senders.do(func() { senders.waiting = time.Second })
		cleanup.Choose("shop", SidecarMailCleanupUnsubscribe)
		// not the card that shows, and not what is offered
		cleanup.Choose("shop", SidecarMailCleanupKeep)
		cleanup.Choose("junk", SidecarMailCleanupUnsubscribe)
		time.Sleep(time.Millisecond)
		if snapshot := cleanup.GetSnapshot(); testMailChoices(snapshot) != "card 1 shop=unsubscribe_block junk= aunt=" || !snapshot.Saving {
			t.Fatalf("after one choice it is %q, saving %t", testMailChoices(snapshot), snapshot.Saving)
		}
		cleanup.Choose("junk", SidecarMailCleanupBlock)
		cleanup.Choose("aunt", SidecarMailCleanupKeep)
		time.Sleep(time.Millisecond)
		snapshot = cleanup.GetSnapshot()
		if testMailChoices(snapshot) != "summary 3 shop=unsubscribe_block junk=block aunt=keep" || snapshot.CanFinish || snapshot.Review != "" {
			t.Fatalf("before they are saved it is %q, %+v", testMailChoices(snapshot), snapshot)
		}
		if snapshot.BlockedCount != 2 || snapshot.UnsubscribingCount != 1 || snapshot.KeptCount != 1 || snapshot.LaterCount != 0 {
			t.Fatalf("the counts are %+v", snapshot)
		}
		time.Sleep(5 * time.Second)
		snapshot = cleanup.GetSnapshot()
		if !snapshot.CanFinish || snapshot.Review != "r3" || snapshot.Saving || snapshot.Changed {
			t.Fatalf("once they are saved it is %+v", snapshot)
		}

		// a choice of the summary, changed
		cleanup.EditCard("aunt")
		cleanup.Choose("aunt", SidecarMailCleanupLater)
		// the review that showed before it
		cleanup.Finish("r3")
		time.Sleep(3 * time.Second)
		senders.checkWrites(t, "decide shop unsubscribe_block", "decide junk block", "decide aunt keep", "decide aunt later")
		snapshot = cleanup.GetSnapshot()
		if testMailChoices(snapshot) != "summary 3 shop=unsubscribe_block junk=block aunt=later" || snapshot.Review != "r4" {
			t.Fatalf("it is %q, %+v", testMailChoices(snapshot), snapshot)
		}

		cleanup.Finish(snapshot.Review)
		cleanup.Finish(snapshot.Review)
		time.Sleep(time.Millisecond)
		if snapshot := cleanup.GetSnapshot(); snapshot.Task.State != SidecarMailTaskRunning || snapshot.CanFinish || snapshot.CanBack {
			t.Fatalf("while it runs it is %+v", snapshot)
		}
		time.Sleep(3 * time.Second)
		senders.checkWrites(t, "finish r4")
		if snapshot := cleanup.GetSnapshot(); snapshot.Page != SidecarMailCleanupPageDone || snapshot.BlockedCount != 2 || snapshot.LeftCount != 4 {
			t.Fatalf("it ended as %+v", snapshot)
		}
		cleanup.More()
		time.Sleep(time.Second)
		if snapshot := cleanup.GetSnapshot(); snapshot.Read.State != SidecarReadEmpty || snapshot.Page != SidecarMailCleanupPageNone {
			t.Fatalf("with nobody left it is %+v, %+v", snapshot, snapshot.Read)
		}
	})
}

func TestMailCleanupGoesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		senders.open.resumed = true
		senders.open.cards[0] = senders.open.cards[0].with(SidecarMailCleanupKeep)
		cleanup := openTestMailCleanup(ctx, senders, testMailWizard)
		snapshot := cleanup.GetSnapshot()
		if testMailChoices(snapshot) != "card 1 shop=keep junk= aunt=" || !snapshot.Resumed || !snapshot.CanBack {
			t.Fatalf("it goes on as %q, %+v", testMailChoices(snapshot), snapshot)
		}
		cleanup.Back()
		sidecarViewSettle()
		if snapshot := cleanup.GetSnapshot(); snapshot.Index != 0 || snapshot.CanBack {
			t.Fatalf("back is %+v", snapshot)
		}
		// chosen on another device while this one was hidden
		cleanup.Stop()
		senders.do(func() {
			open := *senders.open
			open.review = "other"
			open.cards = []*sidecarDeskBlockCard{open.cards[0], open.cards[1].with(SidecarMailCleanupBlock), open.cards[2]}
			senders.open = &open
		})
		cleanup.Start()
		sidecarViewSettle()
		if snapshot := cleanup.GetSnapshot(); testMailChoices(snapshot) != "card 2 shop=keep junk=block aunt=" || !snapshot.Changed {
			t.Fatalf("what another device chose is %q, changed %t", testMailChoices(snapshot), snapshot.Changed)
		}
		senders.checkWrites(t)
	})
}

func TestMailCleanupChoiceNotSaved(t *testing.T) {
	for _, made := range []bool{false, true} {
		t.Run(fmt.Sprintf("made=%t", made), func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				senders := newTestMailSenders()
				cleanup := openTestMailCleanup(ctx, senders, testMailWizard)
				senders.do(func() {
					senders.writeErr = &sidecarMailRefusal{code: "MAIL_OFFLINE", unknown: made}
					senders.made = made
				})
				cleanup.Choose("shop", SidecarMailCleanupKeep)
				sidecarViewSettle()
				snapshot := cleanup.GetSnapshot()
				if made {
					// its answer was lost, and the mailbox has it
					if testMailChoices(snapshot) != "card 1 shop=keep junk= aunt=" || snapshot.FailedKey != "" || snapshot.Changed {
						t.Fatalf("it is %q, %+v", testMailChoices(snapshot), snapshot)
					}
					return
				}
				if testMailChoices(snapshot) != "card 0 shop= junk= aunt=" || snapshot.FailedKey != "shop" || snapshot.FailedErrorId != "MAIL_OFFLINE" || snapshot.Changed {
					t.Fatalf("it is %q, %+v", testMailChoices(snapshot), snapshot)
				}
				senders.do(func() { senders.writeErr = nil })
				cleanup.Choose("shop", SidecarMailCleanupKeep)
				sidecarViewSettle()
				if snapshot := cleanup.GetSnapshot(); snapshot.Index != 1 || snapshot.FailedKey != "" {
					t.Fatalf("chosen again it is %+v", snapshot)
				}
			})
		})
	}
}

func TestMailCleanupFinishWithNoAnswer(t *testing.T) {
	for _, made := range []bool{false, true} {
		t.Run(fmt.Sprintf("made=%t", made), func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				senders := newTestMailSenders()
				for i, choice := range []string{SidecarMailCleanupUnsubscribe, SidecarMailCleanupBlock, SidecarMailCleanupKeep} {
					senders.open.cards[i] = senders.open.cards[i].with(choice)
				}
				cleanup := openTestMailCleanup(ctx, senders, testMailWizard)
				senders.do(func() {
					senders.writeErr = &sidecarMailRefusal{unknown: true}
					senders.made = made
				})
				cleanup.Finish("r0")
				sidecarViewSettle()
				senders.checkWrites(t, "finish r0")
				snapshot := cleanup.GetSnapshot()
				if made {
					if snapshot.Page != SidecarMailCleanupPageDone || snapshot.Task.State != SidecarMailTaskDone {
						t.Fatalf("one that was done is %+v, %+v", snapshot, snapshot.Task)
					}
					return
				}
				if snapshot.Page != SidecarMailCleanupPageSummary || snapshot.Task.State != SidecarMailTaskUnknown || !snapshot.CanFinish {
					t.Fatalf("one that was not is %+v, %+v", snapshot, snapshot.Task)
				}
			})
		})
	}
}

func TestMailCleanupRefusesWhatItCannotShow(t *testing.T) {
	card := func() *sidecarDeskBlockCard { return testMailCard("shop", "list", "post") }
	many := []*sidecarDeskBlockCard{}
	for i := range 13 {
		many = append(many, testMailCard(fmt.Sprint(i), "spam", ""))
	}
	none := card()
	none.key = ""
	opened := card()
	opened.openedCount = 10
	for name, cards := range map[string][]*sidecarDeskBlockCard{
		"too many":              many,
		"twice":                 {card(), card()},
		"no key":                {none},
		"more opened than came": {opened},
		"another choice":        {card().with("burn")},
		"nobody to ask":         {testMailCard("junk", "spam", "").with(SidecarMailCleanupUnsubscribe)},
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				senders := newTestMailSenders()
				senders.open.cards = cards
				cleanup := openTestMailCleanup(ctx, senders, testMailWizard)
				if snapshot := cleanup.GetSnapshot(); snapshot.Read.State != SidecarReadFailed || snapshot.Cards.Len() != 0 {
					t.Fatalf("it is %+v with %d cards", snapshot.Read, snapshot.Cards.Len())
				}
			})
		})
	}
}

func TestMailSenderIsBlockedAsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		senders.open = nil
		cleanup := openTestMailCleanup(ctx, senders, func(cleanup *SidecarMailCleanupViewController) { cleanup.ShowSender("m1") })
		snapshot := cleanup.GetSnapshot()
		if snapshot.Page != SidecarMailCleanupPageSender || snapshot.Cards.Get(0).Primary != SidecarMailCleanupUnsubscribe {
			t.Fatalf("it is %+v", snapshot)
		}
		// looking begins nothing
		senders.checkWrites(t)
		cleanup.BlockSender("junk")
		cleanup.BlockSender("shop")
		cleanup.BlockSender("shop")
		sidecarViewSettle()
		senders.checkWrites(t, "begin m1", "decide shop unsubscribe_block", "finish r2")
		if snapshot := cleanup.GetSnapshot(); snapshot.Page != SidecarMailCleanupPageDone || snapshot.UnsubscribingCount != 1 {
			t.Fatalf("it ended as %+v", snapshot)
		}
	})
}

func TestMailSenderChangedBlocksNobody(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		senders.open = nil
		senders.moved = func(card *sidecarDeskBlockCard) { card.name = "Another" }
		cleanup := openTestMailCleanup(ctx, senders, func(cleanup *SidecarMailCleanupViewController) { cleanup.ShowSender("m1") })
		cleanup.BlockSender("shop")
		sidecarViewSettle()
		senders.checkWrites(t, "begin m1")
		snapshot := cleanup.GetSnapshot()
		if snapshot.Task.State != SidecarMailTaskRefused || snapshot.Task.ErrorId != SidecarMailErrorCleanupChanged || snapshot.Page != SidecarMailCleanupPageSender {
			t.Fatalf("it is %+v, %+v", snapshot, snapshot.Task)
		}
		// the cleanup it began waits, and says so
		if snapshot.Read.ErrorId != "MAIL_INVALID" {
			t.Fatalf("the read is %+v", snapshot.Read)
		}
		cleanup.BlockSender("shop")
		sidecarViewSettle()
		senders.checkWrites(t)
	})
}

func TestMailDecisionIsChangedInItsSummary(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		senders.open = nil
		senders.history = []*sidecarDeskBlockEntry{{card: testMailCard("junk", "spam", "").with(SidecarMailCleanupBlock), state: "blocked"}}
		cleanup := openTestMailCleanup(ctx, senders, func(cleanup *SidecarMailCleanupViewController) {
			cleanup.ShowChange("junk", SidecarMailCleanupKeep)
			cleanup.ShowChange("junk", SidecarMailCleanupKeep)
		})
		snapshot := cleanup.GetSnapshot()
		if testMailChoices(snapshot) != "summary 1 junk=keep" || !snapshot.CanFinish || !snapshot.OneChange {
			t.Fatalf("it is %q, %+v", testMailChoices(snapshot), snapshot)
		}
		senders.checkWrites(t, "decide junk keep")
		cleanup.Finish(snapshot.Review)
		sidecarViewSettle()
		senders.checkWrites(t, "finish r1")
		if snapshot := cleanup.GetSnapshot(); snapshot.Page != SidecarMailCleanupPageDone || snapshot.KeptCount != 1 {
			t.Fatalf("it ended as %+v", snapshot)
		}
	})
}

// The cleanup that is open is of others, so there is no summary to finish.
func TestMailDecisionIsNotChangedInAnotherCleanup(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		cleanup := openTestMailCleanup(ctx, senders, func(cleanup *SidecarMailCleanupViewController) {
			cleanup.ShowChange("gone", SidecarMailCleanupKeep)
		})
		snapshot := cleanup.GetSnapshot()
		if snapshot.Read.State != SidecarReadFailed || snapshot.Read.ErrorId != SidecarMailErrorCleanupChanged || snapshot.CanFinish {
			t.Fatalf("it is %+v, %+v", snapshot, snapshot.Read)
		}
	})
}

func openTestMailBlocked(ctx context.Context, senders *testMailSenders) *SidecarMailBlockedViewController {
	desk := newSidecarMailDesk(ctx, senders, defaultSidecarMailDeskSettings())
	blocked := newSidecarMailBlockedViewController(ctx, senders, desk, defaultSidecarMailBlockedSettings())
	blocked.Start()
	sidecarViewSettle()
	return blocked
}

// count decisions, newest first: every third is kept, and every fifth of the
// others is unblocked.
func testMailHistory(count int) []*sidecarDeskBlockEntry {
	entries := []*sidecarDeskBlockEntry{}
	for i := range count {
		entry := &sidecarDeskBlockEntry{card: testMailCard(fmt.Sprintf("sender%d", i), "list", "post"), state: "blocked", timeMillis: int64(count - i)}
		switch {
		case i%3 == 1:
			entry.state = "kept"
		case i%5 == 3:
			entry.state = "unblocked"
		}
		entries = append(entries, entry)
	}
	return entries
}

func TestMailBlockedIsUnblockedOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		senders.history = testMailHistory(5)
		senders.history[0].state = "melted"
		blocked := openTestMailBlocked(ctx, senders)
		snapshot := blocked.GetSnapshot()
		if snapshot.Rows.Len() != 5 || snapshot.BlockedCount != 2 || snapshot.KeptCount != 2 || snapshot.UnblockedCount != 1 || snapshot.Grouped || snapshot.CanSearch || !snapshot.CanChange {
			t.Fatalf("it is %+v", snapshot)
		}
		// a state of a later version is not known, and its mail is refused
		if row := snapshot.Rows.Get(0); row.State != "" || !row.CanUnblock || row.ChangeTo != SidecarMailCleanupKeep {
			t.Fatalf("the first is %+v", row)
		}
		if row := snapshot.Rows.Get(1); row.State != SidecarMailBlockedKept || row.CanUnblock || row.ChangeTo != SidecarMailCleanupBlock {
			t.Fatalf("one that is kept is %+v", row)
		}
		if row := snapshot.Rows.Get(3); row.CanUnblock || row.ChangeTo != "" {
			t.Fatalf("one that is unblocked is %+v", row)
		}

		senders.do(func() { senders.waiting = time.Second })
		blocked.Unblock("sender1")
		blocked.Unblock("sender2")
		blocked.Unblock("sender2")
		time.Sleep(time.Millisecond)
		if row := blocked.GetSnapshot().Rows.Get(2); row.Task == nil || row.Task.State != SidecarMailTaskRunning || row.CanUnblock {
			t.Fatalf("while it runs it is %+v", row)
		}
		time.Sleep(3 * time.Second)
		senders.checkWrites(t, "unblock sender2")
		if row := blocked.GetSnapshot().Rows.Get(2); row.State != SidecarMailBlockedUnblocked || row.Task != nil {
			t.Fatalf("it is %+v", row)
		}

		// what may be old is not acted on
		senders.do(func() { senders.readErr = &sidecarReadError{offline: true} })
		blocked.Refresh()
		sidecarViewSettle()
		blocked.Unblock("sender0")
		sidecarViewSettle()
		senders.checkWrites(t)
		if snapshot := blocked.GetSnapshot(); snapshot.CanChange || snapshot.Rows.Len() != 5 || snapshot.Read.Stale != SidecarStaleOffline {
			t.Fatalf("offline it is %+v, %+v", snapshot, snapshot.Read)
		}
	})
}

func TestMailBlockedBySize(t *testing.T) {
	for _, size := range []struct {
		count     int
		rowCount  int
		grouped   bool
		canSearch bool
	}{{0, 0, false, false}, {12, 12, false, false}, {13, 13, true, false}, {100, 100, true, false}, {101, 100, true, true}, {5000, 100, true, true}} {
		t.Run(fmt.Sprint(size.count), func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				senders := newTestMailSenders()
				senders.history = testMailHistory(size.count)
				blocked := openTestMailBlocked(ctx, senders)
				snapshot := blocked.GetSnapshot()
				if snapshot.Rows.Len() != size.rowCount || snapshot.Grouped != size.grouped || snapshot.CanSearch != size.canSearch {
					t.Fatalf("%d rows, grouped %t, search %t", snapshot.Rows.Len(), snapshot.Grouped, snapshot.CanSearch)
				}
				if snapshot.BlockedCount+snapshot.KeptCount+snapshot.UnblockedCount != size.count {
					t.Fatalf("the counts are %+v", snapshot)
				}
				if !size.canSearch {
					return
				}
				version := snapshot.Version
				blocked.LoadMore()
				sidecarViewSettle()
				if snapshot := blocked.GetSnapshotSince(version); snapshot.List.Reset || size.count <= 200 && snapshot.Rows.Len() != size.count-100 || 200 < size.count && snapshot.Rows.Len() != 100 {
					t.Fatalf("more is %d rows, %+v", snapshot.Rows.Len(), snapshot.List)
				}
				blocked.SetFilter(SidecarMailBlockedFilterKept)
				blocked.Search(" SENDER100 ")
				sidecarViewSettle()
				// of 5,000, sender1000 to sender1009 match too, and four of them are kept
				found := 1
				if 1000 < size.count {
					found = 5
				}
				if snapshot := blocked.GetSnapshot(); snapshot.Rows.Len() != found || snapshot.Rows.Get(0).Key != "sender100" {
					t.Fatalf("the search finds %d", snapshot.Rows.Len())
				}
			})
		})
	}
}

// What the rule did is the history's, and blocks nobody: it is kept from the rule or given back to it, once for each
// press, and there is no Unblock and no change of it.
func TestMailBlockedOfTheRule(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		senders.history = append([]*sidecarDeskBlockEntry{
			{card: testMailCard("letters", "list", "post"), state: SidecarMailBlockedUnsubscribed, timeMillis: 9, subscribeUrl: "https://letters.example/join", ruleId: SidecarMailRuleUnopenedLists},
			{card: testMailCard("offers", "list", "post"), state: SidecarMailBlockedKept, timeMillis: 8, ruleId: SidecarMailRuleUnopenedLists, kept: true},
			{card: testMailCard("news", "list", "post"), state: SidecarMailBlockedPending, timeMillis: 7, subscribeUrl: "http://news.example/join", ruleId: SidecarMailRuleUnopenedLists},
		}, testMailHistory(5)...)
		blocked := openTestMailBlocked(ctx, senders)
		snapshot := blocked.GetSnapshot()
		if snapshot.RuleCount != 3 || snapshot.BlockedCount+snapshot.KeptCount+snapshot.UnblockedCount != 5 || snapshot.Rows.Len() != 8 {
			t.Fatalf("it is %+v", snapshot)
		}
		letters, offers, news := snapshot.Rows.Get(0), snapshot.Rows.Get(1), snapshot.Rows.Get(2)
		if letters.RuleId != SidecarMailRuleUnopenedLists || !letters.CanSubscribe || !letters.CanKeep || letters.Kept || letters.CanUnblock || letters.ChangeTo != "" {
			t.Errorf("a list it left is %+v", letters)
		}
		if !offers.Kept || !offers.CanKeep || offers.State != SidecarMailBlockedKept || offers.ChangeTo != "" {
			t.Errorf("a list the person keeps is %+v", offers)
		}
		if news.CanSubscribe || news.SubscribeUrl != "" || !news.CanKeep {
			t.Errorf("a list that is asked is %+v", news)
		}
		if own := snapshot.Rows.Get(3); own.RuleId != "" || own.CanKeep || own.Kept {
			t.Errorf("a decision of the person's own is %+v", own)
		}

		// not what its row offers
		blocked.Unblock("letters")
		blocked.Keep("offers", true)
		blocked.Keep("sender0", true)
		senders.do(func() { senders.waiting = time.Second })
		blocked.Keep("letters", true)
		blocked.Keep("letters", true)
		blocked.Keep("offers", false)
		time.Sleep(time.Millisecond)
		if row := blocked.GetSnapshot().Rows.Get(0); row.Task == nil || row.Task.State != SidecarMailTaskRunning || row.CanKeep {
			t.Fatalf("while it runs it is %+v", row)
		}
		time.Sleep(5 * time.Second)
		senders.checkWrites(t, "keep letters true", "keep offers false")
		blocked.Show(SidecarMailBlockedFilterRule)
		sidecarViewSettle()
		snapshot = blocked.GetSnapshot()
		if snapshot.Filter != SidecarMailBlockedFilterRule || snapshot.Rows.Len() != 3 || !snapshot.Rows.Get(0).Kept || snapshot.Rows.Get(1).Kept || snapshot.Rows.Get(0).State != SidecarMailBlockedUnsubscribed {
			t.Fatalf("the rule's are %+v", snapshot)
		}
	})
}

func TestMailBlockedFull(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		senders := newTestMailSenders()
		senders.history = testMailHistory(8)
		desk := newSidecarMailDesk(ctx, senders, defaultSidecarMailDeskSettings())
		settings := defaultSidecarMailBlockedSettings()
		settings.BlockedMaxCount = 4
		blocked := newSidecarMailBlockedViewController(ctx, senders, desk, settings)
		blocked.Start()
		sidecarViewSettle()
		snapshot := blocked.GetSnapshot()
		oldest := []string{}
		for i := range snapshot.Oldest.Len() {
			oldest = append(oldest, snapshot.Oldest.Get(i).Key)
		}
		if !snapshot.Full || !slices.Equal(oldest, []string{"sender6", "sender5", "sender2"}) {
			t.Fatalf("full %t, the oldest are %q", snapshot.Full, oldest)
		}
	})
}

func TestMailWebsite(t *testing.T) {
	for url, opens := range map[string]bool{
		"https://lists.example/stop?u=1#now":   true,
		"https://lists.example":                true,
		"https://lists.example:443/stop":       true,
		"":                                     false,
		"http://lists.example/stop":            false,
		"HTTPS://lists.example/stop":           false,
		"https://lists.example:8443/stop":      false,
		"https://lists.example:/stop":          false,
		"https://sam@lists.example/stop":       false,
		"https://lists.example\\@evil.example": false,
		"https:///stop":                        false,
		"https://lists.example/st op":          false,
		"https://lists.example/stop\n":         false,
		"javascript:alert(1)":                  false,
	} {
		if (sidecarMailWebsite(url) == url && url != "") != opens {
			t.Errorf("%q opens as %q", url, sidecarMailWebsite(url))
		}
	}
}
