//go:build !ios_extension && !js

package sdk

// Programs()'s status half (sidecar_programs.go; DESIGN-UI.md "Program progress and activity", UI-27, UI-28): Status
// answers the root's v1 object over the local list, Items a page of a step's items from this device's Harness, and a
// subscription hears each program's status as it stands, then each change no sooner than SubscribeMinInterval after
// its last read, never a time-only change or a failed read, until its Sub closes.

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Adds a running agent of program's this device's Harness measures as the entry of its own run, reporting a plan of
// two steps with one done, and answering a page of items for the step "migrate".
func (self *testProgramsWorld) measuredAgent(name string, program sidecar.Id, busy sidecar.AgentState) *sidecar.ProgramLocalAgent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	agentId, runId := sidecar.NewId(), sidecar.NewId()
	fraction := 0.5
	progress := sidecar.AgentWorkProgress{Kind: sidecar.AgentWorkProgressSteps, Goal: "Migrate the repos", Done: 1, Open: 1,
		Total: 2, Fraction: &fraction, Source: "agent", Updated: self.now.Add(-time.Minute)}
	agent := &sidecar.ProgramLocalAgent{
		AgentId: agentId, Name: name, Program: program, Model: "example-model", Running: true, Abort: func() {}, RunId: runId,
		Measured: &sidecar.AgentWorkMember{AgentId: agentId, RunId: runId, ScopeRunId: runId, DeviceId: self.self,
			Reachable: true, Running: true, Busy: busy, Activity: "running go test", LastActive: self.now, Progress: &progress},
		Items: func(query sidecar.HarnessWorkItemQuery) (*sidecar.HarnessWorkItemPage, error) {
			if query.Step != "migrate" {
				return nil, errors.New("no such step")
			}
			page := &sidecar.HarnessWorkItemPage{}
			err := json.Unmarshal([]byte(`{"summary":{"known":1,"total":2,"counts":{"done":1}},`+
				`"items":[{"id":"r1","name":"billing-api","state":"done"}]}`), page)
			return page, err
		},
	}
	self.local = append(self.local, agent)
	return agent
}

// Changes a measured agent under the world's lock.
func (self *testProgramsWorld) measure(agent *sidecar.ProgramLocalAgent, change func(member *sidecar.AgentWorkMember)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	member := *agent.Measured
	change(&member)
	agent.Measured = &member
}

// What a status listener heard, in order.
type testProgramStatusListener struct {
	heard chan string
}

func newTestProgramStatusListener() *testProgramStatusListener {
	return &testProgramStatusListener{heard: make(chan string, 16)}
}

func (self *testProgramStatusListener) OnStatus(statusJson string) {
	self.heard <- statusJson
}

// The next status the listener heard, failing past a guard.
func (self *testProgramStatusListener) next(t *testing.T) *sidecar.ProgramStatus {
	t.Helper()
	select {
	case heard := <-self.heard:
		status := &sidecar.ProgramStatus{}
		if err := json.Unmarshal([]byte(heard), status); err != nil {
			t.Fatal(err)
		}
		return status
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the listener heard nothing")
		return nil
	}
}

// Fails where the listener heard anything since its last read.
func (self *testProgramStatusListener) quiet(t *testing.T, label string) {
	t.Helper()
	select {
	case heard := <-self.heard:
		t.Fatalf("%s: the listener heard %s", label, heard)
	default:
	}
}

// One wait a subscription asked for, and the channel that ends it.
type testProgramsWait struct {
	d    time.Duration
	fire chan time.Time
}

// A subscription's waits, driven by the test: each wait is heard with its length and ends when the test fires it.
type testProgramsWaits struct {
	waits chan testProgramsWait
}

func newTestProgramsWaits() *testProgramsWaits {
	return &testProgramsWaits{waits: make(chan testProgramsWait, 16)}
}

func (self *testProgramsWaits) after(d time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	self.waits <- testProgramsWait{d: d, fire: fire}
	return fire
}

// The next wait the subscription began, which proves its read before it is done.
func (self *testProgramsWaits) next(t *testing.T, d time.Duration) testProgramsWait {
	t.Helper()
	select {
	case wait := <-self.waits:
		if wait.d != d {
			t.Fatalf("the subscription waited %v, want %v", wait.d, d)
		}
		return wait
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the subscription never waited")
		return testProgramsWait{}
	}
}

