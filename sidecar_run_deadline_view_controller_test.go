//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// One agent's card as a test says it, counting what is asked. Safe for concurrent use.
type testRunDeadlineSource struct {
	stateLock sync.Mutex
	calls     []string
	cards     map[string]*SidecarRunCard
	readErr   error
	changeErr error
	readDelay time.Duration
	sendDelay time.Duration
	// what a change does to the card
	onChange func(card *SidecarRunCard)
	watchers map[string]func()
	closed   int
}

func newTestRunDeadlineSource(agentId string, card *SidecarRunCard) *testRunDeadlineSource {
	return &testRunDeadlineSource{cards: map[string]*SidecarRunCard{agentId: card}, watchers: map[string]func(){}}
}

func testRunCard(change func(card *SidecarRunCard)) *SidecarRunCard {
	card := &SidecarRunCard{
		RunId: "run", Revision: 8, WorkRevision: 44, AtMillis: 1000, Phase: SidecarRunFirstPass, DueMillis: 5000, DueFrom: SidecarRunDueProposal,
		CanChangeDue: true, CanExtend: true, CanStop: true, CpuPercent: -1,
		Movable: NewSidecarRunStepList(), Cuts: NewSidecarRunCutList(), Results: NewSidecarRunResultList(), Hosts: NewSidecarRunHostList(),
	}
	for _, id := range []string{"a", "oauth", "z"} {
		card.Movable.Add(&SidecarRunStep{StepId: id, Title: id})
	}
	card.Cuts.addAll(&SidecarRunCut{StepId: "oauth", CanMoveBack: true}, &SidecarRunCut{StepId: "started"})
	if change != nil {
		change(card)
	}
	return card
}

func (self *testRunDeadlineSource) set(change func(source *testRunDeadlineSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testRunDeadlineSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testRunDeadlineSource) read(ctx context.Context, agentId string) (*SidecarRunCard, error) {
	self.stateLock.Lock()
	self.calls = append(self.calls, "read "+agentId)
	delay := self.readDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.cards[agentId], self.readErr
}

func (self *testRunDeadlineSource) change(ctx context.Context, agentId string, change *sidecarRunChange) error {
	what := ""
	switch {
	case 0 < change.extendMinutes:
		what = fmt.Sprintf("extend %d", change.extendMinutes)
	case 0 < change.dueMillis:
		what = fmt.Sprintf("due %d", change.dueMillis)
	case change.noDue:
		what = "no due"
	case change.stop:
		what = "stop"
	case change.review:
		what = "review"
	case change.move != nil:
		what = fmt.Sprintf("move %s before %q back %t at %d", change.move.stepId, change.move.beforeStepId, change.move.back, change.move.workRevision)
	}
	self.stateLock.Lock()
	self.calls = append(self.calls, fmt.Sprintf("%s: %s of %s %d", agentId, what, change.runId, change.revision))
	delay := self.sendDelay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return err
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.changeErr == nil && self.onChange != nil {
		card := *self.cards[agentId]
		self.onChange(&card)
		self.cards[agentId] = &card
	}
	return self.changeErr
}

func (self *testRunDeadlineSource) watch(agentId string, changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "watch "+agentId)
	self.watchers[agentId] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.watchers, agentId)
		self.closed += 1
	})
}

func (self *testRunDeadlineSource) changed(agentId string) {
	self.stateLock.Lock()
	changed := self.watchers[agentId]
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

type testRunDeadlineListener struct {
	changed func()
}

func (self *testRunDeadlineListener) RunDeadlineChanged() {
	self.changed()
}

type testRunDeadlineScreen struct {
	*SidecarRunDeadlineViewController
	t      *testing.T
	source *testRunDeadlineSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarRunDeadlineSnapshot]
}

