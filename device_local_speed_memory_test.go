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

	"github.com/urnetwork/connect"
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
			lowPingSettings:     settings.LowPingSettings,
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
