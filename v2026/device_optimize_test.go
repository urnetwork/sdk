package sdk

// The rules of Optimize (device_optimize.go) against a window whose exits,
// passes and clock are the test's own: nothing sleeps and nothing runs beside
// the test.

import (
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func testingOptimizeId(index int) connect.Id {
	return connect.Id{0: 1, 14: byte(index >> 8), 15: byte(index)}
}

func testingOptimizeIds(count int) []connect.Id {
	providerClientIds := []connect.Id{}
	for i := range count {
		providerClientIds = append(providerClientIds, testingOptimizeId(i+1))
	}
	return providerClientIds
}

func testingMegabits(megabits float64) int64 {
	return int64(megabits * 1000 * 1000 / 8)
}

// A provider that answered its pings and its download.
func testingOptimizeMeasured(latencyMillis float64, megabits float64) speedCheckProviderView {
	return speedCheckProviderView{
		proven: true,
		measure: providerSpeedMeasure{
			state:               ProviderSpeedStateDone,
			hasLatency:          true,
			latencyMillis:       latencyMillis,
			hasSpeed:            true,
			testedSpeed:         true,
			speedBytesPerSecond: testingMegabits(megabits),
		},
	}
}

func testingOptimizeLegacy(latencyMillis float64) speedCheckProviderView {
	return speedCheckProviderView{
		proven: true,
		measure: providerSpeedMeasure{
			state:         ProviderSpeedStateDone,
			hasLatency:    true,
			latencyMillis: latencyMillis,
			legacy:        true,
		},
	}
}

func testingOptimizeNoAnswer() speedCheckProviderView {
	return speedCheckProviderView{
		proven:  true,
		measure: providerSpeedMeasure{state: ProviderSpeedStateNoAnswer},
	}
}

func testingOptimizeUnproven(latencyMillis float64) speedCheckProviderView {
	return speedCheckProviderView{
		measure: providerSpeedMeasure{
			state:         ProviderSpeedStateWaiting,
			hasLatency:    true,
			latencyMillis: latencyMillis,
		},
	}
}

type testingOptimizeRemove struct {
	providerClientId connect.Id
	// it keeps the connections it has, as an automatic run leaves them
	retired bool
	time    time.Time
	// the exits that stay
	keptCount int
}

type testingOptimizeJoin struct {
	time             time.Time
	providerClientId connect.Id
}

// The device a core runs in. Every step checks what holds at all times: one
// run at a time, progress that never goes back, and a window that keeps an
// exit.
type testingOptimizeWorld struct {
	t        testing.TB
	settings *optimizeSettings
	core     *optimizeCore
	now      time.Time
	facts    optimizeFacts
	tapped   bool

	// what a pass measures of each provider; a fast one unless set
	views map[connect.Id]speedCheckProviderView
	// why a pass proves nothing, "" when it does
	inconclusive string
	passDuration time.Duration
	pass         *speedCheckPassView
	passEndTime  time.Time
	passes       []speedCheckPassOptions

	// joins the window joinDelay after a removal, in order
	spares    []connect.Id
	joinDelay time.Duration
	joins     []testingOptimizeJoin
	removes   []testingOptimizeRemove
	// a retired exit has connections that go on, so it stays
	busy bool

	refused      bool
	refusedTimes []time.Time
	allowCount   int
	releaseCount int
	histories    []optimizeHistory
	lines        []string
	runId        int64

	status OptimizeStatus
	// each status that differs from the one before in more than its progress
	statuses []OptimizeStatus
	// as the device notes them, whether the core steps or not
	windowTimes optimizeWindowTimes
}

func newTestingOptimizeWorld(t testing.TB, providerCount int) *testingOptimizeWorld {
	self := &testingOptimizeWorld{
		t:        t,
		settings: defaultOptimizeSettings(),
		// mid-day, so a test does not cross into the next by itself
		now:          time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC),
		views:        map[connect.Id]speedCheckProviderView{},
		passDuration: 3 * time.Second,
		joinDelay:    1 * time.Second,
		facts: optimizeFacts{
			connected:         true,
			replaceable:       true,
			window:            optimizeWindow{connectionGeneration: 1},
			filled:            true,
			providerClientIds: testingOptimizeIds(providerCount),
			minKeep:           2,
			replaceCount:      2,
			place:             "place-a",
			memoryReady:       true,
		},
	}
	self.core = newOptimizeCore(self.settings, self, optimizeHistory{})
	return self
}

func (self *testingOptimizeWorld) allow() (func(), bool) {
	if self.refused {
		self.refusedTimes = append(self.refusedTimes, self.now)
		return func() {}, false
	}
	self.allowCount += 1
	if self.releaseCount+1 < self.allowCount {
		self.t.Fatal("two runs at a time")
	}
	released := false
	return func() {
		if !released {
			released = true
			self.releaseCount += 1
		}
	}, true
}

func (self *testingOptimizeWorld) startPass(options speedCheckPassOptions) bool {
	if self.pass != nil && self.pass.running {
		return false
	}
	self.passes = append(self.passes, options)
	self.startPassOf(options)
	return true
}

func (self *testingOptimizeWorld) startPassOf(options speedCheckPassOptions) {
	self.pass = &speedCheckPassView{
		runId:     options.runId,
		running:   true,
		providers: map[connect.Id]speedCheckProviderView{},
	}
	self.passEndTime = self.now.Add(self.passDuration)
	for _, providerClientId := range options.providerClientIds {
		view, ok := self.views[providerClientId]
		if !ok {
			view = testingOptimizeMeasured(40, 50)
		}
		if options.pingOnly {
			if view.measure.state != ProviderSpeedStateNoAnswer {
				view = testingOptimizeMeasured(view.measure.latencyMillis, 0)
				view.measure.hasSpeed, view.measure.testedSpeed = false, false
			}
		} else if settings := options.downloadSettings; settings != nil && settings.Budget != nil && !settings.Budget.take(settings.ByteCount) {
			view = testingOptimizeUnproven(view.measure.latencyMillis)
		}
		self.pass.providers[providerClientId] = view
	}
}

func (self *testingOptimizeWorld) stopPass(runId int64) {
	if self.pass != nil && self.pass.running && self.pass.runId == runId {
		self.endPass(true)
	}
}

func (self *testingOptimizeWorld) endPass(stopped bool) {
	self.pass.running = false
	self.pass.stopped = stopped
	self.pass.progress = 1
	if stopped {
		for providerClientId, view := range self.pass.providers {
			view.proven = false
			self.pass.providers[providerClientId] = view
		}
	} else {
		self.pass.inconclusive = self.inconclusive
	}
}

func (self *testingOptimizeWorld) removeProvider(providerClientId connect.Id) {
	self.remove(providerClientId, false)
}

func (self *testingOptimizeWorld) retireProvider(providerClientId connect.Id) {
	self.remove(providerClientId, true)
}

func (self *testingOptimizeWorld) remove(providerClientId connect.Id, retired bool) {
	without := func(providerClientIds []connect.Id) []connect.Id {
		return slices.DeleteFunc(slices.Clone(providerClientIds), func(other connect.Id) bool {
			return other == providerClientId
		})
	}
	leaving := slices.Contains(self.facts.retiringClientIds, providerClientId)
	if retired && leaving || !leaving && !slices.Contains(self.facts.providerClientIds, providerClientId) {
		self.t.Fatal("removed a provider that is not in the window")
	}
	self.facts.providerClientIds = without(self.facts.providerClientIds)
	self.facts.retiringClientIds = without(self.facts.retiringClientIds)
	if len(self.facts.providerClientIds) == 0 {
		self.t.Fatal("removed the last exit")
	}
	// the window replaces an exit that takes no new connection at once, but at
	// its hard ceiling only once that left
	replaced := !leaving
	if retired && self.busy {
		self.facts.retiringClientIds = append(self.facts.retiringClientIds, providerClientId)
		replaced = !self.facts.replacesLate
	} else if leaving {
		replaced = self.facts.replacesLate
	}
	self.removes = append(self.removes, testingOptimizeRemove{
		providerClientId: providerClientId,
		retired:          retired,
		time:             self.now,
		keptCount:        len(self.facts.providerClientIds),
	})
	if replaced && 0 < len(self.spares) {
		self.joins = append(self.joins, testingOptimizeJoin{time: self.now.Add(self.joinDelay), providerClientId: self.spares[0]})
		self.spares = self.spares[1:]
	}
}