func openTestRunDeadline(t *testing.T, ownerCtx context.Context, source *testRunDeadlineSource) *testRunDeadlineScreen {
	member := &testSessionsMember{}
	self := &testRunDeadlineScreen{
		SidecarRunDeadlineViewController: newSidecarRunDeadlineViewController(ownerCtx, source, member, defaultSidecarViewSettings()),
		t:                                t,
		source:                           source,
		member:                           member,
	}
	self.app = &sidecarTestApp[SidecarRunDeadlineSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarRunDeadlineSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarRunDeadlineSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testRunDeadlineListener{changed: self.app.changed})
	self.app.read()
	return self
}

func (self *testRunDeadlineScreen) settled() *SidecarRunDeadlineSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	last, _ := self.app.lastSnapshot()
	return last
}

func (self *testRunDeadlineScreen) calls(expected string) *SidecarRunDeadlineSnapshot {
	self.t.Helper()
	snapshot := self.settled()
	if calls := self.source.take(); calls != expected {
		self.t.Fatalf("the source was asked %q, not %q", calls, expected)
	}
	return snapshot
}

func TestSidecarRunDeadlineFollowsTheAgentShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRunDeadlineSource("one", testRunCard(nil))
		source.cards["two"] = testRunCard(func(card *SidecarRunCard) { card.RunId = "other" })
		screen := openTestRunDeadline(t, ownerCtx, source)
		screen.Start()
		if snapshot := screen.calls(""); snapshot.Read.State != SidecarReadEmpty || snapshot.Card != nil {
			t.Fatalf("with no agent it shows %+v", *snapshot.Read)
		}
		// followed before it is read
		screen.SetAgent("one")
		if snapshot := screen.calls("watch one, read one"); snapshot.Card == nil || snapshot.Card.RunId != "run" || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("the first agent's card is %+v", snapshot.Card)
		}
		source.changed("one")
		screen.calls("read one")

		// the last agent's answer is not shown for the next
		source.set(func(source *testRunDeadlineSource) { source.readDelay = time.Second })
		source.changed("one")
		time.Sleep(time.Second / 2)
		screen.SetAgent("two")
		sidecarViewSettle()
		if snapshot := screen.app.read(); snapshot.Card == nil || snapshot.Card.RunId != "other" || snapshot.AgentId != "two" {
			t.Fatalf("the second agent's card is %+v", snapshot.Card)
		}
		screen.calls("read one, watch two, read two")
		source.changed("one")
		screen.calls("")

		// hidden it follows nothing, and shown again it reads
		screen.Stop()
		screen.settled()
		source.changed("two")
		if snapshot := screen.calls(""); snapshot.Card == nil || source.closed != 2 {
			t.Fatal("a hidden screen forgot its card, or still follows")
		}
		screen.Start()
		screen.calls("watch two, read two")
		screen.SetAgent("")
		if snapshot := screen.calls(""); snapshot.Card != nil || snapshot.Read.State != SidecarReadEmpty {
			t.Fatal("no agent has a card")
		}
	})
}

// A run that changes all the time still shows its card, with one read at a time.
func TestSidecarRunDeadlineManyChangesAreFewReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRunDeadlineSource("one", testRunCard(nil))
		source.readDelay = time.Second
		screen := openTestRunDeadline(t, ownerCtx, source)
		screen.SetAgent("one")
		screen.Start()
		for range 1000 {
			source.changed("one")
			time.Sleep(10 * time.Millisecond)
		}
		if snapshot := screen.app.read(); snapshot.Card == nil {
			t.Error("a busy run shows no card")
		}
		screen.settled()
		if reads := strings.Count(source.take(), "read"); reads < 5 || 12 < reads {
			t.Errorf("1000 changes in 10 seconds are %d reads of a second each", reads)
		}
		if calls := screen.app.calls(); 4 < calls {
			t.Errorf("the same card told the app %d times", calls)
		}
	})
}

