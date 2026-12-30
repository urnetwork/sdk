//go:build !ios_extension

// The tests of provider_speed_check_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of provider_speed_check_test.go
// builds there.
package sdk

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func testingResultIds(results []*ProviderSpeedResult) []string {
	ids := []string{}
	for _, result := range results {
		ids = append(ids, result.ClientId.String())
	}
	return ids
}

// Slow is relative to the set: a latency over twice the median, or a speed
// under half the median. A provider with nothing measured is never slow, and
// the rows follow the provider list's order.
func TestProviderSpeedResultsJudgeAgainstTheSet(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	a, b, c, d, e := NewId(), NewId(), NewId(), NewId(), NewId()
	const baseline = 1000
	exits := []*Exit{
		testingSpeedExit(a, 2000, 40, 4_000_000),
		testingSpeedExit(b, 2000, 50, 5_000_000),
		// the latency is over twice the median (47.5)
		testingSpeedExit(c, 2000, 120, 6_000_000),
		// the speed is under half the median (4.5 MB/s)
		testingSpeedExit(d, 2000, 45, 1_000_000),
		// tested before this pass, and idle: nothing measured
		testingSpeedExit(e, 900, 900, 0),
		// a bare exit with no provider is no row
		{TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 5000},
	}
	locations := []*ConnectedProviderLocation{
		{ClientId: e, CountryCode: "aa", City: "City E"},
		{ClientId: d},
		{ClientId: c},
		{ClientId: b},
		{ClientId: a},
	}
	results := providerSpeedResults(exits, baseline, locations, settings)
	if ids := testingResultIds(results); !slices.Equal(ids, []string{e.String(), d.String(), c.String(), b.String(), a.String()}) {
		t.Fatalf("rows out of the list's order: %v", ids)
	}
	slow := map[string]bool{}
	for _, result := range results {
		slow[result.ClientId.String()] = result.Slow
	}
	if !slow[c.String()] || !slow[d.String()] || slow[a.String()] || slow[b.String()] || slow[e.String()] {
		t.Fatalf("slow %v", slow)
	}
	if row := results[0]; row.HasLatency || row.HasSpeed || row.CountryCode != "aa" || row.City != "City E" {
		t.Fatalf("the unmeasured row %+v", row)
	}
	if row := results[2]; !row.HasLatency || row.LatencyMillis != 120 || !row.HasSpeed || row.SpeedBytesPerSecond != 6_000_000 {
		t.Fatalf("a measured row %+v", row)
	}
}

// Removing takes the slowest first and keeps at least the fewest providers.
func TestSlowProvidersRemovalKeepsTheFewest(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	a, b, c, d, e := NewId(), NewId(), NewId(), NewId(), NewId()
	exits := []*Exit{
		testingSpeedExit(a, 2000, 40, 0),
		testingSpeedExit(b, 2000, 50, 0),
		testingSpeedExit(c, 2000, 400, 0),
		testingSpeedExit(d, 2000, 300, 0),
		testingSpeedExit(e, 2000, 60, 0),
	}
	results := providerSpeedResults(exits, 1000, nil, settings)
	// the median is 60: c (400) and d (300) are slow, c the slowest
	if ids := slowProvidersToRemove(results, 2, nil); len(ids) != 2 || ids[0].Cmp(c) != 0 || ids[1].Cmp(d) != 0 {
		t.Fatalf("removed %v", ids)
	}
	if ids := slowProvidersToRemove(results, 4, nil); len(ids) != 1 || ids[0].Cmp(c) != 0 {
		t.Fatalf("with four kept, removed %v", ids)
	}
	if ids := slowProvidersToRemove(results, 5, nil); len(ids) != 0 {
		t.Fatalf("with all kept, removed %v", ids)
	}
	// Fixed IP's one exit is never removed
	fixed := providerSpeedResults([]*Exit{testingSpeedExit(a, 2000, 900, 0)}, 1000, nil, settings)
	if ids := slowProvidersToRemove(fixed, speedCheckMinKeep(&PerformanceProfile{
		WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
	}), nil); len(ids) != 0 {
		t.Fatalf("removed the fixed exit: %v", ids)
	}
}

// The fewest kept: Web and Streaming's minimum window, else the default.
func TestSpeedCheckMinKeep(t *testing.T) {
	cases := []struct {
		profile *PerformanceProfile
		want    int
	}{
		{profile: nil, want: 2},
		{profile: DefaultPerformanceProfile(), want: 2},
		{profile: &PerformanceProfile{WindowType: WindowTypeSpeed, WindowSize: &WindowSizeSettings{WindowSizeMin: 3, WindowSizeMax: 6}}, want: 3},
		{profile: &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 0, WindowSizeMax: 6}}, want: 1},
	}
	for _, c := range cases {
		if got := speedCheckMinKeep(c.profile); got != c.want {
			t.Errorf("%+v: %d, want %d", c.profile, got, c.want)
		}
	}
}

// A listener that keeps each state of the rows it hears of.
type testingSpeedCheckListener struct {
	vc      *ProviderSpeedCheckViewController
	changes chan struct{}

	stateLock sync.Mutex
	heard     [][]*ProviderSpeedResult
}

func newTestingSpeedCheckListener(vc *ProviderSpeedCheckViewController) *testingSpeedCheckListener {
	return &testingSpeedCheckListener{vc: vc, changes: make(chan struct{}, 1024)}
}

func (self *testingSpeedCheckListener) ProviderSpeedCheckChanged() {
	rows := self.vc.GetResults().getAll()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.heard = append(self.heard, rows)
	}()
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

// The states of one provider's row in each change heard, a missing row as "".
func (self *testingSpeedCheckListener) states(providerId *Id) []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	states := []string{}
	for _, rows := range self.heard {
		state := ""
		for _, row := range rows {
			if row.ClientId.Cmp(providerId) == 0 {
				state = row.State
			}
		}
		states = append(states, state)
	}
	return states
}

// Waits until the test completes.
func testingSpeedCheckCompletes(t *testing.T, vc *ProviderSpeedCheckViewController, listener *testingSpeedCheckListener) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for vc.GetRunning() || !vc.GetTested() {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatal("the test did not complete")
		}
	}
}

