//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// One agent as a test says it. Safe for concurrent use.
type testAgentSource struct {
	*testSessionLibraries

	stateLock sync.Mutex
	calls     []string
	answer    *sidecarAgentCard
	cardErr   error
	found     sidecarAgentRuns
	runsErr   error
	ending    *sidecar.AgentEnd
	endErr    error
	threads   map[string]*sidecarFeedThread
	delays    map[string]time.Duration

	changed func()
	heard   func(threadId string)
}

func (self *testAgentSource) set(change func(source *testAgentSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testAgentSource) call(ctx context.Context, call string) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, call)
	delay := self.delays[call]
	self.stateLock.Unlock()
	return sidecarViewWait(ctx, delay)
}

func (self *testAgentSource) follow(ctx context.Context, began func(), changed func(), heard func(threadId string)) error {
	self.set(func(source *testAgentSource) { source.changed, source.heard = changed, heard })
	began()
	<-ctx.Done()
	return ctx.Err()
}

func (self *testAgentSource) card(ctx context.Context, name string) (*sidecarAgentCard, error) {
	if err := self.call(ctx, "card "+name); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.answer, self.cardErr
}

func (self *testAgentSource) runs(ctx context.Context, name string) (*sidecarAgentRuns, error) {
	if err := self.call(ctx, "runs "+name); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	found := self.found
	return &found, self.runsErr
}

func (self *testAgentSource) end(ctx context.Context, name string) (*sidecar.AgentEnd, error) {
	if err := self.call(ctx, "end "+name); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.ending, self.endErr
}

func (self *testAgentSource) thread(ctx context.Context, threadId string) (*sidecarFeedThread, error) {
	if err := self.call(ctx, "thread "+threadId); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.threads[threadId], nil
}

type testAgentListener struct {
	changed func()
}

func (self *testAgentListener) AgentChanged() {
	self.changed()
}

type testAgentScreen struct {
	*SidecarAgentViewController
	t      *testing.T
	source *testAgentSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarAgentSnapshot]
}

