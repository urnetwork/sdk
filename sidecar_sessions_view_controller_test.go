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

// The sessions as a test says them, counting what is asked. Safe for concurrent use.
type testSessionsSource struct {
	stateLock sync.Mutex
	// each call by its name, in order
	calls []string

	answer    sidecarSessionsRead
	readErr   error
	agentsErr error
	found     *sidecarSessionsFound
	searchErr error
	planned   *sidecarSessionPlan
	planErr   error
	agentId   string
	sendErr   error
	joinErr   error
	promptErr error
	// what the member's other harnesses have open, asked apart from the calls above
	open           []sidecarSessionElsewhere
	openErr        error
	elsewhereCount int
	// an app attached to ur daemon
	filesElsewhere bool
	// how long each call takes, by its name
	delays map[string]time.Duration
	// the open links, and what each receives with
	receives []func(message *sidecarSessionMessage)
	// the most calls that ran at once, by their name
	running map[string]int
	most    map[string]int
}

func newTestSessionsSource(runs ...sidecarSessionRun) *testSessionsSource {
	return &testSessionsSource{
		answer: sidecarSessionsRead{
			deviceId:    testSessionsHere,
			deviceNames: map[string]string{testSessionsHere: "phone", testSessionsElsewhere: "desk"},
			runs:        runs,
		},
		delays:  map[string]time.Duration{},
		running: map[string]int{},
		most:    map[string]int{},
	}
}

func (self *testSessionsSource) set(change func(source *testSessionsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

// Counts a call and waits as long as the test says, or until ctx ends.
func (self *testSessionsSource) call(ctx context.Context, name string, what string) error {
	delay := func() time.Duration {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, strings.TrimSpace(name+" "+what))
		self.running[name] += 1
		self.most[name] = max(self.most[name], self.running[name])
		return self.delays[name]
	}()
	defer self.set(func(source *testSessionsSource) {
		source.running[name] -= 1
	})
	if 0 < delay {
		return sidecarViewWait(ctx, delay)
	}
	return ctx.Err()
}

// The calls since the last take.
func (self *testSessionsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testSessionsSource) read(ctx context.Context) (*sidecarSessionsRead, error) {
	if err := self.call(ctx, "read", ""); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	answer := self.answer
	return &answer, nil
}

func (self *testSessionsSource) agents(ctx context.Context) ([]sidecarSessionAgent, error) {
	if err := self.call(ctx, "agents", ""); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.answer.agents, self.agentsErr
}

func (self *testSessionsSource) search(ctx context.Context, query string) (*sidecarSessionsFound, error) {
	if err := self.call(ctx, "search", query); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.found, self.searchErr
}

func (self *testSessionsSource) plan(ctx context.Context, start sidecarSessionStart, model string) (*sidecarSessionPlan, error) {
	if err := self.call(ctx, "plan", strings.Join(strings.Fields(start.runId+" "+start.nodeId+" "+model), " ")); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.planErr != nil {
		return nil, self.planErr
	}
	plan := *self.planned
	plan.runId = start.runId
	if model != "" {
		plan.model, plan.oldModel = model, plan.model
	}
	return &plan, nil
}

func (self *testSessionsSource) continueRun(ctx context.Context, start sidecarSessionStart, model string) (string, error) {
	if err := self.call(ctx, "continue", strings.Join(strings.Fields(start.runId+" "+start.nodeId+" "+model), " ")); err != nil {
		return "", err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.agentId, self.sendErr
}

func (self *testSessionsSource) elsewhere(ctx context.Context) ([]sidecarSessionElsewhere, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.elsewhereCount += 1
	return self.open, self.openErr
}

func (self *testSessionsSource) join(ctx context.Context, harnessId string, runId string, receive func(message *sidecarSessionMessage)) (sidecarSessionLink, error) {
	if err := self.call(ctx, "join", runId); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.joinErr != nil {
		return nil, self.joinErr
	}
	self.receives = append(self.receives, receive)
	return &testSessionLink{source: self}, nil
}

func (self *testSessionsSource) joinedFilesElsewhere() bool {
	return self.filesElsewhere
}

type testSessionLink struct {
	source *testSessionsSource
}

func (self *testSessionLink) prompt(ctx context.Context, text string) error {
	if err := self.source.call(ctx, "prompt", text); err != nil {
		return err
	}
	self.source.stateLock.Lock()
	defer self.source.stateLock.Unlock()
	return self.source.promptErr
}

func (self *testSessionLink) close() {
	self.source.call(context.Background(), "close", "")
}

// A member that a test signs out.
type testSessionsMember struct {
	stateLock sync.Mutex
	left      bool
}

func (self *testSessionsMember) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testSessionsMember) leave() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.left = true
}

// The app side of a sessions screen: what it holds, by the listener alone.
type testSessionsScreen struct {
	*SidecarSessionsViewController
	t      *testing.T
	source *testSessionsSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarSessionsSnapshot]
	rows   sidecarTestHolder[SidecarSessionRow]
	joined sidecarTestHolder[SidecarSessionJoinRow]
}

type testSessionsListener struct {
	changed func()
}

func (self *testSessionsListener) SessionsChanged() {
	self.changed()
}

func openTestSessions(t *testing.T, ownerCtx context.Context, source *testSessionsSource) *testSessionsScreen {
	member := &testSessionsMember{}
	self := &testSessionsScreen{
		SidecarSessionsViewController: newSidecarSessionsViewController(ownerCtx, source, member, defaultSidecarSessionsSettings()),
		t:                             t,
		source:                        source,
		member:                        member,
	}
	self.app = &sidecarTestApp[SidecarSessionsSnapshot]{
		t:     t,
		since: self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarSessionsSnapshot) int64 {
			return snapshot.Version
		},
		apply: func(snapshot *SidecarSessionsSnapshot) {
			self.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			self.joined.apply(t, snapshot.JoinList, snapshot.JoinRows.getAll(), snapshot.JoinTexts)
		},
	}
	self.AddListener(&testSessionsListener{changed: self.app.changed})
	self.app.read()
	return self
}

// What the screen shows once nothing is left to do, and that no snapshot was written to.
func (self *testSessionsScreen) settled() *SidecarSessionsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	last, _ := self.app.lastSnapshot()
	return last
}