func testingSpeedCheckSettings() *providerSpeedCheckSettings {
	settings := defaultProviderSpeedCheckSettings()
	settings.PollInterval = time.Millisecond
	return settings
}

// Every connected provider has a row at once, waiting, in the provider
// list's order, before any test; a provider that joins gets a row at the end
// and one that leaves loses its row, each heard by the listener. Before, the
// rows came only with a completed test.
func TestProviderSpeedCheckListsEveryProviderAtOnce(t *testing.T) {
	a, b, c := NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(b, a)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	rows := vc.GetResults().getAll()
	if got := testingResultIds(rows); !slices.Equal(got, []string{b.String(), a.String()}) {
		t.Fatalf("rows %v", got)
	}
	for _, row := range rows {
		if row.State != ProviderSpeedStateWaiting || row.HasLatency || row.HasSpeed || row.Country != "Somewhere" {
			t.Fatalf("row %+v", row)
		}
	}

	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()
	device.setLocations(a, c, b)
	waitFor := func(want []string) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !slices.Equal(testingResultIds(vc.GetResults().getAll()), want) {
			select {
			case <-listener.changes:
			case <-deadline:
				t.Fatalf("rows %v, want %v", testingResultIds(vc.GetResults().getAll()), want)
			}
		}
	}
	// the rows keep their order; the new provider goes to the end
	waitFor([]string{b.String(), a.String(), c.String()})
	device.setLocations(c, b)
	waitFor([]string{b.String(), c.String()})
}

// A test shows each provider's progress as the device reports it, one change
// heard per step: waiting, testing its latency, waiting with its latency,
// testing its speed, done; a provider that answers no ping has no answer.
// The rows keep their order, and the slow rule applies once the test is done.
func TestProviderSpeedCheckShowsEachChange(t *testing.T) {
	a, b := NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b)
	// an earlier pass, done
	device.exits = testingCompleted([]*Exit{
		testingProgressExit(a, 100, ProviderSpeedStateDone, 20, 1_000_000),
		testingProgressExit(b, 100, ProviderSpeedStateDone, 20, 1_000_000),
	}, 150)
	step := func(exits ...*Exit) []*Exit {
		return exits
	}
	device.steps = [][]*Exit{
		step(testingProgressExit(a, 200, ProviderSpeedStateWaiting, 0, 0), testingProgressExit(b, 200, ProviderSpeedStateWaiting, 0, 0)),
		step(testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0), testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0)),
		step(testingProgressExit(a, 200, ProviderSpeedStateWaiting, 30, 0), testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0)),
		step(testingProgressExit(a, 200, ProviderSpeedStateTestingSpeed, 30, 0), testingProgressExit(b, 200, ProviderSpeedStateNoAnswer, 0, 0)),
		step(testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000), testingProgressExit(b, 200, ProviderSpeedStateNoAnswer, 0, 0)),
		testingCompleted(step(testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000), testingProgressExit(b, 200, ProviderSpeedStateNoAnswer, 0, 0)), 300),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckCompletes(t, vc, listener)

	// the start, then one change per step that changed a row, then the end
	if got := listener.states(a); !slices.Equal(got, []string{
		ProviderSpeedStateWaiting,
		ProviderSpeedStateTestingLatency,
		ProviderSpeedStateWaiting,
		ProviderSpeedStateTestingSpeed,
		ProviderSpeedStateDone,
		ProviderSpeedStateDone,
	}) {
		t.Fatalf("a: %v", got)
	}
	if got := listener.states(b); !slices.Equal(got, []string{
		ProviderSpeedStateWaiting,
		ProviderSpeedStateTestingLatency,
		ProviderSpeedStateTestingLatency,
		ProviderSpeedStateNoAnswer,
		ProviderSpeedStateNoAnswer,
		ProviderSpeedStateNoAnswer,
	}) {
		t.Fatalf("b: %v", got)
	}
	listener.stateLock.Lock()
	heard := listener.heard
	listener.stateLock.Unlock()
	for _, rows := range heard {
		if got := testingResultIds(rows); !slices.Equal(got, []string{a.String(), b.String()}) {
			t.Fatalf("the order moved: %v", got)
		}
	}
	// the latency once measured, the speed once downloaded
	if row := heard[2][0]; !row.HasLatency || row.LatencyMillis != 30 || row.HasSpeed {
		t.Fatalf("waiting with its latency: %+v", row)
	}
	rows := vc.GetResults().getAll()
	if row := rows[0]; row.State != ProviderSpeedStateDone || !row.HasSpeed || row.SpeedBytesPerSecond != 5_000_000 || row.Slow {
		t.Fatalf("done: %+v", row)
	}
	// no answer does not work: slow
	if row := rows[1]; row.State != ProviderSpeedStateNoAnswer || row.HasLatency || !row.Slow {
		t.Fatalf("no answer: %+v", row)
	}
}

