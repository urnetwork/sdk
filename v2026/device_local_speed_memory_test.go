package sdk

// The small steps of a pass beside a memory limit
// (device_local_speed_memory.go): what each asks for, that none starts while
// there is no memory for it, and what a pass says that memory cut short.

import (
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The bytes each download asked for so far.
func (self *testingSpeedNet) asked() []int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.askedByteCounts)
}

func (self *testingSpeedNet) history() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.events)
}

// A tap's pass over five exits, the last of which is far and does not support
// the test, with a minute for its steps. Must run in a bubble.
func testingMemoryPass(t *testing.T, memory func(speedNet *testingSpeedNet) speedStepMemory) (*testingSpeedNet, *speedCheckPassView) {
	t.Helper()
	return testingMemoryPassWith(t, memory, func(speedNet *testingSpeedNet) {})
}

func testingMemoryPassWith(t *testing.T, memory func(speedNet *testingSpeedNet) speedStepMemory, set func(speedNet *testingSpeedNet)) (*testingSpeedNet, *speedCheckPassView) {
	t.Helper()
	exits := []*testingSpeedExitModel{
		{roundTrip: 10 * time.Millisecond, bitsPerSecond: 100e6},
		{roundTrip: 20 * time.Millisecond, bitsPerSecond: 1e6},
		{roundTrip: 30 * time.Millisecond, bitsPerSecond: 50e6},
		{roundTrip: 40 * time.Millisecond, bitsPerSecond: 50e6},
		{roundTrip: 120 * time.Millisecond, bitsPerSecond: 50e6, refusedCount: 9},
	}
	speedNet := newTestingSpeedNet(t, 300e6, 5*time.Millisecond, exits...)
	set(speedNet)
	settings := defaultOptimizeSettings()
	view := speedNet.pass(speedCheckPassOptions{
		runId:            1,
		downloadSettings: settings.TapDownloadSettings,
		gate: &speedStepGate{
			memory:              func() speedStepMemory { return memory(speedNet) },
			lowDownloadSettings: settings.AutomaticDownloadSettings,
			lowPingSettings:     settings.StepGateSettings.LowPingSettings,
			pollInterval:        settings.PollInterval,
			limitTime:           time.Now().Add(time.Minute),
			endTime:             time.Now().Add(73 * time.Second),
		},
	})
	return speedNet, view
}

func testingProvenIds(view *speedCheckPassView) []connect.Id {
	providerClientIds := []connect.Id{}
	for providerClientId, provider := range view.providers {
		if provider.proven {
			providerClientIds = append(providerClientIds, providerClientId)
		}
	}
	slices.SortFunc(providerClientIds, connect.Id.Cmp)
	return providerClientIds
}

// With the brake engaged a pass goes to its end: small downloads, one exit
// pinged at a time, and the second try between its two rounds of pings instead
// of beside them. It says of each exit what a whole pass says.
func TestSpeedProofTakesSmallStepsWhileMemoryIsLow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		speedNet, view := testingMemoryPass(t, func(*testingSpeedNet) speedStepMemory { return speedStepMemory{low: true} })
		if proven := testingProvenIds(view); view.inconclusive != "" || len(proven) != 5 {
			t.Fatalf("proved %v, %q", proven, view.inconclusive)
		}
		if verdict := testingAutomaticVerdict(view); !slices.Equal(verdict, []connect.Id{testingOptimizeId(2), testingOptimizeId(5)}) {
			t.Fatalf("would remove %v", verdict)
		}
		want := []string{"ping", "dial 1", "dial 2", "dial 3", "dial 4", "dial 5", "ping", "dial 5", "ping"}
		if events := speedNet.history(); !slices.Equal(events, want) {
			t.Fatalf("went %v", events)
		}
		// the first round is the test's own
		if !slices.Equal(speedNet.pingConcurrency[1:], []int{1, 1}) {
			t.Fatalf("pings %v exits at once", speedNet.pingConcurrency)
		}
		if asked := speedNet.asked(); len(asked) != 4 || slices.ContainsFunc(asked, func(byteCount int64) bool { return byteCount != optimizeAutomaticExitByteCount }) {
			t.Fatalf("asked for %v", asked)
		}
	})
}

