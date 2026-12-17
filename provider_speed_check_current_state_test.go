//go:build !ios_extension

package sdk

import (
	"context"
	"testing"
	"time"
)

// What you see is the current state (owner, 2026-12-08: "the advanced speed test
// is still showing 'stop testing' even when all the providers in the list have a
// result"). A test measures the rows present when it starts and ends the moment
// each of them still present has a result; a row that joins is not in it.

// A speed check of the device with a listener, both closed with the test.
func newTestingCurrentStateSpeedCheck(t *testing.T, device *testingSpeedCheckDevice) (*ProviderSpeedCheckViewController, *testingSpeedCheckListener) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	t.Cleanup(vc.Close)
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	t.Cleanup(sub.Close)
	return vc, listener
}

// Waits, on the listener, until the condition holds.
func testingSpeedCheckUntil(t *testing.T, listener *testingSpeedCheckListener, what string, condition func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !condition() {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatalf("%s did not come", what)
		}
	}
}

// The provider's row, nil for none.
func testingSpeedRow(vc *ProviderSpeedCheckViewController, providerId *Id) *ProviderSpeedResult {
	for _, row := range vc.GetResults().getAll() {
		if row.ClientId.Cmp(providerId) == 0 {
			return row
		}
	}
	return nil
}

// Whether the provider's row is in the state.
func testingSpeedRowIs(vc *ProviderSpeedCheckViewController, providerId *Id, state string) bool {
	row := testingSpeedRow(vc, providerId)
	return row != nil && row.State == state
}

// The device's pass from here on reads as the steps, the last repeating.
func (self *testingSpeedCheckDevice) setSteps(steps [][]*Exit) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.steps = steps
	self.stepIndex = 0
}

// How many times the device was asked to stop a pass.
func (self *testingSpeedCheckDevice) stopCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stopCalls
}

// How many tests the device was asked to start.
func (self *testingSpeedCheckDevice) startCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.testStarts
}

// How many times the running pass's exits were read.
func (self *testingSpeedCheckDevice) readCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stepIndex
}

// Waits until the running pass's exits were read `count` more times: the speed
// check took that many more readings.
func (self *testingSpeedCheckDevice) requireReads(t *testing.T, count int) {
	t.Helper()
	target := self.readCount() + count
	deadline := time.Now().Add(10 * time.Second)
	for self.readCount() < target {
		if time.Now().After(deadline) {
			t.Fatalf("the pass was read %d times, want %d", self.readCount(), target)
		}
		time.Sleep(time.Millisecond)
	}
}

// The owner's case: every row has a result while the device's pass goes on
// through an exit the rows do not show, and a provider joined during the test.
// The test ends then: GetRunning goes false, the device's pass is stopped, and
// the joiner waits untested. Before, the test waited for the pass to end.
func TestProviderSpeedCheckEndsWhenEveryRowItTestsHasAResult(t *testing.T) {
	a, b, joiner, unlisted := NewId(), NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b)
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(unlisted, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}}
	vc, listener := newTestingCurrentStateSpeedCheck(t, device)
	vc.TestConnectedProviders()
	testingSpeedCheckUntil(t, listener, "the test's latencies", func() bool {
		return testingSpeedRowIs(vc, a, ProviderSpeedStateTestingLatency)
	})
	device.setLocations(a, b, joiner)
	testingSpeedCheckUntil(t, listener, "the joiner's row", func() bool {
		return testingSpeedRow(vc, joiner) != nil
	})

	// every row of the test has a result; the pass goes on with the exit the
	// rows do not show, and reaches the joiner too
	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateNoAnswer, 0, 0),
		testingProgressExit(joiner, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(unlisted, 200, ProviderSpeedStateTestingSpeed, 40, 0),
	}})
	testingSpeedCheckUntil(t, listener, "the end of the test", func() bool {
		return !vc.GetRunning()
	})
	if !vc.GetTested() {
		t.Fatal("the test ended untested")
	}
	if stops := device.stopCount(); stops != 1 {
		t.Fatalf("the device's pass was stopped %d times, want once", stops)
	}
	if row := testingSpeedRow(vc, a); row.State != ProviderSpeedStateDone || !row.HasSpeed || row.SpeedBytesPerSecond != 5_000_000 || row.InTest {
		t.Fatalf("a: %+v", row)
	}
	if row := testingSpeedRow(vc, b); row.State != ProviderSpeedStateNoAnswer || !row.Slow || row.InTest {
		t.Fatalf("b: %+v", row)
	}
	if row := testingSpeedRow(vc, joiner); row.State != ProviderSpeedStateWaiting || row.HasLatency || row.InTest || row.Slow {
		t.Fatalf("the joiner: %+v", row)
	}
}

// A provider that joins during a test is not in it: its row waits, untested
// (InTest false), so the apps draw a dash and not a spinner, though the device's
// pass reports progress for it. The rows the test started with are in it while it
// runs, and no row is once it has ended.
func TestProviderSpeedCheckMarksAJoinerNotInTheTest(t *testing.T) {
	a, joiner := NewId(), NewId()
	device := newTestingSpeedCheckDevice(a)
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(joiner, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}}
	vc, listener := newTestingCurrentStateSpeedCheck(t, device)
	vc.TestConnectedProviders()
	testingSpeedCheckUntil(t, listener, "a's latency", func() bool {
		return testingSpeedRowIs(vc, a, ProviderSpeedStateTestingLatency)
	})
	if row := testingSpeedRow(vc, a); !row.InTest {
		t.Fatalf("a row the test started with is not in it: %+v", row)
	}

	device.setLocations(a, joiner)
	testingSpeedCheckUntil(t, listener, "the joiner's row", func() bool {
		return testingSpeedRow(vc, joiner) != nil
	})
	// readings of the pass's progress for it after it joined
	device.requireReads(t, 2)
	if row := testingSpeedRow(vc, joiner); row.State != ProviderSpeedStateWaiting || row.InTest || row.LatencyProgress != 0 {
		t.Fatalf("the joiner: %+v", row)
	}
	if !vc.GetRunning() {
		t.Fatal("the test ended with a row in it testing")
	}

	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(joiner, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}})
	testingSpeedCheckUntil(t, listener, "the end of the test", func() bool {
		return !vc.GetRunning()
	})
	for _, row := range vc.GetResults().getAll() {
		if row.InTest {
			t.Fatalf("a row is in a test that ended: %+v", row)
		}
	}
}