// Removing a provider during a test drops its row at once, asks the device to
// remove it, and keeps the row off while the device still lists it; the slow
// providers of a done test go the same way, keeping the fewest; and a
// provider that comes back once the list let it go has a row again.
func TestProviderSpeedCheckRemovesAProviderMidTest(t *testing.T) {
	a, b, c, d := NewId(), NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b, c, d)
	device.profile = &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 4}}
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(c, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(d, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()
	waitForRows := func(want ...*Id) {
		t.Helper()
		wantIds := testingResultIds(nil)
		for _, providerId := range want {
			wantIds = append(wantIds, providerId.String())
		}
		deadline := time.After(10 * time.Second)
		for !slices.Equal(testingResultIds(vc.GetResults().getAll()), wantIds) {
			select {
			case <-listener.changes:
			case <-deadline:
				t.Fatalf("rows %v, want %v", testingResultIds(vc.GetResults().getAll()), wantIds)
			}
		}
	}

	vc.TestConnectedProviders()
	deadline := time.After(10 * time.Second)
	for !slices.ContainsFunc(vc.GetResults().getAll(), func(row *ProviderSpeedResult) bool {
		return row.State == ProviderSpeedStateTestingLatency
	}) {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatal("the test did not reach the latencies")
		}
	}

	vc.RemoveProvider(b.String())
	if got := testingResultIds(vc.GetResults().getAll()); !slices.Equal(got, []string{a.String(), c.String(), d.String()}) {
		t.Fatalf("rows right after the remove %v", got)
	}
	device.stateLock.Lock()
	removed := slices.Clone(device.removed)
	device.stateLock.Unlock()
	if len(removed) != 1 || removed[0].Cmp(b) != 0 {
		t.Fatalf("the device was asked to remove %v", removed)
	}
	// the device still lists it and reports it while the window drops it,
	// and the pass completes
	device.setLocations(a, b, c, d)
	func() {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		device.steps = [][]*Exit{testingCompleted([]*Exit{
			testingProgressExit(a, 200, ProviderSpeedStateDone, 40, 5_000_000),
			testingProgressExit(b, 200, ProviderSpeedStateDone, 50, 5_000_000),
			testingProgressExit(c, 200, ProviderSpeedStateDone, 50, 5_000_000),
			testingProgressExit(d, 200, ProviderSpeedStateDone, 400, 5_000_000),
		}, 300)}
		device.stepIndex = 0
	}()
	testingSpeedCheckCompletes(t, vc, listener)
	if got := testingResultIds(vc.GetResults().getAll()); !slices.Equal(got, []string{a.String(), c.String(), d.String()}) {
		t.Fatalf("rows after the test %v", got)
	}
	if !vc.GetHasSlowProviders() {
		t.Fatal("no slow row")
	}
	if removedCount := vc.RemoveSlowProviders(); removedCount != 1 {
		t.Fatalf("removed %d", removedCount)
	}
	if got := testingResultIds(vc.GetResults().getAll()); !slices.Equal(got, []string{a.String(), c.String()}) {
		t.Fatalf("rows after removing the slow %v", got)
	}

	// let go of by the list, a provider that comes back has a row again
	device.setLocations(a, c)
	for i := 0; ; i += 1 {
		vc.stateLock.Lock()
		held := vc.removed[b.toConnectId()]
		vc.stateLock.Unlock()
		if !held {
			break
		}
		if 10000 <= i {
			t.Fatal("the list let go of the provider, and the rows did not")
		}
		time.Sleep(time.Millisecond)
	}
	device.setLocations(a, c, b)
	waitForRows(a, c, b)
}

// The owner's case (2026-12-07): "remove slow providers" did not remove a
// provider whose speed test did not work. A provider whose test is done with
// no download speed is slow, and so is one that answered no ping; the row
// still shows what it showed (no speed, or the goodput it carried); and
// Remove slow providers removes them through the device, the one with no
// answer first, keeping the connection's fewest.
func TestProviderSpeedCheckRemovesAProviderWhoseSpeedTestFailed(t *testing.T) {
	a, b, failed, carried, silent := NewId(), NewId(), NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b, failed, carried, silent)
	carriedExit := testingProgressExit(carried, 200, ProviderSpeedStateDone, 33, 0)
	carriedExit.GoodputBytesPerSecond = 800_000
	device.steps = [][]*Exit{testingCompleted([]*Exit{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 32, 6_000_000),
		// the download failed: done with its latency and no speed
		testingProgressExit(failed, 200, ProviderSpeedStateDone, 31, 0),
		// failed too, after carrying traffic
		carriedExit,
		testingProgressExit(silent, 200, ProviderSpeedStateNoAnswer, 0, 0),
	}, 300)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckCompletes(t, vc, listener)
	byId := map[string]*ProviderSpeedResult{}
	for _, row := range vc.GetResults().getAll() {
		byId[row.ClientId.String()] = row
	}
	if row := byId[failed.String()]; row == nil || row.State != ProviderSpeedStateDone || !row.HasLatency || row.LatencyMillis != 31 ||
		row.HasSpeed || row.SpeedBytesPerSecond != 0 || !row.Slow {
		t.Fatalf("the failed download's row %+v", row)
	}
	if row := byId[carried.String()]; row == nil || row.State != ProviderSpeedStateDone || !row.HasSpeed ||
		row.SpeedBytesPerSecond != 800_000 || !row.Slow {
		t.Fatalf("the failed download that carried traffic %+v", row)
	}
	if row := byId[silent.String()]; row == nil || row.State != ProviderSpeedStateNoAnswer || !row.Slow {
		t.Fatalf("the provider with no answer %+v", row)
	}
	if byId[a.String()].Slow || byId[b.String()].Slow {
		t.Fatal("a working provider is slow")
	}
	if !vc.GetHasSlowProviders() {
		t.Fatal("no slow providers to remove")
	}

	// five rows, the fewest two: all three that do not work go, no answer first
	if removedCount := vc.RemoveSlowProviders(); removedCount != 3 {
		t.Fatalf("removed %d", removedCount)
	}
	device.stateLock.Lock()
	removed := slices.Clone(device.removed)
	device.stateLock.Unlock()
	removedIds := []string{}
	for _, clientId := range removed {
		removedIds = append(removedIds, clientId.String())
	}
	if !slices.Equal(removedIds, []string{silent.String(), failed.String(), carried.String()}) {
		t.Fatalf("the device was asked to remove %v", removedIds)
	}
	if got := testingResultIds(vc.GetResults().getAll()); !slices.Equal(got, []string{a.String(), b.String()}) {
		t.Fatalf("rows after the removal %v", got)
	}
}