func (self *testingOptimizeWorld) storeHistory(history optimizeHistory) {
	self.histories = append(self.histories, history)
}

func (self *testingOptimizeWorld) log(line string) {
	self.lines = append(self.lines, line)
}

func (self *testingOptimizeWorld) spread(most time.Duration) time.Duration {
	return most / 2
}

func (self *testingOptimizeWorld) newRunId() int64 {
	self.runId += 1
	return self.runId
}

// One step, elapsed after the one before.
func (self *testingOptimizeWorld) step(elapsed time.Duration) {
	self.t.Helper()
	self.now = self.now.Add(elapsed)
	self.joins = slices.DeleteFunc(self.joins, func(join testingOptimizeJoin) bool {
		if self.now.Before(join.time) {
			return false
		}
		self.facts.providerClientIds = append(slices.Clone(self.facts.providerClientIds), join.providerClientId)
		return true
	})
	if self.pass != nil && self.pass.running {
		if self.now.Before(self.passEndTime) {
			self.pass.progress = 1 - self.passEndTime.Sub(self.now).Seconds()/self.passDuration.Seconds()
		} else {
			self.endPass(false)
		}
	}
	self.windowTimes.note(self.now, self.facts.window, len(self.facts.providerClientIds), self.settings.MinProviderCount, self.facts.filled)
	facts := self.facts
	facts.now = self.now
	facts.windowTimes = self.windowTimes
	facts.providerClientIds = slices.Clone(facts.providerClientIds)
	facts.retiringClientIds = slices.Clone(facts.retiringClientIds)
	if self.pass != nil {
		pass := *self.pass
		facts.pass = &pass
	}
	tapped := self.tapped
	self.tapped = false
	last := self.status
	self.status, _ = self.core.step(&facts, tapped)

	if self.status.Progress < 0 || 1 < self.status.Progress {
		self.t.Fatalf("progress %f", self.status.Progress)
	}
	if last.State == OptimizeStateRunning && self.status.State == OptimizeStateRunning && self.status.Progress < last.Progress &&
		!(last.Automatic && tapped) {
		self.t.Fatalf("progress went back from %f to %f", last.Progress, self.status.Progress)
	}
	if self.status.State != OptimizeStateRunning && self.status.Progress != 0 {
		self.t.Fatalf("progress %f while %s", self.status.Progress, self.status.State)
	}
	told, lastTold := self.status, last
	told.Progress, lastTold.Progress = 0, 0
	if told != lastTold {
		self.statuses = append(self.statuses, self.status)
	}
}

func (self *testingOptimizeWorld) advance(duration time.Duration) {
	self.t.Helper()
	for range int(duration / self.settings.PollInterval) {
		self.step(self.settings.PollInterval)
	}
}

func (self *testingOptimizeWorld) tap() {
	self.t.Helper()
	self.tapped = true
	self.step(self.settings.PollInterval)
}

// Steps until no run runs. Returns the result that shows, "" for none.
func (self *testingOptimizeWorld) finishRun() string {
	self.t.Helper()
	if self.status.State != OptimizeStateRunning {
		self.t.Fatalf("no run: %+v", self.status)
	}
	for range 4 * 200 {
		self.step(self.settings.PollInterval)
		if self.status.State != OptimizeStateRunning {
			return self.status.Result
		}
	}
	self.t.Fatal("the run does not end")
	return ""
}

func (self *testingOptimizeWorld) removedIds() []connect.Id {
	providerClientIds := []connect.Id{}
	for _, remove := range self.removes {
		providerClientIds = append(providerClientIds, remove.providerClientId)
	}
	return providerClientIds
}

// The runs that started, by their first pass.
func (self *testingOptimizeWorld) runCount() int {
	return self.allowCount
}

func (self *testingOptimizeWorld) requireRemoved(providerClientIds ...connect.Id) {
	self.t.Helper()
	if removed := self.removedIds(); !slices.Equal(removed, providerClientIds) {
		self.t.Fatalf("removed %v, not %v", removed, providerClientIds)
	}
}

func (self *testingOptimizeWorld) requireRuns(count int) {
	self.t.Helper()
	if self.runCount() != count {
		self.t.Fatalf("%d runs, not %d", self.runCount(), count)
	}
}

// A new window that is full tests its exits by itself, removes the slow one,
// tests the one that replaced it, says so, and is done with it.
func TestOptimizeRunsOnceForANewWindow(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.views[testingOptimizeId(3)] = testingOptimizeMeasured(40, 2)
	world.spares = []connect.Id{testingOptimizeId(11)}

	world.advance(2 * time.Second)
	if world.status.State != OptimizeStateRunning || !world.status.Automatic || world.status.CanTap ||
		world.status.TestRunId != world.passes[0].runId {
		t.Fatalf("a full window did not start: %+v", world.status)
	}
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 1 || !world.status.Automatic {
		t.Fatalf("ended with %+v", world.status)
	}
	world.requireRemoved(testingOptimizeId(3))
	if !world.removes[0].retired {
		t.Fatal("a run nobody asked for cut the exit's connections")
	}
	if len(world.passes) != 2 || !slices.Contains(world.passes[1].providerClientIds, testingOptimizeId(11)) ||
		len(world.passes[1].providerClientIds) != 2 {
		t.Fatalf("the short pass tests %v", world.passes[1:])
	}

	world.advance(2 * time.Hour)
	world.requireRuns(1)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("afterwards %+v", world.status)
	}
	if world.releaseCount != 1 {
		t.Fatal("the host's slot was not given back")
	}
}

// Nothing starts before the window is full, however long it holds one exit; a
// window that never says so is taken as it stands 20 s after its second.
func TestOptimizeWaitsForAFullWindow(t *testing.T) {
	world := newTestingOptimizeWorld(t, 1)
	world.facts.filled = false
	world.advance(10 * time.Minute)
	if world.status.State != OptimizeStateHidden {
		t.Fatalf("one exit shows %+v", world.status)
	}

	// the hold to one exit ends
	world.facts.providerClientIds = testingOptimizeIds(2)
	world.advance(3 * time.Second)
	world.requireRuns(0)
	if world.status.State != OptimizeStateWaiting || world.status.CanTap {
		t.Fatalf("a window that fills shows %+v", world.status)
	}
	world.facts.providerClientIds = testingOptimizeIds(3)
	world.facts.filled = true
	world.advance(2 * time.Second)
	world.requireRuns(1)
	if len(world.passes[0].providerClientIds) != 3 {
		t.Fatalf("tests %d exits", len(world.passes[0].providerClientIds))
	}

	world = newTestingOptimizeWorld(t, 3)
	world.facts.filled = false
	world.advance(19 * time.Second)
	world.requireRuns(0)
	world.advance(3 * time.Second)
	world.requireRuns(1)
}

// A window that loses its second exit starts its 20 s over.
func TestOptimizeCountsTheFillTimeOfAChoice(t *testing.T) {
	world := newTestingOptimizeWorld(t, 2)
	world.facts.filled = false
	world.advance(15 * time.Second)
	world.facts.providerClientIds = testingOptimizeIds(1)
	world.advance(1 * time.Second)
	world.facts.providerClientIds = testingOptimizeIds(2)
	world.advance(15 * time.Second)
	world.requireRuns(0)
	world.advance(7 * time.Second)
	world.requireRuns(1)
}

// The run waits for a quiet moment while a page loads, at most 20 s.
func TestOptimizeWaitsForAQuietMoment(t *testing.T) {
	world := newTestingOptimizeWorld(t, 4)
	for range 4 * 10 {
		world.facts.receivedByteCount += 1024 * 1024
		world.step(250 * time.Millisecond)
	}
	world.requireRuns(0)
	world.advance(2 * time.Second)
	world.requireRuns(1)

	world = newTestingOptimizeWorld(t, 4)
	for range 4 * 25 {
		world.facts.receivedByteCount += 1024 * 1024
		world.step(250 * time.Millisecond)
	}
	world.requireRuns(1)
}

