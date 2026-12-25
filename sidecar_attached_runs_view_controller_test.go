//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// The runs and sessions as a test says them. Safe for concurrent use.
type testAttachedSource struct {
	testModelTiersNeed
	stateLock  sync.Mutex
	calls      []string
	held       []*sidecarAttachedRunRead
	sessions   []*sidecarAttachedOffer
	readErr    error
	writeErr   error
	startRunId string
	delay      time.Duration
	// of the sessions and the disclosures
	readDelay time.Duration
	disclosed int64
	watchers  map[int]func()
	watched   int
}

func newTestAttachedSource(runs ...*sidecarAttachedRunRead) *testAttachedSource {
	return &testAttachedSource{held: runs, startRunId: testAttachedId('9'), disclosed: 2, watchers: map[int]func(){}}
}

func (self *testAttachedSource) set(change func(source *testAttachedSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testAttachedSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testAttachedSource) watch(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.watched += 1
	watcher := self.watched
	self.watchers[watcher] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.watchers, watcher)
	})
}

func (self *testAttachedSource) changed() {
	watchers := []func(){}
	self.set(func(source *testAttachedSource) {
		for _, watcher := range source.watchers {
			watchers = append(watchers, watcher)
		}
	})
	for _, watcher := range watchers {
		watcher()
	}
}

func (self *testAttachedSource) said(call string) (time.Duration, error, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, call)
	return self.delay, self.readErr, self.writeErr
}

func (self *testAttachedSource) runs(ctx context.Context) ([]*sidecarAttachedRunRead, error) {
	_, readErr, _ := self.said("runs")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.held), readErr
}

func (self *testAttachedSource) waits(ctx context.Context) error {
	self.stateLock.Lock()
	delay := self.readDelay
	self.stateLock.Unlock()
	return sidecarViewWait(ctx, delay)
}

func (self *testAttachedSource) offers(ctx context.Context) ([]*sidecarAttachedOffer, error) {
	_, readErr, _ := self.said("offers")
	if err := self.waits(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.sessions), readErr
}

func (self *testAttachedSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	_, readErr, _ := self.said("disclosure " + id)
	if err := self.waits(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &SidecarDisclosureText{Id: id, TextVersion: self.disclosed, Summary: "Read these terms.", Exposed: NewStringList(), Private: NewStringList()}, readErr
}

func (self *testAttachedSource) write(ctx context.Context, call string) error {
	delay, _, writeErr := self.said(call)
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return err
		}
	}
	return writeErr
}

func (self *testAttachedSource) start(ctx context.Context, start *sidecarAttachedStart) (string, error) {
	understood := int64(0)
	if start.understood != nil {
		understood = start.understood.version
	}
	if err := self.write(ctx, fmt.Sprintf("start %s %q %s %d", start.offerId, start.task, start.whenBusy, understood)); err != nil {
		return "", err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.startRunId, nil
}

func (self *testAttachedSource) answer(ctx context.Context, runId string, promptId string, allow bool) error {
	return self.write(ctx, fmt.Sprintf("answer %s %s %t", runId[:2], promptId[:2], allow))
}

func (self *testAttachedSource) steer(ctx context.Context, runId string, text string) error {
	return self.write(ctx, fmt.Sprintf("steer %s %q", runId[:2], text))
}

func (self *testAttachedSource) switchTo(ctx context.Context, runId string, whenBusy string) error {
	return self.write(ctx, fmt.Sprintf("switch %s %s", runId[:2], whenBusy))
}

func (self *testAttachedSource) stop(ctx context.Context, runId string) error {
	return self.write(ctx, "stop "+runId[:2])
}

func testAttachedId(digit byte) string {
	return strings.Repeat(string(digit), 32)
}

func testAttachedRun(digit byte, state string, sentAt time.Time) *sidecarAttachedRunRead {
	return &sidecarAttachedRunRead{
		id: testAttachedId(digit), device: "laptop", session: "editing", project: "site", harness: "Codex", model: "harness/codex/small",
		task: "Read the project " + string(digit), state: state, sentMillis: sentAt.UnixMilli(), acknowledged: true,
	}
}

// A run that waits at a prompt the person can answer here for a minute.
func testAttachedAsking(digit byte, sentAt time.Time, promptDigit byte) *sidecarAttachedRunRead {
	run := testAttachedRun(digit, SidecarAttachedWaiting, sentAt)
	run.prompt = &sidecarAttachedPromptRead{
		id: testAttachedId(promptDigit), text: "Allow once?", device: "laptop", deadlineMillis: time.Now().Add(time.Minute).UnixMilli(),
		personal: true, local: true, relayed: true,
	}
	run.stoppable = true
	run.steer = SidecarAttachedSteerAfterTurn
	return run
}

func testAttachedOffer(id string, device string, effort string) *sidecarAttachedOffer {
	return &sidecarAttachedOffer{
		id: id, deviceId: "id-" + device, device: device, session: "editing", project: "site", binary: "codex", harness: "Codex",
		model: "harness/codex/small", modelName: "small", effort: effort, permission: "ask", path: "app-server",
		whenBusy: SidecarAttachedAuto,
		notice:   &sidecarAttachedNotice{id: "harness:codex", version: 2, text: "Read these terms.", acknowledged: true},
	}
}

type testAttachedScreen struct {
	*SidecarAttachedRunsViewController
	t      *testing.T
	source *testAttachedSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarAttachedRunsSnapshot]
	rows   sidecarTestHolder[SidecarAttachedRun]
}