// The brake engages for one download only, and the tap's run never sees it.
// That exit's small download reads a fraction of what the whole ones read of
// exits that are no faster, and it stays.
func TestOptimizeKeepsAnExitMeasuredWithASmallDownload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		speedNet, view := testingMemoryPassWith(t,
			func(speedNet *testingSpeedNet) speedStepMemory {
				return speedStepMemory{low: len(speedNet.asked()) == 4}
			},
			func(speedNet *testingSpeedNet) {
				for i, roundTripMillis := range []int{100, 105, 110, 115, 150} {
					exit := speedNet.exits[i]
					exit.roundTrip = time.Duration(roundTripMillis) * time.Millisecond
					exit.bitsPerSecond = 100e6
					exit.refusedCount = 0
				}
			})
		whole := defaultSpeedDownloadSettings().ByteCount
		if asked := speedNet.asked(); !slices.Equal(asked, []int64{whole, whole, whole, whole, optimizeAutomaticExitByteCount}) {
			t.Fatalf("asked for %v", asked)
		}
		small := testingOptimizeId(5)
		for providerClientId, provider := range view.providers {
			if !provider.proven || providerClientId != small &&
				provider.measure.speedBytesPerSecond <= 2*view.providers[small].measure.speedBytesPerSecond {
				t.Fatalf("reads %+v beside %+v", provider, view.providers[small])
			}
		}

		world := newTestingOptimizeWorld(t, 5)
		world.facts.automaticOff = true
		world.views = view.providers
		world.spares = []connect.Id{testingOptimizeId(11)}
		world.advance(1 * time.Second)
		world.tap()
		world.pass.maxBytesPerSecond = view.maxBytesPerSecond
		if result := world.finishRun(); result != OptimizeResultNone {
			t.Fatalf("ends with %+v", world.status)
		}
		world.requireRemoved()
	})
}

// At the mark no further step starts, however long it takes. The pass goes on
// where it was once memory has fallen, with whole downloads when the brake has
// released.
func TestSpeedProofWaitsForMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fallen atomic.Bool
		var waiting atomic.Pointer[testingSpeedNet]
		start := time.Now()
		time.AfterFunc(30*time.Second, func() {
			if history := waiting.Load().history(); !slices.Equal(history, []string{"ping", "dial 1", "dial 2"}) {
				t.Errorf("at the mark it went %v", history)
			}
			fallen.Store(true)
		})
		speedNet, view := testingMemoryPass(t, func(speedNet *testingSpeedNet) speedStepMemory {
			waiting.Store(speedNet)
			full := 2 <= len(speedNet.asked()) && !fallen.Load()
			return speedStepMemory{low: full || !fallen.Load(), full: full}
		})
		if elapsed := time.Since(start); elapsed < 30*time.Second || 31*time.Second < elapsed {
			t.Fatalf("went on after %s", elapsed)
		}
		if proven := testingProvenIds(view); view.inconclusive != "" || len(proven) != 5 {
			t.Fatalf("proved %v, %q", proven, view.inconclusive)
		}
		whole := defaultSpeedDownloadSettings().ByteCount
		if asked := speedNet.asked(); !slices.Equal(asked, []int64{optimizeAutomaticExitByteCount, optimizeAutomaticExitByteCount, whole, whole}) {
			t.Fatalf("asked for %v", asked)
		}
	})
}

// Memory that does not fall ends the pass in its time, with what it measured;
// with nothing measured, it proved nothing.
func TestSpeedProofEndsWithWhatMemoryLeftIt(t *testing.T) {
	for _, measuredCount := range []int{3, 0} {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			speedNet, view := testingMemoryPass(t, func(speedNet *testingSpeedNet) speedStepMemory {
				return speedStepMemory{low: true, full: measuredCount <= len(speedNet.asked())}
			})
			if elapsed := time.Since(start); elapsed != time.Minute {
				t.Fatalf("ended after %s", elapsed)
			}
			if len(speedNet.asked()) != measuredCount || view.running || view.stopped {
				t.Fatalf("%d downloads, %+v", len(speedNet.asked()), view)
			}
			if measuredCount == 0 {
				if view.inconclusive == "" || len(testingProvenIds(view)) != 0 {
					t.Fatalf("with nothing measured %+v", view)
				}
				return
			}
			if proven := testingProvenIds(view); view.inconclusive != "" || !slices.Equal(proven, testingOptimizeIds(3)) {
				t.Fatalf("proved %v, %q", proven, view.inconclusive)
			}
			if verdict := testingAutomaticVerdict(view); !slices.Equal(verdict, []connect.Id{testingOptimizeId(2)}) {
				t.Fatalf("would remove %v", verdict)
			}
		})
	}
}

// A second try that memory does not allow proves nothing of its exit.
func TestSpeedProofLeavesASecondTryWithoutMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, view := testingMemoryPass(t, func(speedNet *testingSpeedNet) speedStepMemory {
			history := speedNet.history()
			return speedStepMemory{low: true, full: slices.Contains(history, "dial 5") && 2 <= testingCount(history, "ping")}
		})
		if proven := testingProvenIds(view); view.inconclusive != "" || !slices.Equal(proven, testingOptimizeIds(4)) {
			t.Fatalf("proved %v, %q", proven, view.inconclusive)
		}
	})
}