// A disconnect ends the run and its pass at once, and nothing is removed
// after it.
func TestOptimizeEndsOnADisconnect(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.views[testingOptimizeId(3)] = testingOptimizeMeasured(40, 2)
	world.advance(2 * time.Second)
	world.requireRuns(1)
	world.facts.connected = false
	world.facts.providerClientIds = nil
	world.step(250 * time.Millisecond)
	if world.status.State != OptimizeStateHidden || world.pass.running || world.releaseCount != 1 {
		t.Fatalf("after a disconnect %+v, pass %+v", world.status, world.pass)
	}
	world.advance(1 * time.Minute)
	world.requireRemoved()
	world.requireRuns(1)
}

// A window that starts over during a run ends that run and has its own.
func TestOptimizeFollowsTheNewestWindow(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.advance(2 * time.Second)
	world.requireRuns(1)
	first := world.passes[0].runId

	// another place, 2 s later
	world.facts.window.connectionGeneration += 1
	world.facts.place = "place-b"
	world.facts.providerClientIds = []connect.Id{testingOptimizeId(21), testingOptimizeId(22), testingOptimizeId(23)}
	world.step(250 * time.Millisecond)
	if world.status.State == OptimizeStateRunning || world.pass.running {
		t.Fatalf("the old window's run goes on: %+v", world.status)
	}
	// the least distance of another place is waited for, and a tap is taken
	world.advance(30 * time.Second)
	world.requireRuns(1)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("while it waits %+v", world.status)
	}
	world.advance(40 * time.Second)
	world.requireRuns(2)
	if last := world.passes[len(world.passes)-1]; last.runId == first || !slices.Contains(last.providerClientIds, testingOptimizeId(21)) {
		t.Fatalf("the new window's run tests %v", last.providerClientIds)
	}
}

// The windows of one connection that start over are a new window, and an exit
// that replaces another is not.
func TestOptimizeReadsTheWindowsIdentity(t *testing.T) {
	world := newTestingOptimizeWorld(t, 4)
	world.advance(2 * time.Second)
	world.finishRun()
	world.advance(30 * time.Minute)
	world.facts.providerClientIds = []connect.Id{testingOptimizeId(1), testingOptimizeId(2), testingOptimizeId(3), testingOptimizeId(31)}
	world.advance(30 * time.Minute)
	world.requireRuns(1)

	world.facts.window.formGeneration += 1
	world.advance(5 * time.Second)
	world.requireRuns(2)
}

// The same place again within 10 min has no run of its own, nor a window of
// only exits tested within the hour, nor the 13th of a day.
func TestOptimizeKeepsItsDistance(t *testing.T) {
	world := newTestingOptimizeWorld(t, 4)
	world.advance(2 * time.Second)
	world.finishRun()

	reset := func(first int) {
		world.facts.window.formGeneration += 1
		world.facts.providerClientIds = []connect.Id{testingOptimizeId(first), testingOptimizeId(first + 1), testingOptimizeId(first + 2)}
	}
	world.advance(9 * time.Minute)
	reset(101)
	world.advance(5 * time.Minute)
	world.requireRuns(1)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("a window with no run of its own shows %+v", world.status)
	}
	// the exits of the first window, tested 14 min ago
	reset(1)
	world.advance(1 * time.Minute)
	world.requireRuns(1)
	// one of them is new
	reset(3)
	world.advance(1 * time.Minute)
	world.requireRuns(2)

	// twelve a day
	for i := range 20 {
		world.advance(11 * time.Minute)
		reset(200 + 10*i)
	}
	world.advance(1 * time.Minute)
	world.requireRuns(12)
	// and more the next day
	world.now = world.now.Add(12 * time.Hour)
	reset(901)
	world.advance(1 * time.Minute)
	world.requireRuns(13)
}

// The history outlives the process: a new core with the stored one keeps the
// distance.
func TestOptimizeKeepsItsDistanceAcrossARestart(t *testing.T) {
	world := newTestingOptimizeWorld(t, 4)
	world.advance(2 * time.Second)
	world.finishRun()
	stored := world.histories[len(world.histories)-1]
	if stored.DayCount != 1 || stored.LastPlace != "place-a" {
		t.Fatalf("stored %+v", stored)
	}

	restarted := newTestingOptimizeWorld(t, 4)
	restarted.core = newOptimizeCore(restarted.settings, restarted, stored)
	restarted.now = world.now.Add(1 * time.Minute)
	restarted.advance(5 * time.Minute)
	restarted.requireRuns(0)
}

// A test of the Advanced editor's shows as a run, and the window needs none of
// its own after it; no second pass starts beside it.
func TestOptimizeLeavesAnAdvancedTestAlone(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.views[testingOptimizeId(2)] = testingOptimizeMeasured(40, 1)
	world.startPassOf(speedCheckPassOptions{runId: 77, providerClientIds: world.facts.providerClientIds})
	world.advance(1 * time.Second)
	if world.status.State != OptimizeStateRunning || world.status.CanTap || world.status.TestRunId != 0 {
		t.Fatalf("beside an Advanced test %+v", world.status)
	}
	world.tap()
	world.advance(1 * time.Minute)
	world.requireRuns(0)
	world.requireRemoved()
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("after an Advanced test %+v", world.status)
	}
}

// A pass that is not the run's took its place: the run ends quietly.
func TestOptimizeEndsWhenItsPassIsReplaced(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.advance(2 * time.Second)
	world.requireRuns(1)
	world.endPass(true)
	world.startPassOf(speedCheckPassOptions{runId: 77, providerClientIds: world.facts.providerClientIds})
	world.advance(1 * time.Minute)
	world.requireRuns(1)
	world.requireRemoved()
	if world.releaseCount != 1 {
		t.Fatal("the run did not end")
	}
}

// The person's stop of the test ends the run with nothing said.
func TestOptimizeEndsOnAStop(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.advance(2 * time.Second)
	world.requireRuns(1)
	world.stopPass(world.passes[0].runId)
	world.step(250 * time.Millisecond)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("after a stop %+v", world.status)
	}
	world.requireRemoved()
}

// The worst goes first, two at a time, the next two only once the replacements
// of the first are in, and at most half of the tested. An exit without a speed
// has its place by its latency.
func TestOptimizeRemovesTheWorstFirst(t *testing.T) {
	world := newTestingOptimizeWorld(t, 10)
	// the median stays with the fast: 2.5, 5 and 10 times past it, and silent
	world.views[testingOptimizeId(1)] = testingOptimizeMeasured(40, 4)
	world.views[testingOptimizeId(2)] = testingOptimizeLegacy(200)
	world.views[testingOptimizeId(3)] = testingOptimizeMeasured(40, 1)
	world.views[testingOptimizeId(4)] = testingOptimizeNoAnswer()
	world.spares = []connect.Id{testingOptimizeId(11), testingOptimizeId(12), testingOptimizeId(13), testingOptimizeId(14)}
	world.advance(2 * time.Second)
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 4 {
		t.Fatalf("ended with %+v", world.status)
	}
	world.requireRemoved(testingOptimizeId(4), testingOptimizeId(3), testingOptimizeId(2), testingOptimizeId(1))
	if between := world.removes[2].time.Sub(world.removes[1].time); between < world.joinDelay {
		t.Fatalf("the next went %s after, before the replacements were in", between)
	}
	for _, remove := range world.removes {
		if remove.keptCount < 8 {
			t.Fatalf("%d exits were left", remove.keptCount)
		}
	}
}

func TestOptimizeRemovesAtMostHalf(t *testing.T) {
	world := newTestingOptimizeWorld(t, 8)
	for i := 1; i <= 6; i += 1 {
		world.views[testingOptimizeId(i)] = testingOptimizeNoAnswer()
	}
	world.spares = testingOptimizeIds(40)[20:]
	world.advance(2 * time.Second)
	world.finishRun()
	if len(world.removes) != 4 {
		t.Fatalf("removed %d of 8", len(world.removes))
	}
}