// Status answers the v1 object over the local list; Items a page of a step's items from this device's Harness, a
// malformed query refused; and an unknown program keeps the core's code.
func TestProgramsStatusAndItems(t *testing.T) {
	world := newTestProgramsWorld()
	program := world.program("Repo migration", "migrator")
	agent := world.measuredAgent("migrator", program.Id, sidecar.AgentStateWorking)
	programs := world.wrapper()
	statusJson, err := programs.Status(program.Id.String())
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(statusJson), &fields); err != nil || string(fields["v"]) != "1" ||
		string(fields["busy"]) != `"working"` || string(fields["run"]) != `"`+agent.RunId.String()+`"` ||
		string(fields["runs_running"]) != "1" {
		t.Fatalf("Status = %s, %v", statusJson, err)
	}
	status := &sidecar.ProgramStatus{}
	if err := json.Unmarshal([]byte(statusJson), status); err != nil || status.Progress.Goal == nil ||
		*status.Progress.Goal != "Migrate the repos" || status.Progress.Total != 2 || *status.Progress.Fraction != 0.5 {
		t.Fatalf("Status's progress = %s, %v", statusJson, err)
	}
	if _, err := programs.Status(sidecar.NewId().String()); !errors.Is(err, sidecar.ErrProgramNotFound) {
		t.Fatalf("an unknown program's status: %v", err)
	}
	if _, err := programs.Status("synthetic"); !errors.Is(err, errSidecarProgramsRequest) {
		t.Fatalf("a malformed id: %v", err)
	}
	itemsJson, err := programs.Items(program.Id.String(), `{"step":"migrate"}`)
	if err != nil {
		t.Fatal(err)
	}
	items := &sidecar.ProgramItemsPage{}
	if err := json.Unmarshal([]byte(itemsJson), items); err != nil || items.Run != agent.RunId || items.Page == nil ||
		len(items.Page.Items) != 1 || items.Page.Items[0].Name != "billing-api" {
		t.Fatalf("Items = %s, %v", itemsJson, err)
	}
	for _, query := range []string{`{}`, `{"step":"migrate","extra":1}`, `{"step":"migrate","run":"synthetic"}`} {
		if _, err := programs.Items(program.Id.String(), query); !errors.Is(err, errSidecarProgramsRequest) {
			t.Fatalf("Items(%s): %v", query, err)
		}
	}
}