type testAttachedRunsListener struct {
	changed func()
}

func (self *testAttachedRunsListener) AttachedRunsChanged() {
	self.changed()
}

func openTestAttached(t *testing.T, ownerCtx context.Context, source *testAttachedSource) *testAttachedScreen {
	member := &testSessionsMember{}
	self := &testAttachedScreen{
		SidecarAttachedRunsViewController: newSidecarAttachedRunsViewController(ownerCtx, source, member, defaultSidecarAttachedSettings()),
		t:                                 t,
		source:                            source,
		member:                            member,
	}
	self.app = &sidecarTestApp[SidecarAttachedRunsSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarAttachedRunsSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarAttachedRunsSnapshot) {
			self.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(&testAttachedRunsListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

func (self *testAttachedScreen) settled() *SidecarAttachedRunsSnapshot {
	self.t.Helper()
	// short beside the time a prompt has, which sidecarViewSettle is not
	time.Sleep(3 * time.Second)
	synctest.Wait()
	self.app.checkGiven()
	last, _ := self.app.lastSnapshot()
	return last
}

// The first digit of each row's id, in the order shown.
func testAttachedKeys(runs []*SidecarAttachedRun) string {
	keys := ""
	for _, run := range runs {
		keys += run.Key[:1]
	}
	return keys
}

// The run's card in the chat.
func (self *testAttachedScreen) card(digit byte) *SidecarAttachedRun {
	self.t.Helper()
	for _, run := range self.settled().Open.getAll() {
		if run.Key == testAttachedId(digit) {
			return run
		}
	}
	self.t.Fatalf("run %c has no card", digit)
	return nil
}

func TestSidecarAttachedRunsInTheirOrder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		now := time.Now()
		queued := testAttachedRun('4', SidecarAttachedQueued, now.Add(-time.Minute))
		queued.position = 2
		source := newTestAttachedSource(
			testAttachedRun('1', SidecarAttachedFinished, now.Add(-time.Hour)),
			testAttachedAsking('2', now.Add(-2*time.Minute), 'b'),
			testAttachedAsking('3', now.Add(-3*time.Minute), 'c'),
			queued,
			testAttachedRun('5', SidecarAttachedWorking, now.Add(-4*time.Minute)),
		)
		screen := openTestAttached(t, ownerCtx, source)
		snapshot := screen.settled()
		// what asks first, the oldest question of it first; then what works, waits in a queue, and is over
		if keys := testAttachedKeys(screen.rows.rows); keys != "32541" || snapshot.Read.State != SidecarReadContent {
			t.Fatal(keys, snapshot.Read.State)
		}
		if snapshot.NeedsYouCount != 2 || snapshot.WorkingCount != 1 || snapshot.QueuedCount != 1 || snapshot.EndedCount != 1 || snapshot.RunCount != 5 || snapshot.CanSearch {
			t.Fatalf("the counts are %+v", *snapshot)
		}
		// the chat has what has not ended, as it was sent
		if keys := testAttachedKeys(snapshot.Open.getAll()); keys != "5324" {
			t.Fatal("the cards are", keys)
		}

		// one that ends keeps its card, and one that was over before has none
		source.set(func(source *testAttachedSource) {
			ended := *source.held[4]
			ended.state, ended.result = SidecarAttachedFinished, strings.Repeat("é", 2000)
			source.held[4] = &ended
		})
		source.changed()
		snapshot = screen.settled()
		card := screen.card('5')
		if testAttachedKeys(snapshot.Open.getAll()) != "5324" || card.State != SidecarAttachedFinished || !card.IsCut || len(card.Result) != 1024 {
			t.Fatal(testAttachedKeys(snapshot.Open.getAll()), card.State, card.IsCut, len(card.Result))
		}
		// opened, it is whole
		screen.OpenRun(card.Key)
		if run := screen.settled().Run; run == nil || run.IsCut || len(run.Result) != 4000 {
			t.Fatal("an opened run is cut")
		}
		screen.CloseRun()

		screen.Search(SidecarAttachedFilterEnded, "")
		if screen.settled(); testAttachedKeys(screen.rows.rows) != "51" {
			t.Fatal("ended", testAttachedKeys(screen.rows.rows))
		}
		screen.Search("", "PROJECT 4")
		if screen.settled(); testAttachedKeys(screen.rows.rows) != "4" {
			t.Fatal("words", testAttachedKeys(screen.rows.rows))
		}
		screen.Search("", "nothing")
		// a list too short for a search keeps what clears one
		if snapshot = screen.settled(); !snapshot.NoMatch || snapshot.RunCount != 5 || !snapshot.CanSearch {
			t.Fatal("no match", snapshot.NoMatch, snapshot.RunCount, snapshot.CanSearch)
		}
		screen.Search(SidecarAttachedFilterEnded, "")
		if snapshot = screen.settled(); !snapshot.CanSearch {
			t.Fatal("a filter has nothing that shows the others again")
		}
		screen.Search("", "")
		if snapshot = screen.settled(); snapshot.CanSearch || len(screen.rows.rows) != 5 {
			t.Fatal("all of them", snapshot.CanSearch, len(screen.rows.rows))
		}
	})
}