// An exit that does not serve the test stays unless its latency is over 100 ms
// and over twice the median, its own and that of the others like it counted.
func TestOptimizeJudgesAnExitWithoutASpeedByItsLatency(t *testing.T) {
	for _, window := range []struct {
		latencies []float64
		removed   []connect.Id
	}{
		{latencies: []float64{40}},
		{latencies: []float64{95}},
		{latencies: []float64{130}, removed: []connect.Id{testingOptimizeId(1)}},
		{latencies: []float64{130, 40, 110}, removed: []connect.Id{testingOptimizeId(1), testingOptimizeId(3)}},
		{latencies: []float64{130, 130, 130}},
	} {
		for _, automatic := range []bool{true, false} {
			world := newTestingOptimizeWorld(t, 5)
			for i, latencyMillis := range window.latencies {
				world.views[testingOptimizeId(i+1)] = testingOptimizeLegacy(latencyMillis)
			}
			world.spares = testingOptimizeIds(20)[10:]
			if automatic {
				world.advance(2 * time.Second)
			} else {
				world.facts.automaticOff = true
				world.step(250 * time.Millisecond)
				world.tap()
			}
			want := OptimizeResultNone
			if 0 < len(window.removed) {
				want = OptimizeResultRemoved
			}
			if result := world.finishRun(); result != want || world.status.RemovedCount != len(window.removed) {
				t.Fatalf("%v, automatic=%t: ended with %+v", window.latencies, automatic, world.status)
			}
			world.requireRemoved(window.removed...)
		}
	}
}

// Fast by itself stays, however slow it is beside the others; one figure of
// the two is not enough.
func TestOptimizeKeepsAnExitThatIsFastByItself(t *testing.T) {
	world := newTestingOptimizeWorld(t, 6)
	for i := 1; i <= 6; i += 1 {
		world.views[testingOptimizeId(i)] = testingOptimizeMeasured(20, 400)
	}
	// a fifth of the median's speed, and four times its latency
	world.views[testingOptimizeId(1)] = testingOptimizeMeasured(95, 40)
	// near and slow, far and fast
	world.views[testingOptimizeId(2)] = testingOptimizeMeasured(20, 9)
	world.views[testingOptimizeId(3)] = testingOptimizeMeasured(105, 40)
	// a tap, whose measures are the whole speeds
	world.facts.automaticOff = true
	world.step(250 * time.Millisecond)
	world.tap()
	if result := world.finishRun(); result != OptimizeResultRemoved {
		t.Fatalf("ended with %q", result)
	}
	removed := world.removedIds()
	if slices.Contains(removed, testingOptimizeId(1)) || len(removed) != 2 {
		t.Fatalf("removed %v", removed)
	}
}

// Never fewer than the connection's fewest providers, and none more once a
// replacement does not come.
func TestOptimizeKeepsTheFewest(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.facts.minKeep = 4
	world.views[testingOptimizeId(1)] = testingOptimizeNoAnswer()
	world.views[testingOptimizeId(2)] = testingOptimizeNoAnswer()
	world.advance(2 * time.Second)
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 1 {
		t.Fatalf("ended with %+v", world.status)
	}
	if len(world.removes) != 1 || world.removes[0].keptCount != 4 {
		t.Fatalf("removed %+v", world.removes)
	}
	if len(world.passes) != 1 {
		t.Fatal("a short pass with nothing to test")
	}

	// at the fewest already: nothing goes
	world = newTestingOptimizeWorld(t, 4)
	world.facts.minKeep = 4
	world.views[testingOptimizeId(1)] = testingOptimizeNoAnswer()
	world.advance(2 * time.Second)
	if result := world.finishRun(); result != OptimizeResultNone {
		t.Fatalf("ended with %q", result)
	}
	world.requireRemoved()
}

// In a window of two the slow one may go while the other is known to be fast,
// and the last one never does.
func TestOptimizeReplacesOneOfTwo(t *testing.T) {
	world := newTestingOptimizeWorld(t, 2)
	world.views[testingOptimizeId(2)] = testingOptimizeNoAnswer()
	world.spares = []connect.Id{testingOptimizeId(11)}
	world.advance(2 * time.Second)
	if result := world.finishRun(); result != OptimizeResultRemoved || len(world.facts.providerClientIds) != 2 {
		t.Fatalf("ended with %q, %d exits", result, len(world.facts.providerClientIds))
	}
	world.requireRemoved(testingOptimizeId(2))

	// its replacement does not answer either, and none follows it
	world = newTestingOptimizeWorld(t, 2)
	world.views[testingOptimizeId(2)] = testingOptimizeNoAnswer()
	world.views[testingOptimizeId(11)] = testingOptimizeNoAnswer()
	world.spares = []connect.Id{testingOptimizeId(11)}
	world.advance(2 * time.Second)
	world.finishRun()
	world.requireRemoved(testingOptimizeId(2), testingOptimizeId(11))
	world.advance(1 * time.Hour)
	if len(world.facts.providerClientIds) != 1 || len(world.passes) != 2 {
		t.Fatalf("%d exits after %d passes", len(world.facts.providerClientIds), len(world.passes))
	}

	// no replacement comes: the run waits 15 s and ends, the last one stays
	world = newTestingOptimizeWorld(t, 2)
	world.views[testingOptimizeId(2)] = testingOptimizeNoAnswer()
	world.advance(2 * time.Second)
	world.finishRun()
	if waited := world.now.Sub(world.removes[0].time); waited < 15*time.Second || 16*time.Second < waited {
		t.Fatalf("waited %s", waited)
	}
	world.requireRemoved(testingOptimizeId(2))
}

// In a window of two nothing goes while the other is not fast by itself.
func TestOptimizeKeepsBothOfTwoWithoutAGoodOne(t *testing.T) {
	for _, other := range []speedCheckProviderView{
		testingOptimizeMeasured(40, 9),
		testingOptimizeMeasured(120, 50),
		testingOptimizeUnproven(40),
		testingOptimizeLegacy(40),
	} {
		world := newTestingOptimizeWorld(t, 2)
		world.views[testingOptimizeId(1)] = other
		world.views[testingOptimizeId(2)] = testingOptimizeNoAnswer()
		world.spares = []connect.Id{testingOptimizeId(11)}
		world.advance(2 * time.Second)
		world.finishRun()
		world.requireRemoved()
	}
}

// What replaces the removed is tested once and may go; what replaces that is
// not.
func TestOptimizeTestsTheReplacementsOnce(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.views[testingOptimizeId(1)] = testingOptimizeNoAnswer()
	for i := 11; i <= 14; i += 1 {
		world.views[testingOptimizeId(i)] = testingOptimizeNoAnswer()
		world.spares = append(world.spares, testingOptimizeId(i))
	}
	world.advance(2 * time.Second)
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 2 {
		t.Fatalf("ended with %+v", world.status)
	}
	world.requireRemoved(testingOptimizeId(1), testingOptimizeId(11))
	world.advance(3 * time.Hour)
	if len(world.passes) != 2 {
		t.Fatalf("%d passes", len(world.passes))
	}
	world.requireRuns(1)
}

// A pass that proved nothing removes nothing; only a tap says so.
func TestOptimizeRemovesNothingUnproven(t *testing.T) {
	for _, inconclusive := range []string{speedInconclusiveSlowLink, speedInconclusiveMostFailed} {
		world := newTestingOptimizeWorld(t, 5)
		world.inconclusive = inconclusive
		for i := 1; i <= 5; i += 1 {
			world.views[testingOptimizeId(i)] = testingOptimizeMeasured(40*float64(i), 0.5)
		}
		world.advance(2 * time.Second)
		if result := world.finishRun(); result != "" || world.status.State != OptimizeStateReady {
			t.Fatalf("%s says %+v", inconclusive, world.status)
		}
		world.tap()
		if result := world.finishRun(); result != OptimizeResultFailed || world.status.Automatic {
			t.Fatalf("%s says %+v after a tap", inconclusive, world.status)
		}
		world.requireRemoved()
	}

	// an exit with nothing proven stays beside one that goes
	world := newTestingOptimizeWorld(t, 5)
	world.views[testingOptimizeId(1)] = testingOptimizeUnproven(900)
	world.views[testingOptimizeId(2)] = testingOptimizeNoAnswer()
	world.advance(2 * time.Second)
	world.finishRun()
	world.requireRemoved(testingOptimizeId(2))
}