func (self *testSessionsScreen) keys() string {
	keys := []string{}
	for _, row := range self.rows.rows {
		keys = append(keys, row.Key)
	}
	return strings.Join(keys, " ")
}

func (self *testSessionsScreen) row(key string) *SidecarSessionRow {
	self.t.Helper()
	for _, row := range self.rows.rows {
		if row.Key == key {
			return row
		}
	}
	self.t.Fatalf("no row %s in %s", key, self.keys())
	return nil
}

func (self *testSessionsScreen) choose(key string) {
	self.t.Helper()
	self.Choose(key, self.row(key).Version)
}

func (self *testSessionsScreen) calls(expected string) {
	self.t.Helper()
	sidecarViewSettle()
	if calls := self.source.take(); calls != expected {
		self.t.Fatalf("the source was asked %q, not %q", calls, expected)
	}
}

func testSessionPlan() *sidecarSessionPlan {
	return &sidecarSessionPlan{deviceId: testSessionsElsewhere, model: "m1", oldModelHere: true}
}

func TestSidecarSessionsReadWhenShownAndOnRetryNeverPolled(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1), testSessionRun("b", 2))
		source.delays["read"] = time.Second
		screen := openTestSessions(t, ownerCtx, source)
		screen.calls("")
		if state := screen.settled().Read.State; state != SidecarReadLoading {
			t.Fatalf("before it shows the screen is %s", state)
		}
		screen.Start()
		time.Sleep(time.Second / 2)
		if snapshot := screen.app.read(); snapshot.Read.State != SidecarReadLoading {
			t.Fatalf("while it is read the screen is %s", snapshot.Read.State)
		}
		snapshot := screen.settled()
		if snapshot.Read.State != SidecarReadContent || screen.keys() != "b a" || snapshot.SessionCount != 2 || snapshot.List.TotalCount != 2 {
			t.Fatalf("the screen shows %s: %+v", screen.keys(), *snapshot.Read)
		}
		time.Sleep(24 * time.Hour)
		screen.calls("read")

		// what it holds shows at once when the screen comes back, and is read again
		screen.Stop()
		screen.Start()
		time.Sleep(time.Second / 2)
		if snapshot := screen.app.read(); snapshot.Read.State != SidecarReadContent || snapshot.Read.Refreshing || screen.keys() != "b a" {
			t.Fatalf("on return the screen shows %s: %+v", screen.keys(), *snapshot.Read)
		}
		screen.calls("read")

		calls := screen.app.calls()
		screen.Retry()
		time.Sleep(time.Second / 2)
		if !screen.app.read().Read.Refreshing {
			t.Fatal("the person's refresh does not show")
		}
		screen.calls("read")
		if screen.settled().Read.Refreshing || screen.app.calls()-calls != 2 {
			t.Fatalf("a refresh that found nothing new told the app %d times", screen.app.calls()-calls)
		}
		screen.Close()
	})
}

// Right after the app's start the store may not say yet who holds a session, and then no row offers anything.
func TestSidecarSessionsReadAgainWhileNoHolderIsKnown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		unknown := func(run *sidecarSessionRun) { run.claimKnown = false }
		source := newTestSessionsSource(testSessionRun("a", 1, unknown), testSessionRun("b", 2, unknown))
		screen := openTestSessions(t, ownerCtx, source)
		// two seconds are past a read's answer and short of the next read
		asks := func(expected string) {
			t.Helper()
			time.Sleep(2 * time.Second)
			synctest.Wait()
			if calls := source.take(); calls != expected {
				t.Fatalf("the source was asked %q, not %q", calls, expected)
			}
		}
		screen.Start()
		asks("read")
		if row := screen.row("a"); row.Action != SidecarSessionActionUnavailable {
			t.Fatalf("a session that anybody may hold offers %s", row.Action)
		}
		// five times more, and then not until the person asks
		screen.calls("read, read, read, read, read")
		time.Sleep(24 * time.Hour)
		screen.calls("")

		// they ask, and it is known by the second read
		screen.Retry()
		asks("read")
		source.set(func(source *testSessionsSource) {
			source.answer.runs = []sidecarSessionRun{testSessionRun("a", 1), testSessionRun("b", 2, unknown)}
		})
		time.Sleep(24 * time.Hour)
		screen.calls("read")
		if row := screen.row("a"); row.Action != SidecarSessionActionSwitch {
			t.Fatalf("a session that nobody holds offers %s", row.Action)
		}

		// not while the page is away
		source.set(func(source *testSessionsSource) {
			source.answer.runs = []sidecarSessionRun{testSessionRun("a", 1, unknown)}
		})
		screen.Retry()
		asks("read")
		screen.Stop()
		time.Sleep(24 * time.Hour)
		screen.calls("")
		screen.Close()
	})
}

// After a crash the store says at once that this device holds the session, and its harness opens it again a little later.
func TestSidecarSessionsReadAgainUntilTheHarnessHereHasItsOwn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, testSessionHeldBy(testSessionsHere)), testSessionRun("b", 2))
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if row := screen.row("a"); row.Action != SidecarSessionActionUnavailable {
			t.Fatalf("a session that no agent has yet offers %s", row.Action)
		}
		source.set(func(source *testSessionsSource) {
			source.answer.agents = []sidecarSessionAgent{{agentId: "a9", runId: "a"}}
		})
		time.Sleep(24 * time.Hour)
		screen.calls("read, read")
		if row := screen.row("a"); row.Action != SidecarSessionActionOpen || row.AgentId != "a9" {
			t.Fatalf("a session that is open here again offers %s, %q", row.Action, row.AgentId)
		}
	})
}