// Rule 3 of T19 to T22: a row names its model as a person knows it, and is found by that name and by the id.
func TestSidecarAttachedRowsNameTheirModel(t *testing.T) {
	run := (&sidecarAttachedRunRead{id: "r", state: SidecarAttachedWorking, model: "claude-sonnet-4-5"}).shown(nil, 0, 1)
	connect.AssertEqual(t, run.Model, "claude-sonnet-4-5")
	connect.AssertEqual(t, run.ModelName, "Sonnet 4.5")
	connect.AssertEqual(t, run.has("sonnet 4.5"), true)
	connect.AssertEqual(t, run.has("sonnet-4-5"), true)
	connect.AssertEqual(t, run.has("opus"), false)

	session := (&sidecarAttachedOffer{model: "harness/claude/claude-sonnet-4-5", modelName: "claude-sonnet-4-5"}).shown("s")
	connect.AssertEqual(t, session.Model, "claude-sonnet-4-5")
	connect.AssertEqual(t, session.ModelName, "Sonnet 4.5")
}

func TestSidecarAttachedPromptIsAnsweredOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource(testAttachedAsking('1', time.Now().Add(-time.Minute), 'a'))
		source.delay = time.Second
		screen := openTestAttached(t, ownerCtx, source)
		runId, promptId := testAttachedId('1'), testAttachedId('a')
		if prompt := screen.card('1').Prompt; prompt.State != SidecarAttachedPromptAnswer || !prompt.CanAnswer || prompt.Text != "Allow once?" {
			t.Fatalf("%+v", prompt)
		}
		source.take()
		// another prompt than the one that is there is not answered
		screen.Answer(runId, testAttachedId('b'), true)
		screen.settled()
		screen.Answer(runId, promptId, true)
		screen.Answer(runId, promptId, false)
		screen.StopRun(runId)
		time.Sleep(time.Second / 2)
		if card := screen.app.read().Open.Get(0); card.Sending != SidecarAttachedActAllow || card.Prompt.CanAnswer || card.CanStop || card.Steer != "" {
			t.Fatalf("on its way it is %+v", card)
		}
		card := screen.card('1')
		if calls := source.take(); strings.Count(calls, "answer") != 1 || !strings.Contains(calls, "answer 11 aa true") || strings.Contains(calls, "stop") {
			t.Fatal(calls)
		}
		// the session has not said so yet, and nothing answers it again
		if card.Prompt.State != SidecarAttachedPromptAnswered || card.Prompt.CanAnswer || !card.CanStop || card.Sending != "" {
			t.Fatalf("answered, it is %+v %+v", card, card.Prompt)
		}
		screen.Answer(runId, promptId, true)
		if screen.settled(); strings.Contains(source.take(), "answer") {
			t.Fatal("it was answered twice")
		}
		// another of the same run is another question
		source.set(func(source *testAttachedSource) {
			source.held[0] = testAttachedAsking('1', time.Now().Add(-time.Minute), 'd')
		})
		source.changed()
		if card = screen.card('1'); !card.Prompt.CanAnswer {
			t.Fatal("the next prompt cannot be answered")
		}
		// its time runs out with nothing read
		source.take()
		time.Sleep(time.Minute)
		if card = screen.card('1'); card.Prompt.State != SidecarAttachedPromptThere || card.Prompt.CanAnswer || strings.Contains(source.take(), "runs") {
			t.Fatalf("after its time it is %+v", card.Prompt)
		}
	})
}