// A hosted device starts nothing by itself while nobody follows it, and gets
// its run when somebody comes within a minute.
func TestOptimizeRunsAHostedDeviceOnlyForSomebody(t *testing.T) {
	world := newTestingOptimizeWorld(t, 3)
	world.facts.hosted = true
	world.advance(40 * time.Second)
	world.requireRuns(0)
	world.facts.followTime = world.now
	world.advance(2 * time.Second)
	world.requireRuns(1)
	// a run goes on when the page goes away
	world.facts.followTime = time.Time{}
	if result := world.finishRun(); result != OptimizeResultNone {
		t.Fatalf("ended with %q", result)
	}

	world = newTestingOptimizeWorld(t, 3)
	world.facts.hosted = true
	world.advance(2 * time.Minute)
	world.facts.followTime = world.now
	world.advance(1 * time.Hour)
	world.requireRuns(0)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("afterwards %+v", world.status)
	}
	world.tap()
	world.requireRuns(1)
}

// Nor does somebody who comes after ten minutes start one on a window that has
// had three exits all the while and never said that it is full.
func TestOptimizeKnowsAnOldHostedWindowThatNeverFilled(t *testing.T) {
	world := newTestingOptimizeWorld(t, 3)
	world.facts.hosted = true
	world.facts.filled = false
	// the device's goroutine rests, so the core does not step
	world.windowTimes.note(world.now, world.facts.window, 3, world.settings.MinProviderCount, false)
	world.now = world.now.Add(10 * time.Minute)
	world.facts.followTime = world.now
	world.advance(5 * time.Minute)
	world.requireRuns(0)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("afterwards %+v", world.status)
	}
	world.tap()
	world.requireRuns(1)
}

// A new window, and a choice that was lost, are timed anew.
func TestOptimizeWindowTimes(t *testing.T) {
	start := time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)
	at := func(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }
	first, second := optimizeWindow{connectionGeneration: 1}, optimizeWindow{connectionGeneration: 1, formGeneration: 1}
	times := optimizeWindowTimes{}
	for _, c := range []struct {
		seconds int
		window  optimizeWindow
		count   int
		filled  bool
		// when it counts as full, -1 for not in sight
		full int
	}{
		{seconds: 0, window: first, count: 1, full: -1},
		{seconds: 10, window: first, count: 2, full: 30},
		{seconds: 15, window: first, count: 1, full: -1},
		{seconds: 20, window: first, count: 3, full: 40},
		{seconds: 25, window: first, count: 4, filled: true, full: 25},
		{seconds: 90, window: first, count: 1, full: 25},
		{seconds: 95, window: first, count: 4, filled: true, full: 25},
		{seconds: 100, window: second, count: 1, full: -1},
		{seconds: 110, window: second, count: 3, full: 130},
		{seconds: 300, window: second, count: 4, filled: true, full: 130},
	} {
		times.note(at(c.seconds), c.window, c.count, 2, c.filled)
		want := time.Time{}
		if 0 <= c.full {
			want = at(c.full)
		}
		if got := times.fullTime(20 * time.Second); !got.Equal(want) {
			t.Fatalf("%+v: full at %v, not %v", c, got, want)
		}
	}
}

// With nobody there no run is on its way, so the first tap on a hosted device
// starts one, though its window is not full.
func TestOptimizeTakesTheFirstTapOnAHostedDevice(t *testing.T) {
	world := newTestingOptimizeWorld(t, 3)
	world.facts.hosted = true
	world.facts.filled = false
	world.tap()
	world.requireRuns(1)
	if world.status.State != OptimizeStateRunning || world.status.Automatic {
		t.Fatalf("a tap shows %+v", world.status)
	}
}

// A hosted device held to one exit for hours gets its run over the whole
// window once somebody comes and the window fills.
func TestOptimizeRunsAHeldHostedWindowWhole(t *testing.T) {
	world := newTestingOptimizeWorld(t, 1)
	world.facts.hosted = true
	world.facts.filled = false
	world.advance(10 * time.Minute)
	world.facts.followTime = world.now
	world.facts.providerClientIds = testingOptimizeIds(2)
	world.advance(3 * time.Second)
	world.requireRuns(0)
	world.facts.providerClientIds = testingOptimizeIds(3)
	world.facts.filled = true
	world.advance(5 * time.Second)
	world.requireRuns(1)
	if len(world.passes[0].providerClientIds) != 3 {
		t.Fatalf("tests %d exits", len(world.passes[0].providerClientIds))
	}
}

// The host refuses: the automatic run asks again, a little spread, and shows
// the control meanwhile. It starts once it is allowed.
func TestOptimizeAsksABusyHostAgain(t *testing.T) {
	world := newTestingOptimizeWorld(t, 3)
	world.refused = true
	world.advance(15 * time.Second)
	if len(world.refusedTimes) != 2 || world.refusedTimes[1].Sub(world.refusedTimes[0]) != 12500*time.Millisecond {
		t.Fatalf("asked at %v", world.refusedTimes)
	}
	if world.status.State != OptimizeStateReady || !world.status.CanTap || len(world.passes) != 0 {
		t.Fatalf("a refused run shows %+v", world.status)
	}
	if len(world.histories) != 0 {
		t.Fatal("a refused run counts")
	}
	world.refused = false
	world.advance(10 * time.Second)
	world.requireRuns(0)
	world.advance(3 * time.Second)
	world.requireRuns(1)
	if !world.status.Automatic {
		t.Fatalf("runs as %+v", world.status)
	}
	world.finishRun()
	world.advance(10 * time.Minute)
	world.requireRuns(1)

	// two minutes, then not by itself any more
	world = newTestingOptimizeWorld(t, 3)
	world.refused = true
	world.advance(3 * time.Minute)
	refusedCount := len(world.refusedTimes)
	if refusedCount != 10 || !slices.Equal(world.lines, []string{"skip reason=host_busy"}) {
		t.Fatalf("asked %d times and logged %q", refusedCount, world.lines)
	}
	world.refused = false
	world.advance(10 * time.Minute)
	world.requireRuns(0)

	// a new window has its own run and does not wait for the old one's turn
	world.refused = true
	world.facts.window.formGeneration += 1
	world.advance(5 * time.Second)
	world.refused = false
	world.facts.window.formGeneration += 1
	world.advance(2 * time.Second)
	world.requireRuns(1)
}

// The host refuses a tap: it says so at once, and nothing runs after it.
func TestOptimizeTakesTheHostsRefusal(t *testing.T) {
	world := newTestingOptimizeWorld(t, 3)
	world.refused = true
	world.advance(5 * time.Second)
	world.refused = false
	world.tap()
	world.requireRuns(1)
	if world.status.Automatic {
		t.Fatalf("a tap runs as %+v", world.status)
	}
	world.finishRun()
	world.advance(10 * time.Minute)
	world.requireRuns(1)

	world = newTestingOptimizeWorld(t, 3)
	world.refused = true
	world.advance(5 * time.Second)
	world.tap()
	if world.status.State != OptimizeStateDone || world.status.Result != OptimizeResultFailed || len(world.passes) != 0 {
		t.Fatalf("a refused tap shows %+v", world.status)
	}
	world.refused = false
	world.advance(10 * time.Minute)
	world.requireRuns(0)
	if world.status.State != OptimizeStateReady {
		t.Fatalf("afterwards %+v", world.status)
	}
}