// Started without a network, the history can't be read: what this device has open is listed all the same, and a session that it is still to
// open again is one that offers nothing yet. Its harness is asked until it has, and the history isn't read meanwhile.
func TestSidecarSessionsOpenHereWithoutTheHistory(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource()
		source.answer.runsErr = &sidecarReadError{offline: true}
		source.answer.agents = []sidecarSessionAgent{{agentId: "a1", name: "fix", runId: "b", waits: true}, {agentId: "a2", name: "plan", runId: "a"}}
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if read := screen.app.read().Read; read.State != SidecarReadContent || read.Stale != SidecarStaleOffline || read.UpdatedAtMillis != 0 || screen.keys() != "b a" {
			t.Fatalf("%q, %+v", screen.keys(), *read)
		}
		if row := screen.row("b"); row.Action != SidecarSessionActionUnavailable || row.AgentId != "" || row.Label != "fix" || !row.InUseHere {
			t.Fatalf("one that is still to open: %+v", *row)
		}
		if row := screen.row("a"); row.Action != SidecarSessionActionOpen || row.AgentId != "a2" || row.Label != "plan" {
			t.Fatalf("one that is open: %+v", *row)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if calls := source.take(); !strings.HasPrefix(calls, "read, agents, agents") || strings.Count(calls, "read") != 1 {
			t.Fatalf("while it waits, the source was asked %q", calls)
		}

		source.set(func(source *testSessionsSource) {
			source.answer.runsErr = nil
			source.answer.runs = []sidecarSessionRun{testSessionRun("a", 1), testSessionRun("b", 2)}
			source.answer.agents = []sidecarSessionAgent{{agentId: "a1", name: "fix", runId: "b"}, {agentId: "a2", name: "plan", runId: "a"}}
		})
		screen.calls("agents, read")
		if read := screen.settled().Read; read.State != SidecarReadContent || read.Stale != SidecarStaleNone || screen.keys() != "b a" {
			t.Fatalf("%q, %+v", screen.keys(), *read)
		}
		if row := screen.row("b"); row.Action != SidecarSessionActionOpen || row.AgentId != "a1" {
			t.Fatalf("one that opened by itself: %+v", *row)
		}
	})
}

// The list was read before the harness here opened the session again: what the person chose is shown once it stands.
func TestSidecarSessionsASessionThatIsLiveHereIsOpened(t *testing.T) {
	for _, opens := range []bool{true, false} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSessionsSource(testSessionRun("a", 1))
			source.planned = testSessionPlan()
			source.planned.deviceId, source.planned.live = testSessionsHere, true
			screen := openTestSessions(t, ownerCtx, source)
			defer screen.Close()
			screen.Start()
			screen.calls("read")
			screen.choose("a")
			// the first look is at once, the second three seconds later
			time.Sleep(2 * time.Second)
			synctest.Wait()
			if calls := source.take(); calls != "plan a, read, plan a" {
				t.Fatalf("the source was asked %q", calls)
			}
			if switching := screen.app.read().Switching; switching == nil || switching.State != SidecarSessionSwitchPlanning || switching.CanSwitch {
				t.Fatalf("while it is looked for: %+v", switching)
			}
			if opens {
				source.set(func(source *testSessionsSource) {
					source.answer.agents = []sidecarSessionAgent{{agentId: "a9", runId: "a"}}
				})
				screen.calls("read")
				if snapshot := screen.settled(); snapshot.Switching != nil || snapshot.OpenAgentId != "a9" {
					t.Fatalf("once it is open here: %+v, %q", snapshot.Switching, snapshot.OpenAgentId)
				}
				return
			}
			screen.calls("read, plan a, read, plan a, read, plan a, read, plan a")
			if switching := screen.settled().Switching; switching.State != SidecarSessionSwitchRefused || switching.ErrorId != SidecarSessionErrorLive {
				t.Fatalf("one that nothing here opens: %+v", *switching)
			}
		})
	}
}

func TestSidecarSessionsReadStates(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource()
		source.answer.runsErr = errors.New("the history")
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		if read := screen.settled().Read; read.State != SidecarReadFailed || !read.CanRetry {
			t.Fatalf("a failed first read: %+v", *read)
		}
		source.set(func(source *testSessionsSource) {
			source.answer.runsErr = nil
		})
		screen.Retry()
		if read := screen.settled().Read; read.State != SidecarReadEmpty || read.CanRetry {
			t.Fatalf("no sessions: %+v", *read)
		}
		source.set(func(source *testSessionsSource) {
			source.answer.runs = []sidecarSessionRun{testSessionRun("a", 1)}
		})
		screen.Retry()
		if read := screen.settled().Read; read.State != SidecarReadContent || screen.keys() != "a" {
			t.Fatalf("one session: %+v", *read)
		}
		source.set(func(source *testSessionsSource) {
			source.readErr = &sidecarReadError{offline: true}
		})
		screen.Retry()
		if read := screen.settled().Read; read.State != SidecarReadContent || read.Stale != SidecarStaleOffline || read.UpdatedAtMillis == 0 || screen.keys() != "a" {
			t.Fatalf("offline takes what is shown away, or does not say so: %+v", *read)
		}
		// the harness closed: nothing of it stays
		source.set(func(source *testSessionsSource) {
			source.readErr = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarSessionErrorNoHarness}
		})
		screen.Retry()
		snapshot := screen.settled()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarSessionErrorNoHarness || screen.keys() != "" ||
			snapshot.SessionCount != 0 || snapshot.Devices.Len() != 0 {
			t.Fatalf("no harness: %+v with %s", *snapshot.Read, screen.keys())
		}
		source.set(func(source *testSessionsSource) {
			source.readErr = nil
		})
		screen.Retry()
		if read := screen.settled().Read; read.State != SidecarReadContent || screen.keys() != "a" {
			t.Fatalf("a harness again: %+v with %s", *read, screen.keys())
		}
	})
}

func TestSidecarSessionsEndWithTheirMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1), testSessionRun("h", 2, testSessionHeldBy(testSessionsElsewhere)))
		source.planned = testSessionPlan()
		source.delays["plan"] = time.Second
		screen := openTestSessions(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		screen.choose("a")
		synctest.Wait()
		// the plan is on its way as the member signs out
		screen.member.leave()
		snapshot := screen.app.read()
		if snapshot.Read.State != SidecarReadNotAllowed || screen.keys() != "" || snapshot.Switching != nil || snapshot.Devices.Len() != 0 {
			t.Fatalf("another member sees %+v", *snapshot)
		}
		sidecarViewSettle()
		source.take()
		screen.Retry()
		screen.SetQuery("limiter")
		screen.OpenRun("a", "")
		screen.calls("")
		if snapshot := screen.settled(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Query != "" || snapshot.Switching != nil {
			t.Fatalf("another member sees %+v", *snapshot)
		}
		screen.Close()
	})
}