// Runs a test whose pass completes with the exits, and returns the view
// controller with its rows done.
func testingCompletedSpeedCheck(t *testing.T, device *testingSpeedCheckDevice, exits []*Exit) *ProviderSpeedCheckViewController {
	t.Helper()
	device.steps = [][]*Exit{testingCompleted(exits, 300)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	t.Cleanup(vc.Close)
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	t.Cleanup(sub.Close)
	vc.TestConnectedProviders()
	testingSpeedCheckCompletes(t, vc, listener)
	return vc
}

// Owner, 2026-12-07: "Remove dead ones anyway". With the connection's fewest
// at 2 and two of its three providers dead, one with no answer and one done
// with no speed, Remove slow providers removes both, below the fewest: the
// window refills at once. No answer goes first. Before, the fewest kept one of
// them.
func TestRemoveSlowProvidersRemovesDeadBelowTheFloor(t *testing.T) {
	working, silent, noSpeed := NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(working, silent, noSpeed)
	device.profile = &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4}}
	vc := testingCompletedSpeedCheck(t, device, []*Exit{
		testingProgressExit(working, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(silent, 200, ProviderSpeedStateNoAnswer, 0, 0),
		testingProgressExit(noSpeed, 200, ProviderSpeedStateDone, 31, 0),
	})
	if removed := vc.RemoveSlowProviders(); removed != 2 {
		t.Fatalf("removed %d", removed)
	}
	if got := device.removedIds(); !slices.Equal(got, []string{silent.String(), noSpeed.String()}) {
		t.Fatalf("the device was asked to remove %v", got)
	}
	if got := testingResultIds(vc.GetResults().getAll()); !slices.Equal(got, []string{working.String()}) {
		t.Fatalf("rows %v", got)
	}
}

// The merely slow rows, which work, stop at the connection's fewest, after
// every dead row went: no answer first, then the slowest of the working ones.
func TestRemoveSlowProvidersKeepsTheFloorForMerelySlow(t *testing.T) {
	a, b, c, slower, slowest, silent := NewId(), NewId(), NewId(), NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b, c, slower, slowest, silent)
	device.profile = &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 4, WindowSizeMax: 6}}
	vc := testingCompletedSpeedCheck(t, device, []*Exit{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 31, 5_000_000),
		testingProgressExit(c, 200, ProviderSpeedStateDone, 32, 5_000_000),
		testingProgressExit(slower, 200, ProviderSpeedStateDone, 400, 5_000_000),
		testingProgressExit(slowest, 200, ProviderSpeedStateDone, 410, 5_000_000),
		testingProgressExit(silent, 200, ProviderSpeedStateNoAnswer, 0, 0),
	})
	// six rows, the fewest four: the dead row, then one slow row
	if removed := vc.RemoveSlowProviders(); removed != 2 {
		t.Fatalf("removed %d", removed)
	}
	if got := device.removedIds(); !slices.Equal(got, []string{silent.String(), slowest.String()}) {
		t.Fatalf("the device was asked to remove %v", got)
	}
	if got := testingResultIds(vc.GetResults().getAll()); !slices.Equal(got, []string{a.String(), b.String(), c.String(), slower.String()}) {
		t.Fatalf("rows %v", got)
	}
}

// Three providers in the window of the profile, two of them slow, and four in
// the other one, one of them slow. The device's removals with the profile.
func testingRemoveSlowBesideAnotherWindow(t *testing.T, profile *PerformanceProfile) (removedIds []string, want map[string]string) {
	t.Helper()
	fast, slower, slowest := NewId(), NewId(), NewId()
	other1, other2, other3, otherSlow := NewId(), NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(fast, slower, slowest, other1, other2, other3, otherSlow)
	device.profile = profile
	exit := func(windowType string, providerId *Id, latencyMillis float64) *Exit {
		exit := testingProgressExit(providerId, 200, ProviderSpeedStateDone, latencyMillis, 5_000_000)
		exit.WindowType = windowType
		return exit
	}
	vc := testingCompletedSpeedCheck(t, device, []*Exit{
		exit(WindowTypeQuality, fast, 30),
		exit(WindowTypeQuality, slower, 400),
		exit(WindowTypeQuality, slowest, 410),
		exit(WindowTypeSpeed, other1, 31),
		exit(WindowTypeSpeed, other2, 32),
		exit(WindowTypeSpeed, other3, 33),
		exit(WindowTypeSpeed, otherSlow, 500),
		// a provider in both windows is in the profile's
		exit(WindowTypeSpeed, fast, 30),
	})
	removed := vc.RemoveSlowProviders()
	if got := device.removedIds(); int(removed) != len(got) {
		t.Fatalf("removed %d, the device was asked to remove %v", removed, got)
	}
	return device.removedIds(), map[string]string{
		"slower": slower.String(), "slowest": slowest.String(), "otherSlow": otherSlow.String(),
	}
}

// With Web chosen the other window's providers take no new connection, so they
// are none of the fewest that stay: the profile's own window keeps two. Its
// slowest goes, and so does the slow one of the other window.
func TestRemoveSlowProvidersCountsTheWindowInUse(t *testing.T) {
	got, providers := testingRemoveSlowBesideAnotherWindow(t, &PerformanceProfile{
		WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 4},
	})
	if want := []string{providers["otherSlow"], providers["slowest"]}; !slices.Equal(got, want) {
		t.Fatalf("the device was asked to remove %v, not %v", got, want)
	}
}

// Without such a profile connections use both windows, and all of their
// providers count.
func TestRemoveSlowProvidersCountsBothWindowsInUse(t *testing.T) {
	got, providers := testingRemoveSlowBesideAnotherWindow(t, nil)
	if want := []string{providers["otherSlow"], providers["slowest"], providers["slower"]}; !slices.Equal(got, want) {
		t.Fatalf("the device was asked to remove %v, not %v", got, want)
	}
}

// With no row dead or slow nothing is removed.
func TestRemoveSlowProvidersRemovesNothingWhenNoneIsSlow(t *testing.T) {
	a, b, c := NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b, c)
	vc := testingCompletedSpeedCheck(t, device, []*Exit{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 31, 6_000_000),
		testingProgressExit(c, 200, ProviderSpeedStateDone, 32, 5_500_000),
	})
	if vc.GetHasSlowProviders() {
		t.Fatal("a row is slow")
	}
	if removed := vc.RemoveSlowProviders(); removed != 0 || len(device.removedIds()) != 0 {
		t.Fatalf("removed %d, the device asked to remove %v", removed, device.removedIds())
	}
}