func TestSidecarRunDeadlineChangesNameWhatThePersonSaw(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRunDeadlineSource("one", testRunCard(nil))
		screen := openTestRunDeadline(t, ownerCtx, source)
		screen.SetAgent("one")
		screen.Start()
		screen.calls("watch one, read one")
		for _, c := range []struct {
			act    func()
			sent   string
			failed string
		}{
			{func() { screen.Extend("run", 8, 15) }, "extend 15", ""},
			{func() { screen.SetDue("run", 8, 7000) }, "due 7000", ""},
			{func() { screen.RemoveDue("run", 8) }, "no due", ""},
			{func() { screen.StopRun("run", 8) }, "stop", ""},
			{func() { screen.MoveStep("run", 8, "a", "z") }, `move a before "z" back false at 44`, ""},
			{func() { screen.MoveStep("run", 8, "a", "") }, `move a before "" back false at 44`, ""},
			{func() { screen.MoveStep("run", 8, "z", "a") }, `move z before "a" back false at 44`, ""},
			{func() { screen.MoveBack("run", 8, "oauth") }, `move oauth before "" back true at 44`, ""},
			// what is not shown, or not allowed, is not sent
			{func() { screen.Extend("run", 7, 15) }, "", SidecarRunActChanged},
			{func() { screen.Extend("other", 8, 15) }, "", SidecarRunActChanged},
			{func() { screen.Extend("run", 8, 0) }, "", SidecarRunActChanged},
			{func() { screen.SetDue("run", 8, 1000) }, "", SidecarRunActTimeInvalid},
			{func() { screen.SetDue("run", 8, 5000) }, "", SidecarRunActTimeInvalid},
			{func() { screen.Review("run", 8) }, "", SidecarRunActChanged},
			{func() { screen.MoveStep("run", 8, "a", "oauth") }, "", SidecarRunActChanged},
			{func() { screen.MoveStep("run", 8, "z", "") }, "", SidecarRunActChanged},
			{func() { screen.MoveStep("run", 8, "a", "a") }, "", SidecarRunActChanged},
			{func() { screen.MoveStep("run", 8, "a", "main") }, "", SidecarRunActChanged},
			{func() { screen.MoveStep("run", 8, "running", "a") }, "", SidecarRunActChanged},
			{func() { screen.MoveBack("run", 8, "started") }, "", SidecarRunActChanged},
			{func() { screen.MoveBack("run", 8, "a") }, "", SidecarRunActChanged},
		} {
			c.act()
			expected := ""
			if c.sent != "" {
				expected = "one: " + c.sent + " of run 8, read one"
			}
			snapshot := screen.calls(expected)
			if snapshot.FailedReason != c.failed || (snapshot.FailedAct == "") != (c.failed == "") || snapshot.Act != "" {
				t.Errorf("%q: %q was not done, for %q", c.sent, snapshot.FailedAct, snapshot.FailedReason)
			}
		}
	})
}

// A second tap, an event and the answer's own time cannot send a change again or show the old card as changed.
func TestSidecarRunDeadlineSendsOneChangeAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRunDeadlineSource("one", testRunCard(nil))
		source.onChange = func(card *SidecarRunCard) {
			card.Revision += 1
			card.DueMillis += 900_000
		}
		screen := openTestRunDeadline(t, ownerCtx, source)
		screen.SetAgent("one")
		screen.Start()
		screen.calls("watch one, read one")
		source.set(func(source *testRunDeadlineSource) { source.sendDelay, source.readDelay = time.Second, time.Second })
		screen.Extend("run", 8, 15)
		screen.Extend("run", 8, 15)
		time.Sleep(time.Second / 2)
		screen.StopRun("run", 8)
		source.changed("one")
		if snapshot := screen.app.read(); snapshot.Act != SidecarRunActExtend || snapshot.Card.Revision != 8 {
			t.Fatalf("while it is sent it shows %q", snapshot.Act)
		}
		time.Sleep(time.Second)
		// answered, and the card not read yet
		if snapshot := screen.app.read(); snapshot.Act != SidecarRunActExtend || snapshot.Card.Revision != 8 {
			t.Fatalf("before the new card it shows %q", snapshot.Act)
		}
		if snapshot := screen.calls("one: extend 15 of run 8, read one"); snapshot.Act != "" || snapshot.Card.Revision != 9 {
			t.Fatalf("after it, it shows %q and revision %d", snapshot.Act, snapshot.Card.Revision)
		}
	})
}

func TestSidecarRunDeadlineFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRunDeadlineSource("one", testRunCard(nil))
		screen := openTestRunDeadline(t, ownerCtx, source)
		screen.SetAgent("one")
		screen.Start()
		screen.calls("watch one, read one")
		for err, reason := range map[error]string{
			errors.New("no"):                 SidecarRunActFailed,
			errSidecarRunChanged:             SidecarRunActChanged,
			&sidecarReadError{offline: true}: SidecarRunActOffline,
		} {
			source.set(func(source *testRunDeadlineSource) { source.changeErr = err })
			screen.StopRun("run", 8)
			if snapshot := screen.calls("one: stop of run 8, read one"); snapshot.FailedAct != SidecarRunActStop || snapshot.FailedReason != reason || snapshot.Card == nil {
				t.Errorf("%v shows %q for %q", err, snapshot.FailedAct, snapshot.FailedReason)
			}
		}
		source.set(func(source *testRunDeadlineSource) { source.changeErr = nil })

		// a card that cannot be read again stays, and says so
		source.set(func(source *testRunDeadlineSource) { source.readErr = errors.New("no") })
		screen.StopRun("run", 8)
		if snapshot := screen.calls("one: stop of run 8, read one"); snapshot.Card == nil || snapshot.Read.Stale != SidecarStaleRefreshFailed || snapshot.Act != "" || snapshot.FailedAct != "" {
			t.Errorf("after a failed read it shows %+v and %q", *snapshot.Read, snapshot.Act)
		}
		// and one that may not be read goes
		source.set(func(source *testRunDeadlineSource) { source.readErr = &sidecarReadError{state: SidecarReadUnavailable} })
		screen.Retry()
		if snapshot := screen.calls("read one"); snapshot.Card != nil || snapshot.Read.State != SidecarReadUnavailable {
			t.Errorf("an unavailable card shows %+v", *snapshot.Read)
		}
		source.set(func(source *testRunDeadlineSource) { source.readErr, source.cards["one"] = nil, nil })
		screen.Retry()
		if snapshot := screen.calls("read one"); snapshot.Card != nil || snapshot.Read.State != SidecarReadEmpty {
			t.Errorf("an agent with no card shows %+v", *snapshot.Read)
		}
	})
}

// A change goes on when its screen is hidden or shows another agent, and changes nothing that agent shows.
func TestSidecarRunDeadlineChangeOutlivesItsScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestRunDeadlineSource("one", testRunCard(nil))
		source.cards["two"] = testRunCard(nil)
		source.sendDelay = time.Second
		source.changeErr = errors.New("no")
		screen := openTestRunDeadline(t, ownerCtx, source)
		screen.SetAgent("one")
		screen.Start()
		screen.calls("watch one, read one")
		screen.StopRun("run", 8)
		synctest.Wait()
		screen.SetAgent("two")
		if snapshot := screen.calls("one: stop of run 8, watch two, read two"); snapshot.FailedAct != "" || snapshot.Act != "" {
			t.Fatalf("another agent's screen says %q failed", snapshot.FailedAct)
		}
		screen.StopRun("run", 8)
		screen.Stop()
		if snapshot := screen.calls("two: stop of run 8"); snapshot.Act != "" || snapshot.FailedAct != SidecarRunActStop {
			t.Fatalf("hidden it says %q and %q", snapshot.Act, snapshot.FailedAct)
		}
		screen.member.leave()
		if snapshot := screen.app.read(); snapshot.Card != nil || snapshot.Read.State != SidecarReadNotAllowed || snapshot.AgentId != "" {
			t.Fatalf("after a sign-out it shows %+v", *snapshot)
		}
	})
}