func TestSidecarAttachedPromptIsForThePersonHere(t *testing.T) {
	now := time.Now()
	for name, change := range map[string]func(run *sidecarAttachedRunRead){
		SidecarAttachedPromptElsewhere:         func(run *sidecarAttachedRunRead) { run.prompt.local = false },
		SidecarAttachedPromptThere:             func(run *sidecarAttachedRunRead) { run.prompt.relayed = false },
		SidecarAttachedPromptThere + " person": func(run *sidecarAttachedRunRead) { run.prompt.personal = false },
		SidecarAttachedPromptThere + " late":   func(run *sidecarAttachedRunRead) { run.prompt.deadlineMillis = now.UnixMilli() },
		SidecarAttachedPromptThere + " id":     func(run *sidecarAttachedRunRead) { run.prompt.id = "short" },
		SidecarAttachedPromptThere + " text":   func(run *sidecarAttachedRunRead) { run.prompt.text = " " },
		SidecarAttachedPromptThere + " none":   func(run *sidecarAttachedRunRead) { run.prompt = nil },
		SidecarAttachedPromptThere + " state":  func(run *sidecarAttachedRunRead) { run.state = SidecarAttachedWorking },
	} {
		run := testAttachedAsking('1', now, 'a')
		run.prompt.deadlineMillis = now.Add(time.Minute).UnixMilli()
		change(run)
		state, _, _ := strings.Cut(name, " ")
		if shown := run.shown(nil, now.UnixMilli(), 1); shown.Prompt.State != state || shown.Prompt.CanAnswer || shown.needsYou() {
			t.Errorf("%s: %+v", name, shown.Prompt)
		}
	}
	for _, state := range []string{SidecarAttachedFinished, SidecarAttachedFailed, SidecarAttachedStopped, SidecarAttachedUnknown} {
		run := testAttachedAsking('1', now, 'a')
		run.state = state
		run.switchTo = SidecarAttachedQueue
		if shown := run.shown(nil, now.UnixMilli(), 1); shown.Prompt != nil || shown.CanStop || shown.Steer != "" || shown.SwitchTo != "" {
			t.Errorf("%s has controls: %+v", state, shown)
		}
	}
}

func TestSidecarAttachedQueuedRun(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		run := testAttachedRun('1', SidecarAttachedQueued, time.Now())
		run.acknowledged = false
		run.stoppable = true
		run.steer = SidecarAttachedSteerNow
		run.switchTo = SidecarAttachedNewSession
		source := newTestAttachedSource(run)
		screen := openTestAttached(t, ownerCtx, source)
		if card := screen.card('1'); card.Away || card.SwitchTo != "" || card.Steer != "" || !card.CanStop {
			t.Fatalf("sent just now, it is %+v", card)
		}
		// a device that has not answered for a minute is away, which nothing has to tell
		source.take()
		time.Sleep(time.Minute)
		if card := screen.card('1'); !card.Away || source.take() != "" {
			t.Fatalf("a minute later it is %+v", card)
		}
		source.set(func(source *testAttachedSource) {
			next := *run
			next.acknowledged, next.position = true, 1
			source.held[0] = &next
		})
		source.changed()
		if card := screen.card('1'); card.Away || card.Position != 1 || card.SwitchTo != SidecarAttachedNewSession {
			t.Fatalf("in the queue it is %+v", card)
		}
		// only to what was shown
		screen.SwitchTo(run.id, SidecarAttachedQueue)
		screen.SwitchTo(run.id, SidecarAttachedNewSession)
		screen.settled()
		if calls := source.take(); strings.Count(calls, "switch") != 1 || !strings.Contains(calls, "switch 11 new_session") {
			t.Fatal(calls)
		}
	})
}