// Connected with no provider yet, there is nothing to test either: a test does
// not start and the list is not marked tested, while GetConnected stays true
// (the apps show conn_finding_providers). Before, the test completed at once
// with empty rows. Once a provider joins, a test runs.
func TestProviderSpeedCheckWithNoProvidersStartsNoTest(t *testing.T) {
	device := newTestingSpeedCheckDevice()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	device.stateLock.Lock()
	testStarts := device.testStarts
	device.stateLock.Unlock()
	if !vc.GetConnected() || vc.GetRunning() || vc.GetTested() || testStarts != 0 || vc.GetResults().Len() != 0 {
		t.Fatalf("a test with no providers: connected %t running %t tested %t device tests %d rows %d",
			vc.GetConnected(), vc.GetRunning(), vc.GetTested(), testStarts, vc.GetResults().Len())
	}

	a := NewId()
	func() {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		device.testCount = 1
		device.steps = [][]*Exit{{testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0)}}
	}()
	device.setLocations(a)
	deadline := time.After(10 * time.Second)
	for vc.GetResults().Len() != 1 {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatal("the provider did not join the rows")
		}
	}
	vc.TestConnectedProviders()
	if !vc.GetRunning() {
		t.Fatal("a test with a provider did not start")
	}
}

// Not connected, there is nothing to test: GetConnected says so, a test does
// not start, and the rows are empty. Before, the test completed at once with
// no rows, which read as broken. The connection's coming and going is heard,
// and a disconnect ends a running test.
func TestProviderSpeedCheckNotConnected(t *testing.T) {
	device := newTestingSpeedCheckDevice()
	device.connected = false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	if vc.GetConnected() {
		t.Fatal("connected without a connection")
	}
	vc.TestConnectedProviders()
	device.stateLock.Lock()
	testStarts := device.testStarts
	device.stateLock.Unlock()
	if vc.GetRunning() || vc.GetTested() || testStarts != 0 || vc.GetResults().Len() != 0 {
		t.Fatalf("a test while not connected: running %t tested %t device tests %d rows %d",
			vc.GetRunning(), vc.GetTested(), testStarts, vc.GetResults().Len())
	}

	// connected: heard, with the connection's providers
	a, b := NewId(), NewId()
	func() {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		device.steps = [][]*Exit{{
			testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
			testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0),
		}}
	}()
	device.setConnected(true, a, b)
	deadline := time.After(10 * time.Second)
	for !vc.GetConnected() || vc.GetResults().Len() != 2 {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatalf("connected %t rows %d", vc.GetConnected(), vc.GetResults().Len())
		}
	}
	vc.TestConnectedProviders()
	for !slices.ContainsFunc(vc.GetResults().getAll(), func(row *ProviderSpeedResult) bool {
		return row.State == ProviderSpeedStateTestingLatency
	}) {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatal("the test did not start")
		}
	}

	// disconnected mid-test: the test ends, heard
	device.setConnected(false)
	for vc.GetConnected() || vc.GetRunning() || vc.GetResults().Len() != 0 {
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatalf("after the disconnect: connected %t running %t rows %d", vc.GetConnected(), vc.GetRunning(), vc.GetResults().Len())
		}
	}
}

// The rows carry each measurement's progress as the device reports it, never
// back within a test, one change heard per read whatever changed in it, and 1
// once a measurement is known; the default reads four times a second.
func TestProviderSpeedCheckShowsProgress(t *testing.T) {
	if defaultProviderSpeedCheckSettings().PollInterval < 250*time.Millisecond {
		t.Fatal("the rows would be heard more than four times a second")
	}
	a, b := NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b)
	progress := func(exit *Exit, latencyProgress float64, speedProgress float64) *Exit {
		exit.TestLatencyProgress = latencyProgress
		exit.TestSpeedProgress = speedProgress
		return exit
	}
	device.steps = [][]*Exit{
		{
			progress(testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0), 0.4, 0),
			progress(testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0), 0.2, 0),
		},
		// both move in one read: heard once
		{
			progress(testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0), 0.8, 0),
			progress(testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0), 0.6, 0),
		},
		{
			progress(testingProgressExit(a, 200, ProviderSpeedStateTestingSpeed, 30, 0), 1, 0.3),
			progress(testingProgressExit(b, 200, ProviderSpeedStateWaiting, 31, 0), 1, 0),
		},
		// a lower report does not move a row back
		{
			progress(testingProgressExit(a, 200, ProviderSpeedStateTestingSpeed, 30, 0), 1, 0.2),
			progress(testingProgressExit(b, 200, ProviderSpeedStateWaiting, 31, 0), 1, 0),
		},
		testingCompleted([]*Exit{
			progress(testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000), 1, 1),
			progress(testingProgressExit(b, 200, ProviderSpeedStateDone, 31, 6_000_000), 1, 1),
		}, 300),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckCompletes(t, vc, listener)
	listener.stateLock.Lock()
	heard := listener.heard
	listener.stateLock.Unlock()
	type progressPair struct {
		latency float64
		speed   float64
	}
	pairs := func(index int) []progressPair {
		values := []progressPair{}
		for _, rows := range heard {
			values = append(values, progressPair{rows[index].LatencyProgress, rows[index].SpeedProgress})
		}
		return values
	}
	// the start, one change per read that changed, the end
	if got := pairs(0); !slices.Equal(got, []progressPair{{0, 0}, {0.4, 0}, {0.8, 0}, {1, 0.3}, {1, 1}}) {
		t.Fatalf("a: %v", got)
	}
	if got := pairs(1); !slices.Equal(got, []progressPair{{0, 0}, {0.2, 0}, {0.6, 0}, {1, 0}, {1, 1}}) {
		t.Fatalf("b: %v", got)
	}
}

// Waits until the rows show state for the provider.
func testingSpeedCheckRowState(t *testing.T, vc *ProviderSpeedCheckViewController, listener *testingSpeedCheckListener, providerId *Id, state string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		for _, row := range vc.GetResults().getAll() {
			if row.ClientId.Cmp(providerId) == 0 && row.State == state {
				return
			}
		}
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatalf("the row did not reach %q", state)
		}
	}
}