func TestSidecarSessionsTheCurrentAgentIsReadAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1), testSessionRun("b", 2))
		source.answer.agents = []sidecarSessionAgent{{agentId: "a1", runId: "a"}, {agentId: "a2", runId: "b"}}
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.calls("read")
		screen.SetCurrentAgent("a1")
		screen.calls("agents")
		if action := screen.row("a").Action; action != SidecarSessionActionCompact || screen.row("b").Action != SidecarSessionActionOpen {
			t.Fatalf("the current session offers %s", action)
		}
		held := screen.row("b")
		source.set(func(source *testSessionsSource) {
			source.answer.agents = []sidecarSessionAgent{{agentId: "a1", runId: "a", running: true}, {agentId: "a2", runId: "b"}}
		})
		screen.SetCurrentAgent("a1")
		screen.calls("")
		screen.Retry()
		screen.calls("read")
		if row := screen.row("a"); row.Action != SidecarSessionActionWorking {
			t.Fatalf("the current session at work offers %s", row.Action)
		}
		if screen.row("b") != held {
			t.Fatal("a row that did not change crossed again")
		}
		// it opens the one this harness holds, with nothing moved
		screen.choose("b")
		if snapshot := screen.settled(); snapshot.OpenAgentId != "a2" || snapshot.Switching != nil {
			t.Fatalf("a session held here: %+v", *snapshot)
		}
		screen.OpenTaken()
		screen.calls("")
		if snapshot := screen.settled(); snapshot.OpenAgentId != "" {
			t.Fatalf("it is still to be opened: %s", snapshot.OpenAgentId)
		}
	})
}

func TestSidecarSessionsSwitchIsPlannedAndSentOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, func(run *sidecarSessionRun) {
			run.label = "limiter-fix"
			run.deviceId = testSessionsHere
		}))
		source.planned = testSessionPlan()
		source.planned.tainted = true
		source.planned.cut = true
		source.agentId = "a9"
		source.delays["plan"] = time.Second
		source.delays["continue"] = time.Second
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.calls("read")
		screen.choose("a")
		// a second tap on the row while it is planned is none
		screen.choose("a")
		synctest.Wait()
		if switching := screen.app.read().Switching; switching.State != SidecarSessionSwitchPlanning || switching.CanSwitch || switching.Label != "limiter-fix" ||
			!switching.Here || switching.DeviceName != "phone" {
			t.Fatalf("while it is planned: %+v", *switching)
		}
		screen.ConfirmSwitch(0)
		screen.calls("plan a")
		switching := screen.settled().Switching
		// the plan says where it ran, over what the row said
		if switching.State != SidecarSessionSwitchPlanned || !switching.CanSwitch || switching.Here || switching.DeviceName != "desk" ||
			switching.Model != "m1" || switching.OldModel != "m1" || !switching.Tainted || !switching.Cut || switching.Private || switching.LimitedUse {
			t.Fatalf("the plan: %+v", *switching)
		}
		screen.ConfirmSwitch(switching.Plan + 1)
		screen.calls("")
		screen.ConfirmSwitch(switching.Plan)
		screen.ConfirmSwitch(switching.Plan)
		synctest.Wait()
		if switching := screen.app.read().Switching; switching.State != SidecarSessionSwitchSending || switching.CanSwitch {
			t.Fatalf("while it is sent: %+v", *switching)
		}
		// what was sent cannot be taken back
		screen.DismissSwitch()
		screen.ChooseModel("m2")
		screen.OpenRun("a", "")
		synctest.Wait()
		if switching := screen.app.read().Switching; switching == nil || switching.State != SidecarSessionSwitchSending {
			t.Fatalf("a switch that was sent was dismissed: %+v", switching)
		}
		screen.calls("continue a, read")
		if snapshot := screen.settled(); snapshot.Switching != nil || snapshot.OpenAgentId != "a9" {
			t.Fatalf("after the switch: %+v", *snapshot)
		}
	})
}

func TestSidecarSessionsAPlanThatMayNotBeSent(t *testing.T) {
	for _, test := range []struct {
		name    string
		plan    func(plan *sidecarSessionPlan)
		err     error
		errorId string
	}{
		{name: "live", plan: func(plan *sidecarSessionPlan) { plan.live = true }, errorId: SidecarSessionErrorLive},
		{name: "not known to be idle", plan: func(plan *sidecarSessionPlan) { plan.liveUnknown = true }, errorId: SidecarSessionErrorLiveUnknown},
		{name: "not held", err: &sidecarReadError{id: SidecarSessionErrorNotHeld}, errorId: SidecarSessionErrorNotHeld},
		{name: "failed", err: errors.New("in English")},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSessionsSource(testSessionRun("a", 1))
			source.planned = testSessionPlan()
			source.planErr = test.err
			if test.plan != nil {
				test.plan(source.planned)
			}
			screen := openTestSessions(t, ownerCtx, source)
			defer screen.Close()
			screen.Start()
			screen.settled()
			screen.choose("a")
			switching := screen.settled().Switching
			if switching.State != SidecarSessionSwitchRefused || switching.CanSwitch || switching.ErrorId != test.errorId {
				t.Fatalf("%s: %+v", test.name, *switching)
			}
			source.take()
			screen.ConfirmSwitch(switching.Plan)
			screen.ChooseModel("m2")
			screen.calls("")
			screen.DismissSwitch()
			if screen.settled().Switching != nil {
				t.Fatalf("%s: the plan does not close", test.name)
			}
		})
	}
}

func TestSidecarSessionsAModelIsPlannedForAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1))
		source.planned = testSessionPlan()
		source.planned.oldModelHere = false
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.settled()
		screen.choose("a")
		first := screen.settled().Switching
		if first.State != SidecarSessionSwitchPlanned || first.CanSwitch || first.Model != "" || first.OldModel != "m1" || first.OldModelHere {
			t.Fatalf("a model that is not here: %+v", *first)
		}
		source.take()
		screen.ConfirmSwitch(first.Plan)
		screen.calls("")
		source.set(func(source *testSessionsSource) {
			source.delays["plan"] = time.Second
		})
		screen.ChooseModel("m2")
		synctest.Wait()
		// the plan of the first model is not one for the second
		screen.ChooseModel("m3")
		screen.calls("plan a m2, plan a m3")
		second := screen.settled().Switching
		if !second.CanSwitch || second.Model != "m3" || second.OldModel != "m1" || second.Plan == first.Plan {
			t.Fatalf("the plan for the chosen model: %+v", *second)
		}
		screen.ConfirmSwitch(first.Plan)
		screen.calls("")
		screen.ConfirmSwitch(second.Plan)
		screen.calls("continue a m3, read")
	})
}

func TestSidecarSessionsARefusedSwitchIsAskedAgainByThePersonAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1))
		source.planned = testSessionPlan()
		source.sendErr = &sidecarReadError{id: SidecarSessionErrorLive}
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.settled()
		screen.choose("a")
		plan := screen.settled().Switching.Plan
		source.take()
		screen.ConfirmSwitch(plan)
		screen.calls("continue a")
		if switching := screen.settled().Switching; switching.State != SidecarSessionSwitchFailed || !switching.CanSwitch || switching.ErrorId != SidecarSessionErrorLive {
			t.Fatalf("a refused switch: %+v", *switching)
		}
		source.set(func(source *testSessionsSource) {
			source.sendErr = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarSessionErrorNoHarness}
		})
		screen.ConfirmSwitch(plan)
		screen.calls("continue a")
		if snapshot := screen.settled(); snapshot.Switching != nil || snapshot.Read.State != SidecarReadUnavailable {
			t.Fatalf("a harness that closed under it: %+v", *snapshot)
		}
	})
}

// The row changed under the finger: what the person saw is not what would be done.
func TestSidecarSessionsAChangedRowDoesNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1))
		source.planned = testSessionPlan()
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.settled()
		version := screen.row("a").Version
		source.set(func(source *testSessionsSource) {
			source.answer.runs = []sidecarSessionRun{testSessionRun("a", 1, testSessionHeldBy(testSessionsElsewhere))}
		})
		screen.Retry()
		screen.settled()
		source.take()
		screen.Choose("a", version)
		screen.Choose("gone", 1)
		screen.calls("")
		if snapshot := screen.settled(); snapshot.Switching != nil || snapshot.Join != nil {
			t.Fatalf("a row that changed did %+v", *snapshot)
		}
	})
}

func TestSidecarSessionsARunFromElsewhere(t *testing.T) {
	runs := []sidecarSessionRun{
		testSessionRun("d", 4, testSessionHeldBy(testSessionsElsewhere)),
		testSessionRun("c", 3, testSessionContinues("b")), testSessionRun("b", 2), testSessionRun("a", 1),
	}
	agents := []sidecarSessionAgent{{agentId: "a1", runId: "a"}}
	for _, test := range []struct {
		name    string
		runId   string
		change  func(source *testSessionsSource)
		agentId string
		plans   string
		errorId string
	}{
		{name: "held here", runId: "a", agentId: "a1"},
		{name: "free: its newest run", runId: "b", plans: "c"},
		{name: "held elsewhere", runId: "d", errorId: SidecarSessionErrorHeld},
		{name: "none", runId: "x", errorId: SidecarSessionErrorNotFound},
		{name: "no history, held here", runId: "a", agentId: "a1", change: func(source *testSessionsSource) {
			source.answer.runsErr = errors.New("the history")
		}},
		{name: "no history, not here", runId: "b", errorId: "why", change: func(source *testSessionsSource) {
			source.answer.runsErr = &sidecarReadError{id: "why"}
		}},
		{name: "no agents", runId: "a", errorId: SidecarSessionErrorNoHarness, change: func(source *testSessionsSource) {
			source.readErr = &sidecarReadError{state: SidecarReadUnavailable, id: SidecarSessionErrorNoHarness}
		}},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSessionsSource(runs...)
			source.answer.agents = agents
			source.planned = testSessionPlan()
			source.delays["read"] = time.Second
			screen := openTestSessions(t, ownerCtx, source)
			defer screen.Close()
			screen.Start()
			screen.settled()
			// what was read before says nothing of it now
			if test.change != nil {
				source.set(test.change)
			}
			source.take()
			screen.OpenRun(test.runId, "from a card")
			synctest.Wait()
			if switching := screen.app.read().Switching; switching.State != SidecarSessionSwitchFinding || switching.Label != "from a card" {
				t.Fatalf("%s: while it is found: %+v", test.name, *switching)
			}
			if test.plans == "" {
				screen.calls("read")
			} else {
				screen.calls("read, plan " + test.plans)
			}
			snapshot := screen.settled()
			switch {
			case snapshot.OpenAgentId != test.agentId:
				t.Fatalf("%s: it opens agent %q", test.name, snapshot.OpenAgentId)
			case test.agentId != "":
				if snapshot.Switching != nil {
					t.Fatalf("%s: %+v", test.name, *snapshot.Switching)
				}
			case test.plans != "":
				if snapshot.Switching.Key != test.plans || !snapshot.Switching.CanSwitch {
					t.Fatalf("%s: %+v", test.name, *snapshot.Switching)
				}
			case snapshot.Switching.State != SidecarSessionSwitchRefused || snapshot.Switching.ErrorId != test.errorId:
				t.Fatalf("%s: %+v", test.name, *snapshot.Switching)
			}
		})
	}
}

func TestSidecarSessionsADismissedOpeningOpensNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1))
		source.answer.agents = []sidecarSessionAgent{{agentId: "a1", runId: "a"}}
		source.delays["read"] = time.Second
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.settled()
		screen.OpenRun("a", "")
		synctest.Wait()
		screen.DismissSwitch()
		if snapshot := screen.settled(); snapshot.OpenAgentId != "" || snapshot.Switching != nil {
			t.Fatalf("a dismissed opening: %+v", *snapshot)
		}
		// one cut short by the screen going away is placed by what is read on return
		screen.OpenRun("a", "")
		synctest.Wait()
		screen.Stop()
		sidecarViewSettle()
		if screen.app.read().OpenAgentId != "" {
			t.Fatal("it opened behind another screen")
		}
		source.take()
		screen.Start()
		screen.calls("read")
		if snapshot := screen.settled(); snapshot.OpenAgentId != "a1" || snapshot.Switching != nil {
			t.Fatalf("on return: %+v", *snapshot)
		}
	})
}