// Memory holds the automatic run back and ends one that runs. A tap is taken,
// and its run goes to its end while the brake is engaged.
func TestOptimizeMindsTheMemory(t *testing.T) {
	world := newTestingOptimizeWorld(t, 4)
	world.facts.memoryReady = false
	world.advance(1 * time.Minute)
	world.requireRuns(0)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("while memory is short %+v", world.status)
	}
	world.facts.memoryReady = true
	world.advance(2 * time.Second)
	world.requireRuns(1)
	world.facts.memoryOver = true
	world.step(250 * time.Millisecond)
	if world.pass.running || world.status.State != OptimizeStateReady {
		t.Fatalf("over its memory %+v", world.status)
	}

	// two minutes, then not by itself any more
	world = newTestingOptimizeWorld(t, 4)
	world.facts.memoryReady = false
	world.advance(3 * time.Minute)
	world.facts.memoryReady = true
	world.advance(1 * time.Minute)
	world.requireRuns(0)
	if !slices.Equal(world.lines, []string{"skip reason=memory"}) {
		t.Fatalf("logged %q", world.lines)
	}
	world.facts.memoryReady = false
	world.facts.memoryOver = true
	world.tap()
	world.requireRuns(1)
	if result := world.finishRun(); result != OptimizeResultNone || world.status.Automatic {
		t.Fatalf("a tap while memory is short ends as %+v", world.status)
	}
}

// A tap's run with two slow exits, short of memory as on a phone: one removal
// at a time. Returns once the first of them was removed and replaced.
func testingOptimizeShortOfMemory(t *testing.T) *testingOptimizeWorld {
	t.Helper()
	world := newTestingOptimizeWorld(t, 6)
	world.facts.automaticOff = true
	world.facts.replaceCount = optimizeReplaceCountLow
	world.facts.memoryOver = true
	world.views[testingOptimizeId(2)] = testingOptimizeMeasured(40, 1)
	world.views[testingOptimizeId(3)] = testingOptimizeMeasured(40, 2)
	world.spares = []connect.Id{testingOptimizeId(11), testingOptimizeId(12)}
	world.advance(1 * time.Second)
	world.tap()
	for range 40 {
		if 0 < len(world.removes) {
			break
		}
		world.step(world.settings.PollInterval)
	}
	world.requireRemoved(testingOptimizeId(2))
	return world
}

// Only the short pass's downloads are small: the replacement is compared with
// what the whole ones read before, and stays.
func TestOptimizeKeepsAReplacementMeasuredWithASmallDownload(t *testing.T) {
	world := newTestingOptimizeWorld(t, 6)
	world.facts.automaticOff = true
	for _, providerClientId := range testingOptimizeIds(6) {
		world.views[providerClientId] = testingOptimizeMeasured(150, 100)
	}
	world.views[testingOptimizeId(2)] = testingOptimizeNoAnswer()
	world.views[testingOptimizeId(11)] = testingOptimizeMeasured(150, 12)
	world.spares = []connect.Id{testingOptimizeId(11), testingOptimizeId(12)}
	world.advance(1 * time.Second)
	world.tap()
	for range 80 {
		if len(world.passes) == 2 {
			break
		}
		world.step(world.settings.PollInterval)
	}
	if len(world.passes) != 2 || !slices.Contains(world.passes[1].providerClientIds, testingOptimizeId(11)) {
		t.Fatalf("no short pass over the replacement: %+v", world.passes)
	}
	world.pass.maxBytesPerSecond = optimizeFastBytesPerSecond
	if result := world.finishRun(); result != OptimizeResultRemoved {
		t.Fatalf("ends with %+v", world.status)
	}
	world.requireRemoved(testingOptimizeId(2))
}

// At the mark nothing more is removed or tested. The run goes on once memory
// has fallen.
func TestOptimizeWaitsForMemoryBetweenItsSteps(t *testing.T) {
	world := testingOptimizeShortOfMemory(t)
	world.facts.memoryFull = true
	world.advance(30 * time.Second)
	world.requireRemoved(testingOptimizeId(2))
	if world.status.State != OptimizeStateRunning || len(world.passes) != 1 {
		t.Fatalf("at the mark %+v after %d passes", world.status, len(world.passes))
	}
	world.facts.memoryFull = false
	world.step(world.settings.PollInterval)
	world.requireRemoved(testingOptimizeId(2), testingOptimizeId(3))
	// the replacements' test is a step too
	world.facts.memoryFull = true
	world.advance(20 * time.Second)
	if world.status.State != OptimizeStateRunning || len(world.passes) != 1 {
		t.Fatalf("before the short pass %+v after %d passes", world.status, len(world.passes))
	}
	world.facts.memoryFull = false
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 2 || len(world.passes) != 2 {
		t.Fatalf("ended with %+v after %d passes", world.status, len(world.passes))
	}
}

// Memory that does not fall ends the run in its time, with what it did until
// then: at the mark nothing more is removed or tested.
func TestOptimizeEndsWithWhatItMeasuredShortOfMemory(t *testing.T) {
	world := testingOptimizeShortOfMemory(t)
	start := world.now
	world.facts.memoryFull = true
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 1 || world.status.Automatic {
		t.Fatalf("ended with %+v", world.status)
	}
	world.requireRemoved(testingOptimizeId(2))
	if elapsed := world.now.Sub(start); elapsed < 90*time.Second || world.settings.TapTimeout < elapsed || len(world.passes) != 1 {
		t.Fatalf("ended after %s and %d passes", elapsed, len(world.passes))
	}

	// a pass that memory ended with only some exits measured, or none, after
	// the time for steps: the worst one goes only below the mark
	for _, c := range []struct {
		measuredCount int
		memoryFull    bool
		result        string
		removed       []connect.Id
	}{
		{measuredCount: 3, memoryFull: false, result: OptimizeResultRemoved, removed: []connect.Id{testingOptimizeId(2)}},
		{measuredCount: 3, memoryFull: true, result: OptimizeResultFailed},
		{measuredCount: 1, memoryFull: true, result: OptimizeResultNone},
		{measuredCount: 0, memoryFull: true, result: OptimizeResultFailed},
	} {
		world = newTestingOptimizeWorld(t, 5)
		world.facts.automaticOff = true
		world.facts.memoryOver, world.facts.memoryFull = true, c.memoryFull
		world.passDuration = 106 * time.Second
		for i, providerClientId := range testingOptimizeIds(5) {
			switch {
			case c.measuredCount <= i:
				world.views[providerClientId] = testingOptimizeUnproven(40)
			case i == 1:
				world.views[providerClientId] = testingOptimizeMeasured(40, 1)
			}
		}
		world.advance(1 * time.Second)
		world.tap()
		if result := world.finishRun(); result != c.result || world.status.RemovedCount != len(c.removed) || len(world.passes) != 1 {
			t.Fatalf("%+v: ended with %+v after %d passes", c, world.status, len(world.passes))
		}
		world.requireRemoved(c.removed...)
	}
}

func TestOptimizeMemoryAllows(t *testing.T) {
	const mib = ByteCount(1024 * 1024)
	for _, c := range []struct {
		state     memoryBrakeState
		footprint ByteCount
		startup   bool
		ready     bool
		over      bool
		full      bool
	}{
		{state: memoryBrakeReleased, footprint: 30 * mib, ready: true},
		{state: memoryBrakeReleased, footprint: 36 * mib, ready: true},
		{state: memoryBrakeReleased, footprint: 37 * mib},
		{state: memoryBrakeReleased, footprint: 30 * mib, startup: true},
		{state: memoryBrakeReleased, ready: true},
		{state: memoryBrakeEngaged, footprint: 30 * mib, over: true},
		{state: memoryBrakeEngaged, footprint: 46*mib - 1, over: true},
		{state: memoryBrakeEngaged, footprint: 46 * mib, over: true, full: true},
	} {
		if ready, over, full := optimizeMemoryAllows(c.state, c.footprint, c.startup); ready != c.ready || over != c.over || full != c.full {
			t.Fatalf("%+v: %t %t %t", c, ready, over, full)
		}
	}
}