// The count of changes the listener heard.
func (self *testingSpeedCheckListener) heardCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.heard)
}

// Stopping a test while its latencies run cancels the device's pass, ends the
// test with one change heard, and leaves every row waiting with nothing
// measured, slow for none.
func TestProviderSpeedCheckStopMidLatency(t *testing.T) {
	a, b := NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b)
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0),
		testingProgressExit(b, 200, ProviderSpeedStateTestingLatency, 0, 0),
	}}
	device.stoppedExits = []*Exit{
		testingProgressExit(a, 200, ProviderSpeedStateWaiting, 0, 0),
		testingProgressExit(b, 200, ProviderSpeedStateWaiting, 0, 0),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckRowState(t, vc, listener, a, ProviderSpeedStateTestingLatency)
	heardBefore := listener.heardCount()
	vc.StopTest()
	device.stateLock.Lock()
	stopCalls := device.stopCalls
	device.stateLock.Unlock()
	if vc.GetRunning() || stopCalls != 1 || listener.heardCount() != heardBefore+1 {
		t.Fatalf("running %t, device stops %d, changes heard %d", vc.GetRunning(), stopCalls, listener.heardCount()-heardBefore)
	}
	for _, row := range vc.GetResults().getAll() {
		if row.State != ProviderSpeedStateWaiting || row.HasLatency || row.LatencyProgress != 0 || row.HasSpeed || row.SpeedProgress != 0 || row.Slow {
			t.Fatalf("a row after the stop %+v", row)
		}
	}
	if vc.GetHasSlowProviders() || vc.RemoveSlowProviders() != 0 {
		t.Fatal("a stopped test made a row slow")
	}
}

// Stopping a test while a download runs keeps what was measured: the row
// downloading keeps its latency and drops its speed; the rows whose tests
// completed keep them and alone are judged, so Remove slow providers acts
// only on them.
func TestProviderSpeedCheckStopMidDownload(t *testing.T) {
	downloading, working, failed := NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(downloading, working, failed)
	device.profile = &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 4}}
	speedProgress := func(exit *Exit, latencyProgress float64, speedProgress float64) *Exit {
		exit.TestLatencyProgress = latencyProgress
		exit.TestSpeedProgress = speedProgress
		return exit
	}
	device.steps = [][]*Exit{{
		speedProgress(testingProgressExit(downloading, 200, ProviderSpeedStateTestingSpeed, 30, 0), 1, 0.4),
		speedProgress(testingProgressExit(working, 200, ProviderSpeedStateDone, 31, 6_000_000), 1, 1),
		speedProgress(testingProgressExit(failed, 200, ProviderSpeedStateDone, 32, 0), 1, 1),
	}}
	device.stoppedExits = []*Exit{
		speedProgress(testingProgressExit(downloading, 200, ProviderSpeedStateWaiting, 30, 0), 1, 0),
		speedProgress(testingProgressExit(working, 200, ProviderSpeedStateDone, 31, 6_000_000), 1, 1),
		speedProgress(testingProgressExit(failed, 200, ProviderSpeedStateDone, 32, 0), 1, 1),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckRowState(t, vc, listener, downloading, ProviderSpeedStateTestingSpeed)
	vc.StopTest()
	if vc.GetRunning() {
		t.Fatal("still running after the stop")
	}
	byId := map[string]*ProviderSpeedResult{}
	for _, row := range vc.GetResults().getAll() {
		byId[row.ClientId.String()] = row
	}
	if row := byId[downloading.String()]; row.State != ProviderSpeedStateWaiting || !row.HasLatency || row.LatencyMillis != 30 ||
		row.LatencyProgress != 1 || row.HasSpeed || row.SpeedProgress != 0 || row.Slow {
		t.Fatalf("the row downloading %+v", row)
	}
	if row := byId[working.String()]; row.State != ProviderSpeedStateDone || row.SpeedBytesPerSecond != 6_000_000 || row.Slow {
		t.Fatalf("the completed row %+v", row)
	}
	if row := byId[failed.String()]; row.State != ProviderSpeedStateDone || !row.Slow {
		t.Fatalf("the completed row with no speed %+v", row)
	}
	if removed := vc.RemoveSlowProviders(); removed != 1 {
		t.Fatalf("removed %d", removed)
	}
	device.stateLock.Lock()
	removedIds := slices.Clone(device.removed)
	device.stateLock.Unlock()
	if len(removedIds) != 1 || removedIds[0].Cmp(failed) != 0 {
		t.Fatalf("removed %v", removedIds)
	}
}

// A stop with no test running does nothing: no device call, no change heard.
func TestProviderSpeedCheckStopWhenIdle(t *testing.T) {
	a := NewId()
	device := newTestingSpeedCheckDevice(a)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.StopTest()
	vc.StopTest()
	device.stateLock.Lock()
	stopCalls := device.stopCalls
	device.stateLock.Unlock()
	if vc.GetRunning() || stopCalls != 0 || listener.heardCount() != 0 {
		t.Fatalf("running %t, device stops %d, changes heard %d", vc.GetRunning(), stopCalls, listener.heardCount())
	}
	if rows := vc.GetResults().getAll(); len(rows) != 1 || rows[0].State != ProviderSpeedStateWaiting {
		t.Fatalf("rows %+v", rows)
	}
}