// The last round of pings is given up at the pass's end. What it did not reach
// is not called silent, and the measured exits count.
func TestSpeedProofGivesUpItsLastPings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		speedNet, view := testingMemoryPassWith(t,
			func(speedNet *testingSpeedNet) speedStepMemory {
				// an exit that answers no ping is connected to only then
				secondTry := slices.Contains(speedNet.history(), "dial 5")
				return speedStepMemory{low: true, full: secondTry && time.Since(start) < 59*time.Second}
			},
			func(speedNet *testingSpeedNet) {
				speedNet.exits[4].silent = true
				speedNet.silentDuration = 18 * time.Second
			})
		if elapsed := time.Since(start); elapsed != 73*time.Second {
			t.Fatalf("ended after %s", elapsed)
		}
		if count := testingCount(speedNet.history(), "ping"); count != 3 {
			t.Fatalf("%d rounds of pings", count)
		}
		if proven := testingProvenIds(view); view.inconclusive != "" || !slices.Equal(proven, testingOptimizeIds(4)) {
			t.Fatalf("proved %v, %q", proven, view.inconclusive)
		}
	})
}

// A brake that engages during the second try makes its last pings small.
func TestSpeedProofPingsOneAtATimeOnceMemoryIsLow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		speedNet, view := testingMemoryPass(t, func(speedNet *testingSpeedNet) speedStepMemory {
			return speedStepMemory{low: 2 <= testingCount(speedNet.history(), "dial 5")}
		})
		if !slices.Equal(speedNet.pingConcurrency[1:], []int{4, 1}) || len(testingProvenIds(view)) != 5 {
			t.Fatalf("pings %v exits at once, proved %v", speedNet.pingConcurrency, testingProvenIds(view))
		}
	})
}

func testingCount(values []string, value string) int {
	count := 0
	for _, other := range values {
		if other == value {
			count += 1
		}
	}
	return count
}

// The Advanced editor's own test, "Test connected providers", over a phone's
// window of two. Must run in a bubble.
type testingAdvancedTest struct {
	window *testingOptimizeWindow
	runId  int64
}

func (self *testingAdvancedTest) start(t *testing.T) {
	t.Helper()
	self.runId += 1
	if runId := self.window.device.TestConnectedProvidersRun(self.runId); runId != self.runId {
		t.Fatalf("the test runs as %d", runId)
	}
}

func (self *testingAdvancedTest) runs() bool {
	return self.window.device.speedCheck.runningPass() != nil
}

// Waits for the test's end and returns how long that took.
func (self *testingAdvancedTest) end(t *testing.T) time.Duration {
	t.Helper()
	startTime := time.Now()
	for self.runs() {
		if 3*time.Minute < time.Since(startTime) {
			t.Fatal("the test does not end")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return time.Since(startTime)
}

// The exits of the window in use as the editor reads them, each of this test.
func (self *testingAdvancedTest) exits(t *testing.T) []*Exit {
	t.Helper()
	exits := []*Exit{}
	for _, exit := range self.window.device.GetExits().getAll() {
		if exit.WindowType != WindowTypeQuality || exit.Done {
			continue
		}
		if exit.TestRunId != self.runId {
			t.Fatalf("an exit of run %d", exit.TestRunId)
		}
		exits = append(exits, exit)
	}
	if len(exits) != 2 {
		t.Fatalf("%d exits", len(exits))
	}
	return exits
}

const testingMib = int64(1024 * 1024)

// With the brake engaged the Advanced editor's test takes the small steps of
// Optimize's tap: small downloads, whose speeds say no more than that an exit is
// fast. Once the brake has released it is the whole test again.
func TestAdvancedTestTakesSmallStepsWhileMemoryIsLow(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window, _, set := newTestingPhoneWindow(t, network)
		test := &testingAdvancedTest{window: window}
		set(44 * testingMib)
		test.start(t)
		test.end(t)
		if asked := window.speedNet.asked(); !slices.Equal(asked, []int64{optimizeAutomaticExitByteCount, optimizeAutomaticExitByteCount}) {
			t.Fatalf("asked for %v", asked)
		}
		for _, exit := range test.exits(t) {
			slow := exit.ProviderClientId.toConnectId() == window.slow
			if exit.TestState != ProviderSpeedStateDone || slow != (exit.TestSpeedBytesPerSecond < optimizeFastBytesPerSecond/2) ||
				!slow && exit.TestSpeedBytesPerSecond != optimizeFastBytesPerSecond || slow == exit.TestSpeedAtLeast {
				t.Fatalf("slow %t: %s at %d", slow, exit.TestState, exit.TestSpeedBytesPerSecond)
			}
		}

		set(30 * testingMib)
		for range 60 {
			if !window.device.speedStepMemory().low {
				break
			}
			// the brake holds a while before it releases
			time.Sleep(time.Second)
		}
		test.start(t)
		test.end(t)
		whole := defaultSpeedDownloadSettings().ByteCount
		if asked := window.speedNet.asked(); !slices.Equal(asked[2:], []int64{whole, whole}) {
			t.Fatalf("with memory, asked for %v", asked)
		}
		for _, exit := range test.exits(t) {
			if slow := exit.ProviderClientId.toConnectId() == window.slow; slow == (optimizeFastBytesPerSecond < exit.TestSpeedBytesPerSecond) || exit.TestSpeedAtLeast {
				t.Fatalf("with memory, slow %t at %d, at least %t", slow, exit.TestSpeedBytesPerSecond, exit.TestSpeedAtLeast)
			}
		}
	})
}