// A tap runs at any time, tests in full, and keeps what it removes out for the
// day. One during a run does nothing.
func TestOptimizeTakesATap(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.advance(2 * time.Second)
	world.finishRun()
	world.advance(10 * time.Second)

	world.views[testingOptimizeId(4)] = testingOptimizeNoAnswer()
	world.tap()
	if world.status.State != OptimizeStateRunning || world.status.Automatic {
		t.Fatalf("a tap shows %+v", world.status)
	}
	pass := world.passes[len(world.passes)-1]
	if pass.downloadSettings.ByteCount != defaultSpeedDownloadSettings().ByteCount || pass.downloadSettings.Budget != nil || pass.pingOnly {
		t.Fatalf("a tap downloads %+v", pass.downloadSettings)
	}
	passCount := len(world.passes)
	world.tap()
	world.tap()
	if len(world.passes) != passCount {
		t.Fatal("a tap during a run started another")
	}
	if result := world.finishRun(); result != OptimizeResultRemoved {
		t.Fatalf("ended with %q", result)
	}
	world.requireRemoved(testingOptimizeId(4))
	if world.removes[0].retired {
		t.Fatal("the provider stays with its connections, and may come back today")
	}
	if day := world.histories[len(world.histories)-1]; day.DayCount != 1 {
		t.Fatalf("a tap counts as a run by itself: %+v", day)
	}
}

// A tap removes the exits that the automatic run left to their connections,
// once its test proved anything. Their replacements came long before, so it
// waits for none.
func TestOptimizeRemovesALeavingExitOnATap(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.busy = true
	world.views[testingOptimizeId(3)] = testingOptimizeMeasured(40, 2)
	world.spares = []connect.Id{testingOptimizeId(11)}
	world.advance(2 * time.Second)
	world.finishRun()
	world.advance(10 * time.Second)
	world.requireRemoved(testingOptimizeId(3))

	world.inconclusive = "most_failed"
	world.tap()
	if result := world.finishRun(); result != OptimizeResultFailed {
		t.Fatalf("a test that proved nothing ended with %q", result)
	}
	world.advance(10 * time.Second)
	world.requireRemoved(testingOptimizeId(3))

	world.inconclusive = ""
	passCount := len(world.passes)
	world.tap()
	startTime := world.now
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 1 {
		t.Fatalf("ended with %+v", world.status)
	}
	world.requireRemoved(testingOptimizeId(3), testingOptimizeId(3))
	if world.removes[1].retired || len(world.facts.retiringClientIds) != 0 {
		t.Fatal("the leaving exit kept its connections")
	}
	if len(world.passes) != passCount+1 || slices.Contains(world.passes[passCount].providerClientIds, testingOptimizeId(3)) {
		t.Fatalf("the tap tested %v", world.passes[passCount:])
	}
	if elapsed := world.now.Sub(startTime); world.passDuration+world.settings.PollInterval < elapsed {
		t.Fatalf("waited until %s for a replacement that came before", elapsed)
	}
}

// In a window at its hard ceiling a tap makes room for the replacements of the
// exits that are leaving, and tests them, before any other exit goes. One exit
// beside a leaving one is enough to tap.
func TestOptimizeReplacesALeavingExitOnATap(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.busy = true
	world.facts.replacesLate = true
	world.facts.replaceCount = 1
	for _, index := range []int{1, 2} {
		world.views[testingOptimizeId(index)] = testingOptimizeMeasured(40, 1)
	}
	world.spares = testingOptimizeIds(20)[10:]
	world.advance(2 * time.Second)
	world.finishRun()
	world.advance(10 * time.Second)
	if len(world.facts.providerClientIds) != 3 || len(world.facts.retiringClientIds) != 2 {
		t.Fatalf("the automatic run left %+v", world.facts)
	}

	world.views[testingOptimizeId(5)] = testingOptimizeMeasured(40, 2)
	passCount := len(world.passes)
	world.tap()
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 3 {
		t.Fatalf("ended with %+v", world.status)
	}
	removes := world.removes[2:]
	if len(removes) != 3 || removes[2].providerClientId != testingOptimizeId(5) || removes[2].keptCount != 4 {
		t.Fatalf("the slow exit went before the replacements came: %+v", removes)
	}
	if len(world.passes) != passCount+2 || len(world.passes[passCount].providerClientIds) != 3 ||
		len(world.passes[passCount+1].providerClientIds) != 4 {
		t.Fatalf("the tap tested %v", world.passes[passCount:])
	}

	// a window of two
	world = newTestingOptimizeWorld(t, 2)
	world.busy = true
	world.facts.replacesLate = true
	world.views[testingOptimizeId(1)] = testingOptimizeMeasured(40, 1)
	world.advance(2 * time.Second)
	world.finishRun()
	world.advance(10 * time.Second)
	if !world.status.CanTap || len(world.facts.providerClientIds) != 1 {
		t.Fatalf("one exit beside a leaving one: %+v", world.status)
	}
	world.spares = testingOptimizeIds(20)[10:]
	world.tap()
	if result := world.finishRun(); result != OptimizeResultRemoved || len(world.facts.providerClientIds) != 2 {
		t.Fatalf("ended with %q and %d exits", result, len(world.facts.providerClientIds))
	}
}

// The exits by what they take: a leaving one apart, one that ended or that the
// provider list does not show not at all. With one window in use the other's
// take nothing, so two that are in use never read as more than the fewest.
func TestOptimizeReadsTheExits(t *testing.T) {
	ids := testingOptimizeIds(6)
	exits := []*connect.ExitInfo{
		{ProviderClientId: ids[0], WindowType: connect.WindowTypeQuality},
		{ProviderClientId: ids[0], WindowType: connect.WindowTypeSpeed},
		{ProviderClientId: ids[1], WindowType: connect.WindowTypeQuality, Retiring: true},
		{ProviderClientId: ids[2], WindowType: connect.WindowTypeQuality, Retiring: true, Done: true},
		{ProviderClientId: ids[3], WindowType: connect.WindowTypeLimited},
		{ProviderClientId: ids[4], WindowType: connect.WindowTypeSpeed},
		{ProviderClientId: ids[5], WindowType: connect.WindowTypeQuality},
		nil,
	}
	locations := []*ConnectedProviderLocation{}
	for _, id := range ids[:5] {
		locations = append(locations, &ConnectedProviderLocation{ClientId: newId(id)})
	}
	for windowType, want := range map[connect.WindowType][2][]connect.Id{
		connect.WindowTypeAuto:    {{ids[0], ids[4]}, {ids[1]}},
		connect.WindowTypeQuality: {{ids[0]}, {ids[1]}},
		connect.WindowTypeSpeed:   {{ids[0], ids[4]}, nil},
	} {
		providerClientIds, retiringClientIds := optimizeProviderClientIds(exits, locations, windowType)
		if !slices.Equal(providerClientIds, want[0]) || !slices.Equal(retiringClientIds, want[1]) {
			t.Errorf("window type %v: read %v and leaving %v", windowType, providerClientIds, retiringClientIds)
		}
	}
}

// Where a retired exit's replacement comes only once the exit may leave, the
// automatic run does not wait for it: all go together, within the same limits,
// and the run ends. A tap frees the slots at once, and goes on as elsewhere.
func TestOptimizeDoesNotWaitForALateReplacement(t *testing.T) {
	newWorld := func() *testingOptimizeWorld {
		world := newTestingOptimizeWorld(t, 6)
		world.facts.replacesLate = true
		world.facts.replaceCount = 1
		for i := 1; i <= 4; i += 1 {
			world.views[testingOptimizeId(i)] = testingOptimizeNoAnswer()
		}
		world.spares = testingOptimizeIds(20)[10:]
		return world
	}
	world := newWorld()
	world.joinDelay = 2 * time.Minute
	world.advance(2 * time.Second)
	if result := world.finishRun(); result != OptimizeResultRemoved || world.status.RemovedCount != 3 {
		t.Fatalf("ended with %+v", world.status)
	}
	for _, remove := range world.removes {
		if !remove.retired || remove.time != world.removes[0].time {
			t.Fatalf("removed %+v", world.removes)
		}
	}
	if waited := world.now.Sub(world.removes[0].time); waited != 0 || len(world.passes) != 1 {
		t.Fatalf("ended %s after, with %d passes", waited, len(world.passes))
	}

	world = newWorld()
	world.facts.automaticOff = true
	world.step(250 * time.Millisecond)
	world.tap()
	world.finishRun()
	if len(world.removes) != 3 || world.removes[0].retired || world.removes[1].time.Sub(world.removes[0].time) < world.joinDelay {
		t.Fatalf("a tap removed %+v", world.removes)
	}
	if len(world.passes) != 2 {
		t.Fatalf("a tap ran %d passes", len(world.passes))
	}
}