func TestSidecarAttachedActThatWasNotTaken(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource(testAttachedAsking('1', time.Now(), 'a'))
		screen := openTestAttached(t, ownerCtx, source)
		runId := testAttachedId('1')
		source.set(func(source *testAttachedSource) { source.writeErr = errSidecarAttachedChanged })
		screen.settled()
		screen.Steer(runId, " ")
		screen.Steer(runId, "Look at the tests first")
		card := screen.card('1')
		// the words are given back, and can be sent again
		if card.FailedAct != SidecarAttachedActSteer || card.FailedReason != SidecarAttachedFailedChanged || card.UnsentText != "Look at the tests first" || card.Steer == "" {
			t.Fatalf("%+v", card)
		}
		source.set(func(source *testAttachedSource) { source.writeErr = nil })
		screen.Steer(runId, card.UnsentText)
		if card = screen.card('1'); card.FailedAct != "" || card.UnsentText != "" {
			t.Fatalf("%+v", card)
		}

		// no answer came: it is asked again only once the runs were read
		source.set(func(source *testAttachedSource) {
			source.writeErr = errSidecarAttachedUnsure
			source.readErr = &sidecarReadError{offline: true}
		})
		source.take()
		screen.StopRun(runId)
		if card = screen.card('1'); card.FailedReason != SidecarAttachedFailedUnsure || card.CanStop || card.Prompt.CanAnswer {
			t.Fatalf("%+v", card)
		}
		screen.StopRun(runId)
		if screen.settled(); strings.Count(source.take(), "stop") != 1 {
			t.Fatal("it was asked again")
		}
		source.set(func(source *testAttachedSource) { source.writeErr, source.readErr = nil, nil })
		source.changed()
		if card = screen.card('1'); !card.CanStop || !card.Prompt.CanAnswer {
			t.Fatalf("read again it is %+v", card)
		}
	})
}

func TestSidecarAttachedSendToTheOneSession(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		source.sessions = []*sidecarAttachedOffer{testAttachedOffer("low", "laptop", "low"), testAttachedOffer("high", "laptop", "high")}
		source.sessions[0].busy, source.sessions[1].busy = true, true
		source.delay = time.Second
		screen := openTestAttached(t, ownerCtx, source)
		if snapshot := screen.settled(); snapshot.Read.State != SidecarReadEmpty || snapshot.Send.Step != SidecarAttachedSendNone {
			t.Fatal(snapshot.Read.State, snapshot.Send.Step)
		}
		source.take()
		screen.Send("", "small", "", "", "  ")
		screen.Send("", "small", "", "sometimes", "Read it")
		if screen.settled(); source.take() != "" {
			t.Fatal("a send with no words or of no known kind was begun")
		}
		// its greatest effort, and the person's setting for a busy session
		screen.Send("", "small", "", "", "Read it")
		time.Sleep(time.Second / 2)
		send := screen.app.read().Send
		if send.Step != SidecarAttachedSendSending || send.Session == nil || send.Session.Effort != "high" || send.Task != "Read it" {
			t.Fatalf("%+v", send)
		}
		// another is not begun over it
		screen.Send("", "small", "low", "", "Another")
		screen.CancelSend()
		snapshot := screen.settled()
		calls := source.take()
		if strings.Count(calls, "start") != 1 || !strings.Contains(calls, `start high "Read it" auto 0`) {
			t.Fatal(calls)
		}
		if snapshot.Send.Step != SidecarAttachedSendNone || snapshot.SentRunId != testAttachedId('9') {
			t.Fatal(snapshot.Send.Step, snapshot.SentRunId)
		}
		// it has its card, were it over at once
		source.set(func(source *testAttachedSource) {
			source.held = append(source.held, testAttachedRun('9', SidecarAttachedFailed, time.Now()))
		})
		source.changed()
		if card := screen.card('9'); card.State != SidecarAttachedFailed {
			t.Fatal(card.State)
		}
	})
}