func TestSidecarSessionsSearch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("c", 3), testSessionRun("b", 2), testSessionRun("a", 1))
		source.found = &sidecarSessionsFound{matches: []sidecarSessionMatch{{run: testSessionRun("b", 2), files: testSessionFiles("src/a.go")}}}
		source.delays["search"] = time.Second
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		screen.calls("read")
		// typed at once, it is one search, and nothing is sent before it rests
		for i := range len("limiter") {
			screen.SetQuery("limiter"[:i+1])
			time.Sleep(20 * time.Millisecond)
		}
		if calls := source.take(); calls != "" {
			t.Fatalf("it searched as the person typed: %s", calls)
		}
		if snapshot := screen.app.read(); snapshot.Search != SidecarSessionSearchRunning || screen.keys() != "c b a" || snapshot.Query != "limiter" {
			t.Fatalf("while it searches: %s with %s", snapshot.Search, screen.keys())
		}
		screen.calls("search limiter")
		snapshot := screen.settled()
		if snapshot.Search != SidecarSessionSearchComplete || snapshot.CanRetrySearch || screen.keys() != "b" || snapshot.SessionCount != 3 ||
			screen.row("b").Files.Get(0).Path != "src/a.go" {
			t.Fatalf("the search found %s: %s", screen.keys(), snapshot.Search)
		}
		// Enter asks at once, and the answer for the words before is dropped
		source.set(func(source *testSessionsSource) {
			source.found = &sidecarSessionsFound{partial: true}
		})
		screen.SetQuery("first")
		screen.Search()
		time.Sleep(time.Second / 2)
		screen.SetQuery("second")
		screen.Search()
		time.Sleep(time.Second / 2)
		if calls := source.take(); calls != "search first, search second" {
			t.Fatalf("Enter asked %s", calls)
		}
		if snapshot := screen.settled(); snapshot.Search != SidecarSessionSearchPartial || !snapshot.CanRetrySearch || screen.keys() != "" ||
			snapshot.Read.State != SidecarReadContent {
			t.Fatalf("a search of a part: %s with %s", snapshot.Search, screen.keys())
		}
		for _, test := range []struct {
			found  *sidecarSessionsFound
			err    error
			search string
		}{
			{found: &sidecarSessionsFound{unavailable: true}, search: SidecarSessionSearchUnavailable},
			{found: &sidecarSessionsFound{unavailable: true, matches: source.answer.matchOf("a")}, search: SidecarSessionSearchPartial},
			{err: errors.New("in English"), search: SidecarSessionSearchFailed},
		} {
			source.set(func(source *testSessionsSource) {
				source.found, source.searchErr = test.found, test.err
			})
			screen.Retry()
			if snapshot := screen.settled(); snapshot.Search != test.search || !snapshot.CanRetrySearch {
				t.Fatalf("the search is %s, not %s", snapshot.Search, test.search)
			}
		}
		// no words is every session again, and blanks are no words
		source.take()
		screen.SetQuery(" \u0085 ")
		screen.Search()
		if snapshot := screen.settled(); snapshot.Search != SidecarSessionSearchNone || screen.keys() != "c b a" {
			t.Fatalf("with no words: %s with %s", snapshot.Search, screen.keys())
		}
		screen.calls("")
	})
}

func (self *sidecarSessionsRead) matchOf(runId string) []sidecarSessionMatch {
	matches := []sidecarSessionMatch{}
	for _, run := range self.runs {
		if run.runId == runId {
			matches = append(matches, sidecarSessionMatch{run: run})
		}
	}
	return matches
}

func TestSidecarSessionsADeviceAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		here := func(run *sidecarSessionRun) {
			run.deviceId = testSessionsHere
		}
		source := newTestSessionsSource(testSessionRun("c", 3), testSessionRun("b", 2, here), testSessionRun("a", 1))
		source.found = &sidecarSessionsFound{matches: append(source.answer.matchOf("a"), source.answer.matchOf("b")...)}
		screen := openTestSessions(t, ownerCtx, source)
		defer screen.Close()
		screen.Start()
		if devices := screen.settled().Devices; devices.Len() != 2 || devices.Get(0).Name != "phone" || devices.Get(1).Count != 2 {
			t.Fatalf("the devices: %d", devices.Len())
		}
		screen.SetDevice(testSessionsHere)
		if snapshot := screen.settled(); screen.keys() != "b" || snapshot.DeviceId != testSessionsHere || snapshot.SessionCount != 3 || snapshot.Devices.Len() != 2 {
			t.Fatalf("on this device: %s", screen.keys())
		}
		screen.SetQuery("x")
		if screen.settled(); screen.keys() != "b" {
			t.Fatalf("found on this device: %s", screen.keys())
		}
		screen.SetDevice("")
		if screen.settled(); screen.keys() != "b a" {
			t.Fatalf("found on every device: %s", screen.keys())
		}
	})
}

// T9: one device alone is a choice of the large size, on more than one device. What was chosen can be taken back at any.
func TestSidecarSessionsFilterFromTheLargeSize(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, one := range []struct {
			count     int
			hereCount int
			canFilter bool
		}{{100, 50, false}, {101, 50, true}, {101, 0, false}} {
			runs := []sidecarSessionRun{}
			for i := range one.count {
				run := testSessionRun(fmt.Sprintf("r%03d", i), int64(i)+1)
				if i < one.hereCount {
					run.deviceId = testSessionsHere
				}
				runs = append(runs, run)
			}
			screen := openTestSessions(t, ownerCtx, newTestSessionsSource(runs...))
			screen.Start()
			if snapshot := screen.settled(); snapshot.CanFilter != one.canFilter || snapshot.SessionCount != one.count {
				t.Fatalf("%d sessions, %d of them here: %v", snapshot.SessionCount, one.hereCount, snapshot.CanFilter)
			}
			screen.SetDevice(testSessionsHere)
			if !screen.settled().CanFilter {
				t.Fatalf("a device that was chosen of %d sessions can't be left", one.count)
			}
			screen.Close()
		}
	})
}