// Turned off, no run starts by itself, one that goes on ends, and a tap works.
// Turned on again, the window has its run.
func TestOptimizeRunsNothingByItselfWhenTurnedOff(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.facts.automaticOff = true
	world.advance(10 * time.Minute)
	world.requireRuns(0)
	if world.status.State != OptimizeStateReady || !world.status.CanTap {
		t.Fatalf("shows %+v", world.status)
	}
	world.tap()
	world.requireRuns(1)
	if world.status.State != OptimizeStateRunning || world.status.Automatic {
		t.Fatalf("a tap shows %+v", world.status)
	}
	world.finishRun()
	world.advance(10 * time.Second)

	// the tap was the window's run
	world.facts.automaticOff = false
	world.advance(10 * time.Minute)
	world.requireRuns(1)

	world.facts.window.formGeneration += 1
	world.facts.providerClientIds = testingOptimizeIds(25)[20:]
	world.facts.automaticOff = true
	world.advance(1 * time.Minute)
	world.requireRuns(1)
	world.facts.automaticOff = false
	world.advance(2 * time.Second)
	world.requireRuns(2)
	if !world.status.Automatic {
		t.Fatalf("on again %+v", world.status)
	}
	world.facts.automaticOff = true
	world.step(250 * time.Millisecond)
	if world.status.State != OptimizeStateReady || world.pass.running {
		t.Fatalf("the run went on: %+v", world.status)
	}
	world.requireRemoved()
}

// No balance: nothing shows, runs or goes.
func TestOptimizeHidesWithoutABalance(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	world.advance(2 * time.Second)
	world.requireRuns(1)
	world.facts.insufficientBalance = true
	world.step(250 * time.Millisecond)
	if world.status.State != OptimizeStateHidden || world.pass.running {
		t.Fatalf("without a balance %+v", world.status)
	}
	world.requireRemoved()
}

// One chosen provider, or a window of one: nothing to optimize.
func TestOptimizeHidesWithoutAChoice(t *testing.T) {
	world := newTestingOptimizeWorld(t, 3)
	world.facts.replaceable = false
	world.advance(1 * time.Minute)
	world.tap()
	world.requireRuns(0)
	if world.status.State != OptimizeStateHidden || world.status.CanTap {
		t.Fatalf("shows %+v", world.status)
	}
}

// A run of twelve exits and their replacements stays within its 10 MiB, and a
// day's twelve runs within the day's 50. Out of data, a run asks for pings and
// removes only what does not answer.
func TestOptimizeBoundsTheAutomaticData(t *testing.T) {
	world := newTestingOptimizeWorld(t, 0)
	var dayByteCount, runByteCount ByteCount
	passCount := 0
	pingOnlyRuns := 0
	for run := range 12 {
		base := 100 * (run + 1)
		world.facts.window.formGeneration += 1
		world.facts.providerClientIds = nil
		for i := range 12 {
			providerClientId := testingOptimizeId(base + i)
			world.facts.providerClientIds = append(world.facts.providerClientIds, providerClientId)
			if i < 5 {
				world.views[providerClientId] = testingOptimizeMeasured(40, 1)
			}
		}
		world.views[testingOptimizeId(base+5)] = testingOptimizeNoAnswer()
		world.spares = nil
		for i := range 12 {
			world.spares = append(world.spares, testingOptimizeId(base+20+i))
		}
		removedCount := len(world.removes)
		world.advance(2 * time.Second)
		world.requireRuns(run + 1)
		world.finishRun()
		removed := world.removedIds()[removedCount:]

		runByteCount = 0
		pingOnly := false
		for _, pass := range world.passes[passCount:] {
			pingOnly = pingOnly || pass.pingOnly
			if pass.downloadSettings.Budget != nil {
				// the passes of a run share one budget
				runByteCount = pass.downloadSettings.Budget.used
			}
		}
		passCount = len(world.passes)
		if 10*1024*1024 < runByteCount {
			t.Fatalf("run %d used %d", run, runByteCount)
		}
		dayByteCount += runByteCount
		if pingOnly {
			pingOnlyRuns += 1
			if runByteCount != 0 {
				t.Fatalf("a run of pings used %d", runByteCount)
			}
			if !slices.Equal(removed, []connect.Id{testingOptimizeId(base + 5)}) {
				t.Fatalf("a run of pings removed %v", removed)
			}
		} else if len(removed) != 6 {
			t.Fatalf("run %d removed %d", run, len(removed))
		}
		if stored := world.histories[len(world.histories)-1]; stored.DayByteCount != dayByteCount {
			t.Fatalf("the day counts %d, not %d", stored.DayByteCount, dayByteCount)
		}
		world.advance(11 * time.Minute)
	}
	if 50*1024*1024 < dayByteCount || dayByteCount < 40*1024*1024 {
		t.Fatalf("the day used %d", dayByteCount)
	}
	if pingOnlyRuns == 0 {
		t.Fatal("the day never ran out of data")
	}

	// a tap tests in full all the same
	world.tap()
	if pass := world.passes[len(world.passes)-1]; pass.pingOnly || pass.downloadSettings.Budget != nil {
		t.Fatalf("a tap after the day's data asks %+v", pass)
	}
	world.finishRun()

	// and the next day has its own
	world.now = world.now.Add(24 * time.Hour)
	world.facts.window.formGeneration += 1
	world.advance(5 * time.Second)
	if pass := world.passes[len(world.passes)-1]; world.runCount() != 14 || pass.pingOnly {
		t.Fatalf("%d runs, the last %+v", world.runCount(), pass)
	}
}

// A run that is cut off counts with all it might have used until it is known,
// so a process that dies in the middle has not got it back.
func TestOptimizeCountsTheDataOfARunThatWasCutOff(t *testing.T) {
	world := newTestingOptimizeWorld(t, 4)
	world.advance(2 * time.Second)
	world.requireRuns(1)
	if stored := world.histories[len(world.histories)-1]; stored.DayByteCount != optimizeAutomaticRunByteCount {
		t.Fatalf("a run that runs counts %d", stored.DayByteCount)
	}
	budget := world.passes[0].downloadSettings.Budget
	world.facts.connected = false
	world.step(250 * time.Millisecond)
	if stored := world.histories[len(world.histories)-1]; stored.DayByteCount != 4*speedDownloadCost(optimizeAutomaticExitByteCount) {
		t.Fatalf("an ended run counts %d", stored.DayByteCount)
	}
	if budget.take(1) {
		t.Fatal("a pass that ends takes more")
	}
}

// Speeds over 10 Mbit/s are all as good in an automatic run, whose downloads
// end there; a tap tells them apart.
func TestOptimizeJudgesAnAutomaticRunByWhatItCanSee(t *testing.T) {
	world := newTestingOptimizeWorld(t, 5)
	for i := 1; i <= 5; i += 1 {
		// not near enough to stay by itself
		world.views[testingOptimizeId(i)] = testingOptimizeMeasured(120, 60)
	}
	world.views[testingOptimizeId(1)] = testingOptimizeMeasured(120, 12)
	world.advance(2 * time.Second)
	if result := world.finishRun(); result != OptimizeResultNone {
		t.Fatalf("ended with %q", result)
	}
	world.advance(10 * time.Second)
	world.tap()
	world.finishRun()
	world.requireRemoved(testingOptimizeId(1))
}