func openTestAgent(t *testing.T, ownerCtx context.Context, source *testAgentSource) *testAgentScreen {
	self := &testAgentScreen{t: t, source: source, member: &testSessionsMember{}}
	settings := defaultSidecarAgentSettings()
	settings.SummaryCount, settings.ThreadCount, settings.ChildCount, settings.RunCount = 2, 2, 2, 2
	self.SidecarAgentViewController = newSidecarAgentViewController(ownerCtx, source, self.member, "fix", settings)
	self.app = &sidecarTestApp[SidecarAgentSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarAgentSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarAgentSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testAgentListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

// The page now, once the source was asked these, in any order.
func (self *testAgentScreen) asked(expected ...string) *SidecarAgentSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	self.source.stateLock.Lock()
	defer self.source.stateLock.Unlock()
	left := append([]string{}, self.source.calls...)
	for _, call := range expected {
		found := false
		for i := range left {
			if left[i] == call {
				left, found = append(left[:i], left[i+1:]...), true
				break
			}
		}
		if !found {
			self.t.Errorf("%q was not asked", call)
		}
	}
	if 0 < len(left) {
		self.t.Errorf("%s was asked too", strings.Join(left, ", "))
	}
	self.source.calls = nil
	snapshot, _ := self.app.lastSnapshot()
	return snapshot
}

func newTestAgentSource() *testAgentSource {
	source := &testAgentSource{
		testSessionLibraries: &testSessionLibraries{},
		answer: &sidecarAgentCard{
			facts:     SidecarAgentFacts{Name: "fix", HostName: "build1", State: SidecarAgentStateWorking, RunId: "r2"},
			summaries: []SidecarAgentSummary{{Text: "old", AtMillis: 1}, {Text: "newest", AtMillis: 3}, {AtMillis: 2, Withheld: true}},
			threads:   []sidecarAgentThread{{id: "a", lastMillis: 1}, {id: "b", lastMillis: 3, names: []string{"docs"}}, {id: "c", lastMillis: 2, person: true}},
			children:  []sidecarFeedAgent{testFeedAgent("idle", SidecarAgentStateIdle), testFeedAgent("stuck", SidecarAgentStateBlocked), testFeedAgent("gone", SidecarAgentStateOffline)},
		},
		found: sidecarAgentRuns{
			strength: "strong", openAgentId: "agent-2",
			runs: []SidecarAgentRun{{Key: "r1", LastMillis: 1}, {Key: "r3", LastMillis: 2}, {Key: "r2", LastMillis: 3, Open: true}},
		},
		threads: map[string]*sidecarFeedThread{
			"b": {id: "b", messages: []sidecarFeedMessage{testFeedMessage("b", 1, "fix", "docs", "hello"), testFeedMessage("b", 2, "docs", "fix", "yes")}},
			"c": {id: "c", messages: []sidecarFeedMessage{testFeedMessage("c", 1, "", "fix", "go")}},
		},
		delays: map[string]time.Duration{},
	}
	return source
}

func TestSidecarAgentShowsTheNewestOfEach(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSource()
		screen := openTestAgent(t, ownerCtx, source)
		snapshot := screen.asked("card fix", "runs fix")
		if snapshot.Read.State != SidecarReadContent || snapshot.Facts.HostName != "build1" || snapshot.Facts.Strength != "strong" || snapshot.Facts.OpenAgentId != "agent-2" || !snapshot.CanMessage {
			t.Errorf("its facts: %s", sidecarTestJson(t, snapshot.Facts))
		}
		if snapshot.SummaryCount != 3 || snapshot.Summaries.Len() != 2 || snapshot.Summaries.Get(0).Text != "newest" || !snapshot.Summaries.Get(1).Withheld {
			t.Errorf("its summaries: %s", sidecarTestJson(t, snapshot.Summaries.getAll()))
		}
		if snapshot.ThreadCount != 3 || snapshot.Threads.Len() != 2 || snapshot.Threads.Get(0).Key != "b" || !snapshot.Threads.Get(1).Person {
			t.Errorf("its threads: %s", sidecarTestJson(t, snapshot.Threads.getAll()))
		}
		if snapshot.ChildCount != 3 || snapshot.Children.Len() != 2 || snapshot.Children.Get(0).Key != "stuck" {
			t.Errorf("those it started: %s", sidecarTestJson(t, snapshot.Children.getAll()))
		}
		if snapshot.RunCount != 3 || snapshot.Runs.Len() != 2 || snapshot.Runs.Get(0).Key != "r2" || snapshot.Runs.Get(1).Key != "r3" {
			t.Errorf("its runs: %s", sidecarTestJson(t, snapshot.Runs.getAll()))
		}
		// what fails later hides nothing of it, and a retired one takes no message
		source.set(func(source *testAgentSource) {
			source.runsErr = errors.New("no")
			answer := *source.answer
			answer.facts.Retired = true
			source.answer = &answer
		})
		source.changed()
		snapshot = screen.asked("card fix", "runs fix")
		if snapshot.RunCount != 3 || snapshot.RunsRead.Stale != SidecarStaleRefreshFailed || snapshot.Read.State != SidecarReadContent || snapshot.CanMessage {
			t.Errorf("after the runs failed: %s", sidecarTestJson(t, snapshot))
		}
		// it is gone
		source.set(func(source *testAgentSource) { source.answer = nil })
		screen.Retry()
		if snapshot = screen.asked("card fix", "runs fix"); snapshot.Read.State != SidecarReadEmpty || snapshot.Facts != nil || snapshot.CanMessage {
			t.Errorf("gone: %s", sidecarTestJson(t, snapshot))
		}
		screen.Close()
	})
}