func TestSidecarSessionsJoin(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, testSessionHeldBy(testSessionsElsewhere)))
		source.delays["join"] = time.Second
		source.delays["prompt"] = time.Second
		source.filesElsewhere = true
		screen := openTestSessions(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		source.take()
		screen.choose("a")
		synctest.Wait()
		if join := screen.app.read().Join; join.State != SidecarSessionJoinConnecting || !join.FilesElsewhere || join.DeviceId != testSessionsElsewhere || join.DeviceName != "desk" {
			t.Fatalf("while it connects: %+v", *join)
		}
		screen.SendToJoined("too soon")
		screen.calls("join a")
		if join := screen.settled().Join; join.State != SidecarSessionJoinLive || !join.FilesElsewhere {
			t.Fatalf("once it is joined: %+v", *join)
		}
		receive := source.receives[0]
		receive(&sidecarSessionMessage{sequence: 1, person: true, text: "fix it"})
		receive(&sidecarSessionMessage{sequence: 3, text: "done"})
		receive(&sidecarSessionMessage{sequence: 2, text: "late"})
		receive(&sidecarSessionMessage{sequence: 3, text: "again"})
		receive(&sidecarSessionMessage{sequence: 4, text: " \n"})
		screen.settled()
		if rows := screen.joined.rows; len(rows) != 2 || !rows[0].Person || rows[1].Person ||
			screen.joined.texts["1"] != "fix it" || screen.joined.texts["3"] != "done" {
			t.Fatalf("the messages are %v", screen.joined.texts)
		}
		// one prompt at a time
		screen.SendToJoined("run the tests")
		screen.SendToJoined("run the tests")
		screen.SendToJoined("  ")
		synctest.Wait()
		if join := screen.app.read().Join; !join.Sending || join.SentCount != 0 {
			t.Fatalf("while a prompt is sent: %+v", *join)
		}
		screen.calls("prompt run the tests")
		if join := screen.settled().Join; join.Sending || join.SentCount != 1 {
			t.Fatalf("once it is sent: %+v", *join)
		}
		// a prompt that failed ends it, and is not sent again
		source.set(func(source *testSessionsSource) {
			source.promptErr = errors.New("gone")
		})
		screen.SendToJoined("again")
		screen.calls("prompt again, close")
		receive(&sidecarSessionMessage{sequence: 9, text: "after the end"})
		if snapshot := screen.settled(); snapshot.Join.State != SidecarSessionJoinEnded || snapshot.Join.Sending || len(screen.joined.rows) != 0 || len(screen.joined.texts) != 0 {
			t.Fatalf("after its end: %+v with %v", *snapshot.Join, screen.joined.texts)
		}
		screen.SendToJoined("more")
		screen.calls("")
		screen.LeaveJoined()
		if screen.settled().Join != nil {
			t.Fatal("it is still shown")
		}
		screen.Close()
	})
}

func TestSidecarSessionsOfOtherHarnessesAreAskedAfterTheRecord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1))
		source.open = []sidecarSessionElsewhere{{harnessId: "enclave:build-box", harnessName: "build-box", deviceId: "enclave:build-box", agentId: "e1", name: "notes", runId: "z"}}
		screen := openTestSessions(t, ownerCtx, source)
		screen.Start()
		if screen.settled(); screen.keys() != "z a" {
			t.Fatalf("the rows are %s", screen.keys())
		}
		time.Sleep(24 * time.Hour)
		if source.elsewhereCount != 1 {
			t.Fatalf("the harnesses were asked %d times", source.elsewhereCount)
		}
		screen.choose("z")
		join := screen.settled().Join
		if join == nil || join.HarnessId != "enclave:build-box" || join.DeviceName != "build-box" || join.Label != "notes" || join.State != SidecarSessionJoinLive {
			t.Fatalf("the enclave's session is %+v", join)
		}
		screen.LeaveJoined()
		screen.settled()

		// harnesses that do not answer take their rows with them, and none of the record's
		source.set(func(source *testSessionsSource) {
			source.openErr = errors.New("no answer")
		})
		screen.Retry()
		if snapshot := screen.settled(); screen.keys() != "a" || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("the rows are %s: %+v", screen.keys(), *snapshot.Read)
		}
		screen.Close()
	})
}

// A device that was not opened says why, by an id the page has words for, and nothing of an earlier try stays.
func TestSidecarSessionsJoinSaysWhyNot(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, testSessionHeldBy(testSessionsElsewhere)))
		screen := openTestSessions(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		for _, test := range []struct {
			err error
			id  string
		}{
			{err: &sidecarReadError{id: SidecarUnlockDeclined}, id: SidecarUnlockDeclined},
			{err: &sidecarReadError{id: SidecarHarnessDeniedByFeature}, id: SidecarHarnessDeniedByFeature},
			{err: errors.New("away"), id: ""},
		} {
			source.set(func(source *testSessionsSource) {
				source.joinErr = test.err
			})
			screen.choose("a")
			if join := screen.settled().Join; join.State != SidecarSessionJoinEnded || join.ErrorId != test.id {
				t.Errorf("%v: %+v", test.err, *join)
			}
			screen.LeaveJoined()
			screen.settled()
		}
		source.set(func(source *testSessionsSource) {
			source.joinErr = nil
		})
		screen.choose("a")
		if join := screen.settled().Join; join.State != SidecarSessionJoinLive || join.ErrorId != "" {
			t.Errorf("once it opens: %+v", *join)
		}
	})
}

