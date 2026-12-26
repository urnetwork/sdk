//go:build !ios_extension

// The tests of connect_grid_reconcile_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of connect_grid_reconcile_test.go
// builds there.
package sdk

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// TestConnectGridReconcile verifies the grid self-heals from lost events: a
// non-terminal point whose terminal event was lost is reclaimed on reconcile,
// a point whose add was lost appears, and a live point is untouched.
func TestConnectGridReconcile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vc := newTestingConnectViewController(ctx)

	settings := &connectGridSettings{
		MinSideLength:    16,
		ExpandFraction:   1.5,
		RemoveTimeout:    100 * time.Millisecond,
		ReconcileTimeout: 300 * time.Millisecond,
	}
	grid := newConnectGrid(ctx, vc, settings)
	defer grid.close()

	monitor := newTestingGridWindowMonitor()
	grid.listenToWindow(monitor)

	a := connect.NewId()
	b := connect.NewId()
	c := connect.NewId()

	// a and b in evaluation, delivered through the normal event path
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		a: {ClientId: a, State: connect.ProviderStateInEvaluation},
		b: {ClientId: b, State: connect.ProviderStateInEvaluation},
	})

	getPoint := func(clientId connect.Id) *ProviderGridPoint {
		return grid.GetProviderGridPointByClientId(newId(clientId))
	}

	if n := grid.GetProviderGridPointList().Len(); n != 2 {
		t.Fatalf("expected 2 points, got %d", n)
	}

	// simulate lost events: a's terminal event and c's add never reached the
	// grid. the monitor's retained state is now {b: InEvaluation, c: Added}
	monitor.setRetained(map[connect.Id]*connect.ProviderEvent{
		b: {ClientId: b, State: connect.ProviderStateInEvaluation},
		c: {ClientId: c, State: connect.ProviderStateAdded},
	})

	// within a reconcile period + remove timeout: a is reclaimed, c appears,
	// b remains live
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if getPoint(a) == nil && getPoint(c) != nil && getPoint(b) != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if p := getPoint(a); p != nil {
		t.Errorf("expected a's point reclaimed after reconcile, still present state=%s endTime=%v", p.State, p.EndTime)
	}
	if p := getPoint(c); p == nil {
		t.Errorf("expected c's point added by reconcile")
	} else if p.State != ProviderStateAdded {
		t.Errorf("expected c Added, got %s", p.State)
	}
	if p := getPoint(b); p == nil {
		t.Errorf("expected b's point kept by reconcile")
	} else {
		if p.State != ProviderStateInEvaluation {
			t.Errorf("expected b InEvaluation, got %s", p.State)
		}
		if p.EndTime != nil {
			t.Errorf("expected b not scheduled for removal")
		}
	}
}

// TestConnectGridReconcileFreezeWhenUnavailable verifies the grid freezes rather
// than drains when the monitor state is unreadable (e.g. the rpc to the remote
// device is down): reconcile skips, the dots stay, and once the monitor is
// readable again the reconcile resumes healing.
func TestConnectGridReconcileFreezeWhenUnavailable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vc := newTestingConnectViewController(ctx)

	settings := &connectGridSettings{
		MinSideLength:    16,
		ExpandFraction:   1.5,
		RemoveTimeout:    100 * time.Millisecond,
		ReconcileTimeout: 200 * time.Millisecond,
	}
	grid := newConnectGrid(ctx, vc, settings)
	defer grid.close()

	monitor := newTestingGridWindowMonitor()
	grid.listenToWindow(monitor)

	a := connect.NewId()
	b := connect.NewId()
	monitor.emit(map[connect.Id]*connect.ProviderEvent{
		a: {ClientId: a, State: connect.ProviderStateInEvaluation},
		b: {ClientId: b, State: connect.ProviderStateAdded},
	})
	if n := grid.GetProviderGridPointList().Len(); n != 2 {
		t.Fatalf("expected 2 points, got %d", n)
	}

	// the monitor becomes unreadable (rpc down) and its retained state is
	// cleared. the grid must FREEZE: reconcile skips, both dots stay.
	monitor.setUnavailable(true)
	monitor.setRetained(map[connect.Id]*connect.ProviderEvent{})

	time.Sleep(1 * time.Second) // several reconcile + remove periods
	if n := grid.GetProviderGridPointList().Len(); n != 2 {
		t.Fatalf("expected the grid frozen at 2 points while unavailable, got %d", n)
	}

	// the monitor is readable again: reconcile resumes, and with an empty
	// retained state both dots are reclaimed
	monitor.setUnavailable(false)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if grid.GetProviderGridPointList().Len() == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := grid.GetProviderGridPointList().Len(); n != 0 {
		t.Errorf("expected the grid reclaimed after the monitor became readable, got %d points", n)
	}
}