// End agent is offered where the agent works on this device, and nowhere else. The page says how it goes, and what came of it.
func TestSidecarAgentEndsOnThisDeviceAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSource()
		here := func(here bool) {
			source.set(func(source *testAgentSource) {
				card := *source.answer
				card.here = here
				source.answer = &card
			})
		}
		screen := openTestAgent(t, ownerCtx, source)
		snapshot := screen.asked("card fix", "runs fix")
		if snapshot.CanEnd || snapshot.EndOutcome != SidecarAgentEndNone {
			t.Errorf("another device's agent: %s", sidecarTestJson(t, snapshot))
		}
		screen.End()
		if snapshot = screen.asked(); snapshot.EndOutcome != SidecarAgentEndNotHere || snapshot.Ending {
			t.Errorf("the end of another device's agent: %s", sidecarTestJson(t, snapshot))
		}

		here(true)
		screen.Retry()
		if snapshot = screen.asked("card fix", "runs fix"); !snapshot.CanEnd {
			t.Errorf("this device's agent: %s", sidecarTestJson(t, snapshot))
		}
		for err, outcome := range map[error]string{
			errors.New("the disk is full"): SidecarAgentEndFailed, errors.Join(errSidecarAgentEndUnsure, context.DeadlineExceeded): SidecarAgentEndUnsure,
		} {
			source.set(func(source *testAgentSource) { source.endErr = err })
			screen.End()
			if snapshot = screen.asked("end fix", "card fix", "runs fix"); snapshot.EndOutcome != outcome || snapshot.Ending || !snapshot.CanEnd {
				t.Errorf("after %v: %s", err, sidecarTestJson(t, snapshot))
			}
		}

		source.set(func(source *testAgentSource) {
			source.ending, source.endErr = &sidecar.AgentEnd{Name: "fix", Stopped: 2}, nil
			source.delays["end fix"] = 2 * time.Minute
		})
		screen.End()
		// a second press while it is under way ends nothing twice
		screen.End()
		if snapshot = screen.asked("end fix"); !snapshot.Ending || snapshot.CanEnd || snapshot.EndOutcome != SidecarAgentEndNone {
			t.Errorf("while it ends: %s", sidecarTestJson(t, snapshot))
		}
		here(false)
		time.Sleep(2 * time.Minute)
		if snapshot = screen.asked("card fix", "runs fix"); snapshot.EndOutcome != SidecarAgentEndDone || snapshot.EndStoppedCount != 2 || snapshot.EndRetired ||
			snapshot.CanEnd || snapshot.Ending {
			t.Errorf("once it has ended: %s", sidecarTestJson(t, snapshot))
		}
		screen.End()
		if snapshot = screen.asked(); snapshot.EndOutcome != SidecarAgentEndDone {
			t.Errorf("an end after the end: %s", sidecarTestJson(t, snapshot))
		}
		screen.Close()
	})
}

func TestSidecarAgentRunsNeedTheHarness(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSource()
		source.runsErr = &sidecarReadError{state: SidecarReadUnavailable, id: "no_harness"}
		screen := openTestAgent(t, ownerCtx, source)
		if snapshot := screen.asked("card fix", "runs fix"); snapshot.RunsRead.State != SidecarReadUnavailable || snapshot.Read.State != SidecarReadContent {
			t.Errorf("with no harness: %s", sidecarTestJson(t, snapshot))
		}
		screen.Close()
	})
}

func TestSidecarAgentOpensTheThreadLastAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSource()
		source.delays["thread b"] = 2 * time.Minute
		screen := openTestAgent(t, ownerCtx, source)
		screen.asked("card fix", "runs fix")
		screen.OpenThread("b")
		if snapshot := screen.asked("thread b"); snapshot.ThreadRead.State != SidecarReadLoading || snapshot.OpenThreadKey != "b" {
			t.Errorf("opening: %s", sidecarTestJson(t, snapshot))
		}
		screen.OpenThread("c")
		time.Sleep(2 * time.Minute)
		if snapshot := screen.asked("thread c"); snapshot.Thread == nil || snapshot.Thread.Key != "thread:c" || !snapshot.Thread.Person {
			t.Errorf("the second one: %s", sidecarTestJson(t, snapshot.Thread))
		}
		source.set(func(source *testAgentSource) {
			delete(source.delays, "thread b")
			for i := range int64(300) {
				source.threads["b"].messages = append(source.threads["b"].messages, testFeedMessage("b", 3+i, "docs", "fix", fmt.Sprint(i)))
			}
		})
		screen.OpenThread("b")
		snapshot := screen.asked("thread b")
		if snapshot.Thread.Text != "hello" || snapshot.Thread.ReplyCount != 301 || snapshot.Thread.Replies.Len() != 199 || snapshot.Thread.Replies.Get(198).Text != "299" {
			t.Errorf("a long thread: %s of %d", snapshot.Thread.Text, snapshot.Thread.ReplyCount)
		}
		// a message in it reads it again, and one in another does not
		source.heard("c")
		screen.asked()
		source.heard("b")
		screen.asked("thread b")
		screen.CloseThread()
		if snapshot = screen.asked(); snapshot.Thread != nil || snapshot.OpenThreadKey != "" {
			t.Error("a closed thread shows")
		}
		screen.member.leave()
		screen.Retry()
		sidecarViewSettle()
		if snapshot = screen.app.read(); snapshot.Facts != nil || snapshot.Read.State != SidecarReadNotAllowed || snapshot.Runs.Len() != 0 {
			t.Errorf("after the member left: %s", sidecarTestJson(t, snapshot))
		}
		screen.asked()
		screen.Close()
	})
}