func TestSidecarAttachedSendChooses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		closed := testAttachedOffer("closed", "home", "high")
		closed.closed = true
		source.sessions = []*sidecarAttachedOffer{testAttachedOffer("one", "studio", "high"), testAttachedOffer("two", "Laptop", "high"), closed}
		screen := openTestAttached(t, ownerCtx, source)
		screen.Send("", "harness/codex/small", "", SidecarAttachedQueue, "Read it")
		send := screen.settled().Send
		if send.Step != SidecarAttachedSendChoose || send.SessionCount != 2 || send.Sessions.Get(0).Device != "Laptop" || send.Sessions.Get(1).Device != "studio" {
			t.Fatalf("%+v", send)
		}
		picked := send.Sessions.Get(1)
		if picked.Permission != "ask" || picked.Harness != "Codex" || picked.Effort != "high" {
			t.Fatalf("%+v", picked)
		}
		// its device tells of itself again under another id: the same session
		source.set(func(source *testAttachedSource) {
			again := *source.sessions[0]
			again.id, again.busy = "one again", true
			source.sessions[0] = &again
		})
		screen.ChooseSession(send.Version-1, picked.Key)
		screen.ChooseSession(send.Version, "other")
		if screen.settled(); strings.Contains(source.take(), "start") {
			t.Fatal("what was not shown was chosen")
		}
		screen.ChooseSession(send.Version, picked.Key)
		if screen.settled(); !strings.Contains(source.take(), `start one again "Read it" queue 0`) {
			t.Fatal("it did not go to the session that was picked")
		}

		// a session that may do more than was shown is chosen anew
		screen.Send("", "small", "", "", "Read it")
		send = screen.settled().Send
		source.set(func(source *testAttachedSource) {
			more := *source.sessions[0]
			more.permission = "everything"
			source.sessions[0] = &more
		})
		source.take()
		screen.ChooseSession(send.Version, send.Sessions.Get(1).Key)
		again := screen.settled().Send
		if calls := source.take(); strings.Contains(calls, "start") || again.Step != SidecarAttachedSendChoose || again.FailedReason != SidecarAttachedFailedChanged ||
			again.Sessions.Get(1).Permission != "everything" || again.Task != "Read it" {
			t.Fatalf("%s %+v", calls, again)
		}
		screen.CancelSend()
		if send = screen.settled().Send; send.Step != SidecarAttachedSendNone {
			t.Fatal(send.Step)
		}

		// none is open: the harness that would offer it
		source.set(func(source *testAttachedSource) { source.sessions = []*sidecarAttachedOffer{closed} })
		screen.Send("", "small", "", "", "Read it")
		if send = screen.settled().Send; send.Step != SidecarAttachedSendNoSession || send.Harnesses.Len() != 1 || send.Harnesses.Get(0) != "Codex" {
			t.Fatalf("%+v", send)
		}
		// until one is
		source.set(func(source *testAttachedSource) {
			source.sessions = append(source.sessions, testAttachedOffer("new", "laptop", "high"))
		})
		source.changed()
		if send = screen.settled().Send; send.Step != SidecarAttachedSendChoose || send.SessionCount != 1 {
			t.Fatalf("%+v", send)
		}
		// few sessions keep what clears a search
		screen.SearchSessions("nothing")
		if send = screen.settled().Send; send.Sessions.Len() != 0 || !send.CanSearch {
			t.Fatalf("%+v", send)
		}
		screen.SearchSessions("")
		if send = screen.settled().Send; send.Sessions.Len() != 1 || send.CanSearch {
			t.Fatalf("%+v", send)
		}
	})
}

func TestSidecarAttachedSendNamesOneOffer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		source.sessions = []*sidecarAttachedOffer{
			testAttachedOffer("low", "studio", "low"), testAttachedOffer("high", "studio", "high"), testAttachedOffer("laptop", "laptop", "low"),
		}
		screen := openTestAttached(t, ownerCtx, source)
		screen.Send("low", "", "", "", "Read it")
		if screen.settled(); !strings.Contains(source.take(), `start low "Read it" auto 0`) {
			t.Fatal("the offer that was named was not taken")
		}
		// one that is gone is not taken for another
		screen.Send("gone", "small", "", "", "Read it")
		send := screen.settled().Send
		if strings.Contains(source.take(), "start") || send.Step != SidecarAttachedSendChoose || send.FailedReason != SidecarAttachedFailedChanged || send.SessionCount != 2 {
			t.Fatalf("%+v", send)
		}
	})
}