// The grid keeps its points in a map. Each reading lists them in client id
// order, so points that did not change read the same.
func TestConnectGridListsPointsInIdOrder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	grid := newConnectGridWithDefaults(ctx, newTestingConnectViewController(ctx))
	defer grid.close()
	monitor := newTestingGridWindowMonitor()
	grid.listenToWindow(monitor)
	providerEvents := map[connect.Id]*connect.ProviderEvent{}
	for range 100 {
		clientId := connect.NewId()
		providerEvents[clientId] = &connect.ProviderEvent{ClientId: clientId, State: connect.ProviderStateAdded}
	}
	monitor.emit(providerEvents)

	for range 20 {
		points := grid.GetProviderGridPointList().getAll()
		connect.AssertEqual(t, len(points), 100)
		if !slices.IsSortedFunc(points, func(a *ProviderGridPoint, b *ProviderGridPoint) int {
			return a.ClientId.Cmp(b.ClientId)
		}) {
			t.Fatal("the points are not listed in client id order")
		}
	}
}

// The points' list costs only the list: 100 points read 200 times, the bytes
// a call allocates through the getter stay under its ceiling
// (judgeScratchDeviceCeiling), and the calls keep nothing. The apps read the
// list at each change of the grid, and the desktop apps at each poll of their
// stats.
func TestMemoryBoundScratchConnectGridPointList(t *testing.T) {
	scratchDeviceSkipCeilingUnderRace(t)
	if scratchDeviceInFreshProcess(t) {
		return
	}
	scratchDeviceProfileEveryAllocation()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	grid := newConnectGridWithDefaults(ctx, newTestingConnectViewController(ctx))
	defer grid.close()
	monitor := newTestingGridWindowMonitor()
	grid.listenToWindow(monitor)
	providerEvents := map[connect.Id]*connect.ProviderEvent{}
	for range 100 {
		clientId := connect.NewId()
		providerEvents[clientId] = &connect.ProviderEvent{ClientId: clientId, State: connect.ProviderStateAdded}
	}
	monitor.emit(providerEvents)
	connect.AssertEqual(t, grid.GetProviderGridPointList().Len(), 100)

	const count = 200
	// a call that kept anything would keep it count times
	const keptAllowance = 1024
	before := scratchDeviceReadAllocProfile()
	for range count {
		grid.GetProviderGridPointList()
	}
	after := scratchDeviceReadAllocProfile()
	sites := scratchDeviceSitesThrough(scratchDeviceWithoutHelpers(after.since(before)),
		"github.com/urnetwork/sdk/v2026.(*ConnectGrid).GetProviderGridPointList")
	allocBytes, allocObjects, inUseBytes := scratchDeviceSitesSum(sites)
	byteCount := float64(allocBytes) / count
	t.Logf("GetProviderGridPointList with 100 points: %s and %.1f objects a call, %d bytes in use after; top call sites:\n%s",
		scratchDeviceKib(byteCount), float64(allocObjects)/count, inUseBytes, scratchDeviceTopCallSites(sites, 6))
	judgeScratchDeviceCeiling(t, "a call of GetProviderGridPointList with 100 points", byteCount, 13392)
	if keptAllowance < inUseBytes {
		t.Errorf("%d calls of GetProviderGridPointList keep %d bytes", count, inUseBytes)
	}
}