// At the mark nothing of the Advanced editor's test starts, and it goes on once
// memory has fallen. Without memory it ends in time, and a provider it did not
// get to waits again: no answer would name it as one to remove.
func TestAdvancedTestWaitsForMemory(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window, footprint, set := newTestingPhoneWindow(t, network)
		test := &testingAdvancedTest{window: window}
		test.start(t)
		time.Sleep(30 * time.Second)
		if !test.runs() || len(window.speedNet.asked()) != 0 {
			t.Fatalf("at the mark: runs %t, asked for %v", test.runs(), window.speedNet.asked())
		}
		set(44 * testingMib)
		test.end(t)
		for _, exit := range test.exits(t) {
			if exit.TestState != ProviderSpeedStateDone || exit.TestSpeedBytesPerSecond == 0 {
				t.Fatalf("%s at %d", exit.TestState, exit.TestSpeedBytesPerSecond)
			}
		}

		set(47 * testingMib)
		askedCount := len(window.speedNet.asked())
		test.start(t)
		if duration := test.end(t); duration < 100*time.Second || 120*time.Second <= duration {
			t.Fatalf("without memory it took %v", duration)
		}
		if asked := window.speedNet.asked(); len(asked) != askedCount {
			t.Fatalf("without memory, asked for %v", asked[askedCount:])
		}
		for _, exit := range test.exits(t) {
			if exit.TestState != ProviderSpeedStateWaiting || exit.TestSampleCount != 0 {
				t.Fatalf("without memory %s, %d pings", exit.TestState, exit.TestSampleCount)
			}
		}

		// the first download takes the memory of the second
		set(44 * testingMib)
		more := func() int64 {
			if askedCount < len(window.speedNet.asked()) {
				return 3 * testingMib
			}
			return 0
		}
		footprint.more.Store(&more)
		test.start(t)
		test.end(t)
		if asked := window.speedNet.asked(); len(asked) != askedCount+1 {
			t.Fatalf("with memory for one, asked for %v", asked[askedCount:])
		}
		states := map[string]int{}
		for _, exit := range test.exits(t) {
			states[exit.TestState] += 1
			if exit.TestSampleCount == 0 || (exit.TestState == ProviderSpeedStateDone) != (0 < exit.TestSpeedBytesPerSecond) {
				t.Fatalf("with memory for one, %s with %d pings at %d", exit.TestState, exit.TestSampleCount, exit.TestSpeedBytesPerSecond)
			}
		}
		if states[ProviderSpeedStateDone] != 1 || states[ProviderSpeedStateWaiting] != 1 {
			t.Fatalf("with memory for one, %v", states)
		}
	})
}

// Pinged one after the other, exits that do not answer can take longer than the
// test has. One that got no time of its own waits again; only the one that was
// asked and did not answer says so.
func TestAdvancedTestBlamesNoExitItDidNotReach(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window, _, set := newTestingPhoneWindow(t, network)
		test := &testingAdvancedTest{window: window}
		set(44 * testingMib)
		// 15 s for pings: 9 for the first exit, 6 of 9 for the second
		window.device.speedCheck.settings.PassTimeout = 17 * time.Second
		for _, providerClientId := range window.providerIds {
			network.killProvider(providerClientId)
		}
		test.start(t)
		test.end(t)
		states := map[string]int{}
		for _, exit := range test.exits(t) {
			states[exit.TestState] += 1
		}
		if states[ProviderSpeedStateNoAnswer] != 1 || states[ProviderSpeedStateWaiting] != 1 {
			t.Fatalf("the exits read %v", states)
		}
	})
}