// A provider that leaves during the test is not waited for: its row goes, and the
// test ends once the rows still there have a result, though the device's pass goes
// on with the leaver's download.
func TestProviderSpeedCheckDoesNotWaitForAProviderThatLeft(t *testing.T) {
	a, b, leaver := NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b, leaver)
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 35, 4_000_000),
		testingProgressExit(leaver, 200, ProviderSpeedStateTestingSpeed, 50, 0),
	}}
	vc, listener := newTestingCurrentStateSpeedCheck(t, device)
	vc.TestConnectedProviders()
	testingSpeedCheckUntil(t, listener, "the leaver's download", func() bool {
		return testingSpeedRowIs(vc, leaver, ProviderSpeedStateTestingSpeed)
	})
	if !vc.GetRunning() {
		t.Fatal("the test ended with a download of a row in it running")
	}

	device.setLocations(a, b)
	testingSpeedCheckUntil(t, listener, "the end of the test", func() bool {
		return !vc.GetRunning()
	})
	if row := testingSpeedRow(vc, leaver); row != nil {
		t.Fatalf("the leaver kept a row: %+v", row)
	}
	for _, providerId := range []*Id{a, b} {
		if row := testingSpeedRow(vc, providerId); row.State != ProviderSpeedStateDone || !row.HasSpeed {
			t.Fatalf("%s: %+v", providerId, row)
		}
	}
	if !vc.GetTested() || device.stopCount() != 1 {
		t.Fatalf("tested %t, the pass stopped %d times", vc.GetTested(), device.stopCount())
	}
}

// The next test measures the providers that joined during the last one: every row
// present when it starts is in it, and it ends when each has a result.
func TestProviderSpeedCheckFreshTestIncludesTheJoiners(t *testing.T) {
	a, joiner := NewId(), NewId()
	device := newTestingSpeedCheckDevice(a)
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}}
	vc, listener := newTestingCurrentStateSpeedCheck(t, device)
	vc.TestConnectedProviders()
	testingSpeedCheckUntil(t, listener, "a's latency", func() bool {
		return testingSpeedRowIs(vc, a, ProviderSpeedStateTestingLatency)
	})
	device.setLocations(a, joiner)
	testingSpeedCheckUntil(t, listener, "the joiner's row", func() bool {
		return testingSpeedRow(vc, joiner) != nil
	})
	device.setSteps([][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
	}})
	testingSpeedCheckUntil(t, listener, "the end of the first test", func() bool {
		return !vc.GetRunning()
	})
	if row := testingSpeedRow(vc, joiner); row.State != ProviderSpeedStateWaiting || row.InTest {
		t.Fatalf("the joiner after the first test: %+v", row)
	}

	device.setSteps([][]*Exit{{
		testingProgressExit(a, 300, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(joiner, 300, ProviderSpeedStateTestingLatency, 0, 0),
	}})
	vc.TestConnectedProviders()
	testingSpeedCheckUntil(t, listener, "the joiner's latency in the next test", func() bool {
		return testingSpeedRowIs(vc, joiner, ProviderSpeedStateTestingLatency)
	})
	for _, providerId := range []*Id{a, joiner} {
		if row := testingSpeedRow(vc, providerId); !row.InTest {
			t.Fatalf("%s is not in the next test: %+v", providerId, row)
		}
	}
	device.setSteps([][]*Exit{{
		testingProgressExit(a, 300, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(joiner, 300, ProviderSpeedStateDone, 32, 4_500_000),
	}})
	testingSpeedCheckUntil(t, listener, "the end of the next test", func() bool {
		return !vc.GetRunning()
	})
	if row := testingSpeedRow(vc, joiner); row.State != ProviderSpeedStateDone || !row.HasSpeed {
		t.Fatalf("the joiner after the next test: %+v", row)
	}
	if starts := device.startCount(); starts != 2 {
		t.Fatalf("the device started %d passes, want 2", starts)
	}
}

// A row the device's pass does not measure, a provider listed when the test
// started whose exit the pass did not have, has no result coming: it leaves the
// test, untested, instead of holding the test open until the pass ends, and it is
// not judged as one that did not answer.
func TestProviderSpeedCheckDoesNotWaitForARowItsPassDoesNotMeasure(t *testing.T) {
	a, unmeasured := NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, unmeasured)
	device.steps = [][]*Exit{
		{testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0)},
		{testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000)},
	}
	vc, listener := newTestingCurrentStateSpeedCheck(t, device)
	vc.TestConnectedProviders()
	testingSpeedCheckUntil(t, listener, "the end of the test", func() bool {
		return !vc.GetRunning()
	})
	if row := testingSpeedRow(vc, a); row.State != ProviderSpeedStateDone {
		t.Fatalf("a: %+v", row)
	}
	if row := testingSpeedRow(vc, unmeasured); row.State != ProviderSpeedStateWaiting || row.InTest || row.Slow {
		t.Fatalf("the row the pass did not measure: %+v", row)
	}
}