func TestSidecarAttachedSendAfterTheDisclosure(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		offer := testAttachedOffer("one", "laptop", "high")
		offer.notice = &sidecarAttachedNotice{id: "harness:codex", version: 2, text: "Read these terms."}
		source.sessions = []*sidecarAttachedOffer{offer}
		screen := openTestAttached(t, ownerCtx, source)
		screen.Send("", "small", "", "", "Read it")
		send := screen.settled().Send
		if send.Step != SidecarAttachedSendDisclosure || send.Disclosure == nil || send.Disclosure.Summary != "Read these terms." || strings.Contains(source.take(), "start") {
			t.Fatalf("%+v", send)
		}
		screen.Understand(send.Version - 1)
		if screen.settled(); strings.Contains(source.take(), "start") {
			t.Fatal("another text than was shown was understood")
		}
		// a newer version came meanwhile: it is read first
		source.set(func(source *testAttachedSource) {
			next := *offer
			next.notice = &sidecarAttachedNotice{id: "harness:codex", version: 3, text: "Read these new terms."}
			source.sessions = []*sidecarAttachedOffer{&next}
			source.disclosed = 3
		})
		screen.Understand(send.Version)
		send = screen.settled().Send
		if strings.Contains(source.take(), "start") || send.Step != SidecarAttachedSendChoose || send.FailedReason != SidecarAttachedFailedChanged {
			t.Fatalf("%+v", send)
		}
		screen.ChooseSession(send.Version, send.Sessions.Get(0).Key)
		send = screen.settled().Send
		if send.Step != SidecarAttachedSendDisclosure || send.Disclosure.TextVersion != 3 {
			t.Fatalf("%+v", send)
		}
		screen.Understand(send.Version)
		if screen.settled(); !strings.Contains(source.take(), `start one "Read it" auto 3`) {
			t.Fatal("the disclosure that was read was not acknowledged with the send")
		}
	})
}

// Leaving the page ends what its send was reading, and the send goes on with it once the page is back.
func TestSidecarAttachedSendGoesOnAfterThePageWasLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		offer := testAttachedOffer("one", "laptop", "high")
		offer.notice = &sidecarAttachedNotice{id: "harness:codex", version: 2, text: "Read these terms."}
		source.sessions = []*sidecarAttachedOffer{offer}
		screen := openTestAttached(t, ownerCtx, source)
		screen.settled()
		source.set(func(source *testAttachedSource) { source.readDelay = time.Second })
		leave := func() {
			t.Helper()
			screen.Stop()
			time.Sleep(time.Minute)
			synctest.Wait()
			source.take()
			screen.Start()
		}
		screen.Send("", "small", "", "", "Read it")
		time.Sleep(time.Second / 2)
		leave()
		time.Sleep(3 * time.Second / 2)
		if send := screen.app.read().Send; send.Step != SidecarAttachedSendDisclosure || send.Disclosure != nil || send.Task != "Read it" {
			t.Fatalf("after the sessions were being read: %+v", send)
		}
		leave()
		send := screen.settled().Send
		if send.Step != SidecarAttachedSendDisclosure || send.Disclosure == nil {
			t.Fatalf("after the disclosure was being read: %+v", send)
		}
		// it changed as it was sent, and the page is left before what there is now was read
		source.set(func(source *testAttachedSource) {
			next := *offer
			next.notice = &sidecarAttachedNotice{id: "harness:codex", version: 3, text: "Read these new terms."}
			source.sessions = []*sidecarAttachedOffer{&next}
		})
		screen.Understand(send.Version)
		time.Sleep(3 * time.Second / 2)
		leave()
		send = screen.settled().Send
		if send.Step != SidecarAttachedSendChoose || send.FailedReason != SidecarAttachedFailedChanged || strings.Contains(source.take(), "start") {
			t.Fatalf("after the change was being read: %+v", send)
		}
	})
}