// Where nothing on another device can be opened, its session offers no Join that would fail, and the page is told why.
func TestSidecarSessionsOffersNoJoinThatWouldFail(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, testSessionHeldBy(testSessionsElsewhere)), testSessionRun("b", 2))
		source.answer.joinDeniedBy = SidecarUnlockUnsupported
		screen := openTestSessions(t, ownerCtx, source)
		screen.Start()
		snapshot := screen.settled()
		if row := screen.row("a"); snapshot.JoinDeniedBy != SidecarUnlockUnsupported || row.Action != SidecarSessionActionUnavailable || row.HolderDeviceId != testSessionsElsewhere {
			t.Fatalf("denied by %q: %+v", snapshot.JoinDeniedBy, *row)
		}
		if action := screen.row("b").Action; action != SidecarSessionActionSwitch {
			t.Errorf("a session that no device runs: %s", action)
		}
		screen.choose("a")
		if screen.settled().Join != nil {
			t.Error("it was joined")
		}
		source.set(func(source *testSessionsSource) {
			source.answer.joinDeniedBy = ""
		})
		screen.Retry()
		snapshot = screen.settled()
		if action := screen.row("a").Action; snapshot.JoinDeniedBy != "" || action != SidecarSessionActionJoin {
			t.Errorf("once it can be opened: %q, %s", snapshot.JoinDeniedBy, action)
		}
	})
}

func TestSidecarSessionsAJoinIsLeftWithItsScreen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSessionsSource(testSessionRun("a", 1, testSessionHeldBy(testSessionsElsewhere)))
		screen := openTestSessions(t, ownerCtx, source)
		screen.Start()
		screen.settled()
		screen.choose("a")
		screen.settled()
		source.receives[0](&sidecarSessionMessage{sequence: 1, text: "private"})
		screen.settled()
		source.take()
		screen.Stop()
		// at once, before anything ran
		if snapshot := screen.GetSnapshot(); snapshot.Join != nil || snapshot.JoinRows.Len() != 0 || snapshot.JoinTexts.Len() != 0 {
			t.Fatalf("its text outlasts the screen: %+v", *snapshot)
		}
		screen.calls("close")

		// the link ends by itself
		screen.Start()
		screen.settled()
		screen.choose("a")
		screen.settled()
		source.take()
		source.receives[1](nil)
		screen.calls("close")
		if join := screen.settled().Join; join.State != SidecarSessionJoinEnded {
			t.Fatalf("after its link ended: %+v", *join)
		}
		screen.LeaveJoined()

		// one that is left while it connects is closed once it did
		source.set(func(source *testSessionsSource) {
			source.delays["join"] = time.Second
		})
		screen.settled()
		screen.choose("a")
		synctest.Wait()
		screen.Close()
		sidecarViewSettle()
		if links, closes := len(source.receives), strings.Count(source.take(), "close"); links != 2+closes {
			t.Fatalf("%d links were made and %d closed after the first two", links, closes)
		}
	})
}

func TestSidecarSessionsJoinKeepsTheNewestMessages(t *testing.T) {
	pages := &sidecarSessionJoinPages{}
	settings := defaultSidecarSessionsSettings()
	settings.JoinMessageCount = 5
	for i := range 12 {
		pages.add(&sidecarSessionMessage{sequence: int64(1 + 2*i), text: "text"}, settings)
	}
	row := func(sequence int64) *SidecarSessionJoinRow {
		return sidecarSessionJoinRowOf(&sidecarSessionMessage{sequence: sequence})
	}
	for _, test := range []struct {
		request sidecarPageRequest[SidecarSessionJoinRow]
		keys    string
		more    bool
	}{
		{sidecarPageRequest[SidecarSessionJoinRow]{older: true, rowCount: 2}, "21 23", true},
		{sidecarPageRequest[SidecarSessionJoinRow]{older: true, rowCount: 9}, "15 17 19 21 23", false},
		{sidecarPageRequest[SidecarSessionJoinRow]{from: row(21), older: true, rowCount: 2}, "17 19", true},
		{sidecarPageRequest[SidecarSessionJoinRow]{from: row(21), inclusive: true, older: true, rowCount: 2}, "19 21", true},
		{sidecarPageRequest[SidecarSessionJoinRow]{from: row(15), rowCount: 2}, "17 19", true},
		{sidecarPageRequest[SidecarSessionJoinRow]{from: row(15), inclusive: true, rowCount: 9}, "15 17 19 21 23", false},
		{sidecarPageRequest[SidecarSessionJoinRow]{from: row(3), rowCount: 1}, "15", true},
		{sidecarPageRequest[SidecarSessionJoinRow]{from: row(3), older: true, rowCount: 1}, "", false},
	} {
		page, err := pages.readPage(t.Context(), &test.request)
		if err != nil {
			t.Fatal(err)
		}
		keys := []string{}
		for _, row := range page.rows {
			keys = append(keys, row.Key)
		}
		if found := strings.Join(keys, " "); found != test.keys || page.more != test.more {
			t.Errorf("%+v read %q, more %t", test.request, found, page.more)
		}
	}
	settings.JoinByteCount = 9
	pages.add(&sidecarSessionMessage{sequence: 25, text: "text"}, settings)
	if len(pages.messages) != 2 || pages.byteCount != 8 {
		t.Errorf("%d messages of %d bytes are kept", len(pages.messages), pages.byteCount)
	}
	pages.add(&sidecarSessionMessage{sequence: 27, text: strings.Repeat("x", 20)}, settings)
	if len(pages.messages) != 1 {
		t.Errorf("a message larger than the limit leaves %d", len(pages.messages))
	}
}

func TestSidecarSessionsPagesAsTheyScroll(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		runs := []sidecarSessionRun{}
		for i := range 500 {
			runs = append(runs, testSessionRun(fmt.Sprintf("r%03d", i), int64(1+i)))
		}
		screen := openTestSessions(t, ownerCtx, newTestSessionsSource(runs...))
		defer screen.Close()
		screen.Start()
		if snapshot := screen.settled(); len(screen.rows.rows) != 50 || !snapshot.List.HasOlder || snapshot.List.TotalCount != 500 {
			t.Fatalf("it opens with %d rows", len(screen.rows.rows))
		}
		for screen.settled().List.HasOlder {
			screen.LoadOlder()
		}
		if n := len(screen.rows.rows); n != 200 || screen.rows.rows[n-1].Key != "r000" {
			t.Fatalf("at the end it holds %d rows", n)
		}
		for screen.settled().List.HasNewer {
			screen.LoadNewer()
		}
		if screen.rows.rows[0].Key != "r499" {
			t.Fatalf("back at the start is %s", screen.rows.rows[0].Key)
		}
		screen.calls("read")
	})
}