// A subscription hears the status as it stands; a wake within SubscribeMinInterval of its last read waits out the
// rest before it reads again, so a burst of changes is one delivery; a wake after it reads at once; a working run's
// last active moving alone, and a read that fails, tell nothing; following every program tells each one's object on
// its own; and the Sub's close ends it and its feed.
func TestProgramsSubscribeCoalescesAtMostTwiceASecond(t *testing.T) {
	world := newTestProgramsWorld()
	program := world.program("Repo migration", "migrator")
	agent := world.measuredAgent("migrator", program.Id, sidecar.AgentStateWorking)
	programs := world.wrapper()
	waits := newTestProgramsWaits()
	nowLock := sync.Mutex{}
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	programs.after = waits.after
	programs.now = func() time.Time {
		nowLock.Lock()
		defer nowLock.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowLock.Lock()
		defer nowLock.Unlock()
		now = now.Add(d)
	}
	feedLock := sync.Mutex{}
	var feed func()
	feedEnded := make(chan struct{}, 4)
	programs.localStatusWatch = func(changed func()) (func(), error) {
		feedLock.Lock()
		defer feedLock.Unlock()
		feed = changed
		return func() { feedEnded <- struct{}{} }, nil
	}
	wake := func() {
		feedLock.Lock()
		defer feedLock.Unlock()
		feed()
	}
	settings := programs.settings
	if settings.SubscribeMinInterval != 500*time.Millisecond {
		t.Fatalf("the subscription's least interval is %v", settings.SubscribeMinInterval)
	}
	if _, err := programs.Subscribe("synthetic", newTestProgramStatusListener()); !errors.Is(err, errSidecarProgramsRequest) {
		t.Fatalf("a malformed id: %v", err)
	}
	if _, err := programs.Subscribe(program.Id.String(), nil); !errors.Is(err, errSidecarProgramsRequest) {
		t.Fatalf("no listener: %v", err)
	}
	listener := newTestProgramStatusListener()
	sub, err := programs.Subscribe(program.Id.String(), listener)
	if err != nil {
		t.Fatal(err)
	}
	if status := listener.next(t); status.Program != program.Id || status.Busy != sidecar.AgentStateWorking {
		t.Fatalf("first = %+v", status)
	}
	waits.next(t, settings.ChangeCheckInterval)

	// two changes and two wakes at once: the read waits out the least interval, then tells the latest state once
	world.measure(agent, func(member *sidecar.AgentWorkMember) { member.Busy = sidecar.AgentStateWaiting })
	wake()
	throttle := waits.next(t, settings.SubscribeMinInterval)
	listener.quiet(t, "within the least interval")
	world.measure(agent, func(member *sidecar.AgentWorkMember) {
		member.Attention = []sidecar.AgentWorkAttention{{Kind: sidecar.AgentWorkAttentionQuestion, Id: "question-1", At: member.LastActive}}
	})
	wake()
	advance(settings.SubscribeMinInterval)
	throttle.fire <- time.Time{}
	if status := listener.next(t); status.Busy != sidecar.AgentStateWaiting || status.NeedsYou != 1 {
		t.Fatalf("after the burst = %+v", status)
	}
	// the second wake stood while the read waited, so the loop wakes again at once and, within the least interval of
	// its read, waits out the rest, then reads with nothing to tell
	waits.next(t, settings.ChangeCheckInterval)
	waits.next(t, settings.SubscribeMinInterval).fire <- time.Time{}
	waits.next(t, settings.ChangeCheckInterval)
	listener.quiet(t, "the stale wake")

	// a wake past the least interval reads at once
	advance(time.Second)
	world.measure(agent, func(member *sidecar.AgentWorkMember) {
		member.Busy, member.Attention = sidecar.AgentStateWorking, nil
	})
	wake()
	if status := listener.next(t); status.Busy != sidecar.AgentStateWorking || status.NeedsYou != 0 {
		t.Fatalf("after a late wake = %+v", status)
	}
	waits.next(t, settings.ChangeCheckInterval)

	// a working run's last active moving alone is no change, and neither is a failed read
	advance(time.Second)
	world.measure(agent, func(member *sidecar.AgentWorkMember) { member.LastActive = member.LastActive.Add(time.Second) })
	wake()
	waits.next(t, settings.ChangeCheckInterval)
	listener.quiet(t, "a time-only change")
	advance(time.Second)
	world.stateLock.Lock()
	world.agentsErr = errors.New("the agents repo is away")
	world.stateLock.Unlock()
	wake()
	waits.next(t, settings.ChangeCheckInterval)
	listener.quiet(t, "a failed read")
	world.stateLock.Lock()
	world.agentsErr = nil
	world.stateLock.Unlock()

	// the Sub's close ends the subscription where it waits, and its feed
	sub.Close()
	select {
	case <-feedEnded:
	case <-time.After(testingScaled(30 * time.Second)):
		t.Fatal("the subscription did not end at its Sub's close")
	}
	listener.quiet(t, "after the close")

	// following every program tells each program's object on its own
	second := world.program("Weekly report", "entry")
	everyListener := newTestProgramStatusListener()
	every, err := programs.Subscribe("", everyListener)
	if err != nil {
		t.Fatal(err)
	}
	defer every.Close()
	seen := map[sidecar.Id]*sidecar.ProgramStatus{}
	for range 2 {
		status := everyListener.next(t)
		seen[status.Program] = status
	}
	if seen[program.Id] == nil || seen[program.Id].Busy != sidecar.AgentStateWorking || seen[second.Id] == nil ||
		seen[second.Id].Busy != sidecar.AgentStateIdle || seen[second.Id].Run != nil {
		t.Fatalf("every program = %+v", seen)
	}
	waits.next(t, settings.ChangeCheckInterval)
	advance(time.Second)
	world.measuredAgent("entry", second.Id, sidecar.AgentStateWorking)
	wake()
	if status := everyListener.next(t); status.Program != second.Id || status.Busy != sidecar.AgentStateWorking {
		t.Fatalf("the second program's change = %+v", status)
	}
	waits.next(t, settings.ChangeCheckInterval)
	everyListener.quiet(t, "the unchanged program")
}