func TestSidecarAttachedSendThatWasNotTaken(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		source.sessions = []*sidecarAttachedOffer{testAttachedOffer("one", "laptop", "high")}
		screen := openTestAttached(t, ownerCtx, source)
		source.set(func(source *testAttachedSource) { source.writeErr = &sidecarAttachedRefusal{code: "tee_only"} })
		screen.Send("", "small", "", "", "Read it")
		send := screen.settled().Send
		if send.Step != SidecarAttachedSendFailed || send.FailedCode != "tee_only" || !send.CanResend || send.Task != "Read it" {
			t.Fatalf("%+v", send)
		}
		// no answer came: the person looks at the runs first
		source.set(func(source *testAttachedSource) { source.writeErr, source.startRunId = nil, "" })
		screen.Resend(send.Version)
		send = screen.settled().Send
		if send.FailedReason != SidecarAttachedFailedUnsure || !send.CanResend {
			t.Fatalf("%+v", send)
		}
		source.set(func(source *testAttachedSource) { source.writeErr = errSidecarAttachedUnsure })
		screen.Resend(send.Version)
		sidecarViewSettle()
		source.set(func(source *testAttachedSource) { source.readErr = errors.New("away") })
		source.take()
		screen.Send("", "small", "", "", "Read it")
		if send = screen.settled().Send; send.Step != SidecarAttachedSendFailed || strings.Contains(source.take(), "start") {
			t.Fatalf("%+v", send)
		}
	})
}

func TestSidecarAttachedRunsAreTheMembers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource(testAttachedAsking('1', time.Now(), 'a'))
		source.sessions = []*sidecarAttachedOffer{testAttachedOffer("one", "laptop", "high")}
		screen := openTestAttached(t, ownerCtx, source)
		screen.OpenRun(testAttachedId('1'))
		screen.settled()
		source.take()
		screen.member.leave()
		screen.Answer(testAttachedId('1'), testAttachedId('a'), true)
		screen.Send("", "small", "", "", "Read it")
		sidecarViewSettle()
		snapshot := screen.GetSnapshot()
		if calls := source.take(); calls != "" || snapshot.Read.State != SidecarReadNotAllowed || snapshot.Rows.Len() != 0 || snapshot.Open.Len() != 0 ||
			snapshot.Run != nil || snapshot.Send.Step != SidecarAttachedSendNone || snapshot.RunCount != 0 {
			t.Fatalf("%s %+v", calls, *snapshot)
		}
	})
}

// A run that works tells of itself each two seconds: one row of the list and one card cross, with nothing else.
func TestSidecarAttachedRunProgressCrossesAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAttachedSource()
		now := time.Now()
		for i := range 1000 {
			run := testAttachedRun('1', SidecarAttachedFinished, now.Add(-time.Duration(i+1)*time.Minute))
			run.id = fmt.Sprintf("%032x", i+16)
			run.result = strings.Repeat("a line of the answer\n", 200)
			source.held = append(source.held, run)
		}
		working := testAttachedRun('e', SidecarAttachedWorking, now)
		source.held = append(source.held, working)
		screen := openTestAttached(t, ownerCtx, source)
		if snapshot := screen.settled(); snapshot.RunCount != 1001 || !snapshot.CanSearch || snapshot.Open.Len() != 1 || 200 < len(screen.rows.rows) {
			t.Fatal(snapshot.RunCount, snapshot.CanSearch, snapshot.Open.Len(), len(screen.rows.rows))
		}
		// each read again takes a page more, until the window is full
		for range 4 {
			source.changed()
			screen.settled()
		}
		source.take()
		crossed := screen.rows.addedRowCount
		for i := range 10 {
			source.set(func(source *testAttachedSource) {
				next := *working
				next.tool, next.lastWords = "bash", fmt.Sprintf("%d of 10 files read", i)
				source.held[1000] = &next
			})
			source.changed()
			if card := screen.card('e'); card.LastWords != fmt.Sprintf("%d of 10 files read", i) {
				t.Fatal(card.LastWords)
			}
		}
		if count := screen.rows.addedRowCount - crossed; count != 10 {
			t.Fatalf("%d rows crossed for 10 changes of one", count)
		}
		// what tells nothing new wakes no app
		callCount := screen.app.calls()
		source.changed()
		screen.settled()
		if screen.app.calls() != callCount {
			t.Fatal("a read that found nothing new is a change")
		}
	})
}