// After a stop a test starts cleanly: the device starts a new pass, every row
// waits again, and the new pass's progress and results show.
func TestProviderSpeedCheckTestAfterStopStartsCleanly(t *testing.T) {
	a := NewId()
	device := newTestingSpeedCheckDevice(a)
	device.steps = [][]*Exit{{testingProgressExit(a, 200, ProviderSpeedStateTestingLatency, 0, 0)}}
	device.stoppedExits = []*Exit{testingCompleted([]*Exit{testingProgressExit(a, 200, ProviderSpeedStateWaiting, 0, 0)}, 250)[0]}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckRowState(t, vc, listener, a, ProviderSpeedStateTestingLatency)
	vc.StopTest()

	// the next pass: started after the stopped one
	func() {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		device.exits = slices.Clone(device.stoppedExits)
		device.steps = [][]*Exit{
			{testingProgressExit(a, 300, ProviderSpeedStateTestingLatency, 0, 0)},
			testingCompleted([]*Exit{testingProgressExit(a, 300, ProviderSpeedStateDone, 30, 5_000_000)}, 400),
		}
	}()
	vc.TestConnectedProviders()
	if !vc.GetRunning() {
		t.Fatal("the test after the stop did not start")
	}
	testingSpeedCheckCompletes(t, vc, listener)
	device.stateLock.Lock()
	testStarts := device.testStarts
	device.stateLock.Unlock()
	rows := vc.GetResults().getAll()
	if testStarts != 2 || len(rows) != 1 || rows[0].State != ProviderSpeedStateDone || rows[0].SpeedBytesPerSecond != 5_000_000 {
		t.Fatalf("device tests %d, rows %+v", testStarts, rows)
	}
}

// The test's download is a provider's speed, over the goodput connect
// measured from its traffic; without one the goodput stands.
func TestProviderSpeedPrefersTheTestDownload(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	downloaded, idle := NewId(), NewId()
	exits := []*Exit{
		{ProviderClientId: downloaded, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 30,
			TestSpeedBytesPerSecond: 9_000_000, GoodputBytesPerSecond: 1_000},
		{ProviderClientId: idle, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 30,
			GoodputBytesPerSecond: 3_000_000},
	}
	results := providerSpeedResults(exits, 1000, nil, settings)
	if results[0].SpeedBytesPerSecond != 9_000_000 || !results[0].HasSpeed {
		t.Fatalf("the download did not stand: %+v", results[0])
	}
	if results[1].SpeedBytesPerSecond != 3_000_000 || !results[1].HasSpeed {
		t.Fatalf("the goodput did not stand without a download: %+v", results[1])
	}
	// a download from before the test is not this test's
	stale := []*Exit{{ProviderClientId: downloaded, TestedMillis: 900, TestSpeedBytesPerSecond: 9_000_000}}
	if result := providerSpeedResults(stale, 1000, nil, settings)[0]; result.HasSpeed {
		t.Fatalf("an earlier test's download was taken: %+v", result)
	}
}

// Once any provider has a download, only downloads compare: a provider whose
// download did not measure is not slow for the little it carried, and is
// still slow for its latency.
func TestProviderSpeedComparesDownloadsOnly(t *testing.T) {
	settings := defaultProviderSpeedCheckSettings()
	a, b, c, d := NewId(), NewId(), NewId(), NewId()
	exits := []*Exit{
		{ProviderClientId: a, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 30, TestSpeedBytesPerSecond: 5_000_000},
		{ProviderClientId: b, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 32, TestSpeedBytesPerSecond: 6_000_000},
		// carried little, never downloaded
		{ProviderClientId: c, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 31, GoodputBytesPerSecond: 50_000},
		// never downloaded, far away
		{ProviderClientId: d, TestedMillis: 2000, TestSampleCount: 5, TestLatencyMillis: 400, GoodputBytesPerSecond: 50_000},
	}
	results := providerSpeedResults(exits, 1000, nil, settings)
	slow := map[connect.Id]bool{}
	for _, result := range results {
		slow[result.ClientId.toConnectId()] = result.Slow
	}
	if slow[a.toConnectId()] || slow[b.toConnectId()] || slow[c.toConnectId()] || !slow[d.toConnectId()] {
		t.Fatalf("slow %v", slow)
	}
	if !results[2].HasSpeed || results[2].SpeedBytesPerSecond != 50_000 {
		t.Fatalf("the goodput is not shown: %+v", results[2])
	}
	removed := slowProvidersToRemove(results, 1, nil)
	if len(removed) != 1 || removed[0].toConnectId() != d.toConnectId() {
		t.Fatalf("removed %v", removed)
	}
}

// A legacy provider's row is done at once with its latency and Legacy, no
// speed and no goodput, in the warning tone and not slow; "Remove slow and
// legacy providers" removes it with the slow one, below the connection's
// fewest as for every provider that does not work (owner, 2026-12-07: "Remove
// dead ones anyway"); the providers that answered are untouched.
func TestProviderSpeedCheckShowsALegacyProviderNotSupportedAndRemovesIt(t *testing.T) {
	a, b, slow, legacy := NewId(), NewId(), NewId(), NewId()
	device := newTestingSpeedCheckDevice(a, b, slow, legacy)
	device.profile = &PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: &WindowSizeSettings{WindowSizeMin: 4}}
	legacyExit := testingProgressExit(legacy, 200, ProviderSpeedStateDone, 35, 0)
	legacyExit.TestLegacy = true
	legacyExit.TestSpeedProgress = 1
	legacyExit.GoodputBytesPerSecond = 2_000_000
	// the pass runs, the legacy provider already known, until the test moves
	// the device on
	device.steps = [][]*Exit{{
		testingProgressExit(a, 200, ProviderSpeedStateTestingSpeed, 30, 0),
		testingProgressExit(b, 200, ProviderSpeedStateWaiting, 31, 0),
		testingProgressExit(slow, 200, ProviderSpeedStateWaiting, 32, 0),
		legacyExit,
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	// legacy, not supported, while the test still runs
	testingSpeedCheckRowState(t, vc, listener, legacy, ProviderSpeedStateDone)
	if !vc.GetRunning() {
		t.Fatal("the test ended with providers still being measured")
	}
	for _, row := range vc.GetResults().getAll() {
		if row.ClientId.Cmp(legacy) == 0 && (!row.Legacy || row.State != ProviderSpeedStateDone || row.Tone != ProviderSpeedToneWarning) {
			t.Fatalf("the legacy provider while the test runs: %+v", row)
		}
	}
	device.setSteps([][]*Exit{testingCompleted([]*Exit{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 31, 6_000_000),
		testingProgressExit(slow, 200, ProviderSpeedStateDone, 32, 500_000),
		legacyExit,
	}, 300)})
	testingSpeedCheckCompletes(t, vc, listener)
	for _, row := range vc.GetResults().getAll() {
		switch {
		case row.ClientId.Cmp(legacy) == 0:
			if !row.Legacy || row.Slow || row.HasSpeed || !row.HasLatency || row.State != ProviderSpeedStateDone ||
				row.Tone != ProviderSpeedToneWarning || row.Indicator != ProviderSpeedIndicatorNone {
				t.Fatalf("the legacy provider: %+v", row)
			}
		case row.ClientId.Cmp(slow) == 0:
			if !row.Slow || row.Legacy {
				t.Fatalf("the slow provider: %+v", row)
			}
		default:
			if row.Slow || row.Legacy || !row.HasSpeed {
				t.Fatalf("a provider that answered: %+v", row)
			}
		}
	}
	if !vc.GetHasSlowProviders() {
		t.Fatal("nothing for Remove slow and legacy providers")
	}
	// legacy first; then the slow one, which works, only while the fewest
	// (4) remain: a removal that keeps the fewest removes the legacy one alone
	if removed := vc.RemoveSlowProviders(); removed != 1 || !slices.Equal(device.removedIds(), []string{legacy.String()}) {
		t.Fatalf("removed %d: %v", removed, device.removedIds())
	}
}

// With the connection's fewest at its default, Remove slow and legacy
// providers removes both, the legacy provider first.
func TestRemoveSlowProvidersRemovesTheLegacyAndTheSlow(t *testing.T) {
	a, b, c, slow, legacy := NewId(), NewId(), NewId(), NewId(), NewId()
	legacyExit := testingProgressExit(legacy, 200, ProviderSpeedStateDone, 35, 0)
	legacyExit.TestLegacy = true
	device := newTestingSpeedCheckDevice(a, b, c, slow, legacy)
	vc := testingCompletedSpeedCheck(t, device, []*Exit{
		testingProgressExit(a, 200, ProviderSpeedStateDone, 30, 5_000_000),
		testingProgressExit(b, 200, ProviderSpeedStateDone, 31, 6_000_000),
		testingProgressExit(c, 200, ProviderSpeedStateDone, 32, 5_500_000),
		testingProgressExit(slow, 200, ProviderSpeedStateDone, 33, 400_000),
		legacyExit,
	})
	if removed := vc.RemoveSlowProviders(); removed != 2 || !slices.Equal(device.removedIds(), []string{legacy.String(), slow.String()}) {
		t.Fatalf("removed %d: %v", removed, device.removedIds())
	}
}

// While a download connects, before its first byte, its row shows the
// spinner and no ring; with data, the ring at the bytes' progress.
func TestProviderSpeedCheckDrawsTheSpinnerWhileADownloadConnects(t *testing.T) {
	a := NewId()
	device := newTestingSpeedCheckDevice(a)
	connecting := testingProgressExit(a, 200, ProviderSpeedStateTestingSpeed, 30, 0)
	connecting.TestSpeedConnecting = true
	connecting.TestLatencyProgress = 1
	device.steps = [][]*Exit{{connecting}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckRowState(t, vc, listener, a, ProviderSpeedStateTestingSpeed)
	if row := vc.GetResults().Get(0); row.Indicator != ProviderSpeedIndicatorSpinner || row.IndicatorProgress != 0 {
		t.Fatalf("connecting: %+v", row)
	}
	receiving := testingProgressExit(a, 200, ProviderSpeedStateTestingSpeed, 30, 0)
	receiving.TestLatencyProgress = 1
	receiving.TestSpeedProgress = 0.3
	device.setSteps([][]*Exit{{receiving}})
	deadline := time.After(10 * time.Second)
	for {
		if row := vc.GetResults().Get(0); row.Indicator == ProviderSpeedIndicatorRing {
			if row.IndicatorProgress != 0.3 {
				t.Fatalf("receiving: %+v", row)
			}
			break
		}
		select {
		case <-listener.changes:
		case <-deadline:
			t.Fatal("the ring never showed once data came")
		}
	}
}

// A test takes only the exits of its own run: a device with runs tags its
// pass's exits with the test's run, and an earlier pass, finished, still in
// the device's last read with a run of its own, is not taken for it.
func TestProviderSpeedCheckTakesOnlyTheExitsOfItsRun(t *testing.T) {
	a := NewId()
	device := newTestingSpeedCheckDevice(a)
	earlier := testingCompleted([]*Exit{testingProgressExit(a, 900, ProviderSpeedStateDone, 20, 1_000_000)}, 950)
	earlier[0].TestRunId = 7
	device.steps = [][]*Exit{
		earlier,
		{testingProgressExit(a, 100, ProviderSpeedStateTestingLatency, 0, 0)},
		testingCompleted([]*Exit{testingProgressExit(a, 100, ProviderSpeedStateDone, 30, 5_000_000)}, 150),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckCompletes(t, vc, listener)
	if row := vc.GetResults().Get(0); row.SpeedBytesPerSecond != 5_000_000 || row.LatencyMillis != 30 {
		t.Fatalf("the test ended with %+v: not its own run's results", row)
	}
	if !slices.Contains(listener.states(a), ProviderSpeedStateTestingLatency) {
		t.Fatalf("a's states %v: the test never showed its own pass running", listener.states(a))
	}
}

// A device whose pass already runs answers that pass's run, and the test
// follows it.
func TestProviderSpeedCheckFollowsThePassAlreadyRunning(t *testing.T) {
	a := NewId()
	device := newTestingSpeedCheckDevice(a)
	device.runningRunId = 9
	device.steps = [][]*Exit{
		{testingProgressExit(a, 100, ProviderSpeedStateTestingSpeed, 30, 0)},
		testingCompleted([]*Exit{testingProgressExit(a, 100, ProviderSpeedStateDone, 30, 4_000_000)}, 150),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	vc.TestConnectedProviders()
	testingSpeedCheckCompletes(t, vc, listener)
	if row := vc.GetResults().Get(0); row.SpeedBytesPerSecond != 4_000_000 {
		t.Fatalf("the running pass's results were not followed: %+v", row)
	}
}
