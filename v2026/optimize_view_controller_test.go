//go:build !ios_extension

package sdk

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A device whose Optimize status and connection the test sets.
type testingOptimizeDevice struct {
	stateLock       sync.Mutex
	status          OptimizeStatus
	statusListeners *connect.CallbackList[OptimizeStatusChangeListener]
	taps            chan struct{}
}

func newTestingOptimizeDevice(status OptimizeStatus) *testingOptimizeDevice {
	return &testingOptimizeDevice{
		status:          status,
		statusListeners: connect.NewCallbackList[OptimizeStatusChangeListener](),
		taps:            make(chan struct{}, 8),
	}
}

func (self *testingOptimizeDevice) GetOptimizeStatus() *OptimizeStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	status := self.status
	return &status
}

func (self *testingOptimizeDevice) AddOptimizeStatusChangeListener(listener OptimizeStatusChangeListener) Sub {
	callbackId := self.statusListeners.Add(listener)
	return newSub(func() {
		self.statusListeners.Remove(callbackId)
	})
}

func (self *testingOptimizeDevice) Optimize() {
	self.taps <- struct{}{}
}

func (self *testingOptimizeDevice) set(status OptimizeStatus) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.status = status
	}()
	for _, listener := range self.statusListeners.Get() {
		listener.OptimizeStatusChanged(&status)
	}
}

type testingOptimizeListener struct {
	snapshots chan *OptimizeSnapshot
}

func (self *testingOptimizeListener) OptimizeChanged(snapshot *OptimizeSnapshot) {
	self.snapshots <- snapshot
}

func (self *testingOptimizeListener) next(t *testing.T) *OptimizeSnapshot {
	t.Helper()
	select {
	case snapshot := <-self.snapshots:
		return snapshot
	case <-time.After(15 * time.Second):
		t.Fatal("no snapshot arrived")
		return nil
	}
}

// Everything the apps draw follows from the status: whether it shows, its
// text, and whether it can be tapped.
func TestOptimizeSnapshot(t *testing.T) {
	for _, c := range []struct {
		status *OptimizeStatus
		want   OptimizeSnapshot
	}{
		{status: nil, want: OptimizeSnapshot{State: OptimizeStateHidden}},
		// an older device process
		{status: &OptimizeStatus{State: OptimizeStateReady, CanTap: true}, want: OptimizeSnapshot{State: OptimizeStateHidden}},
		{status: &OptimizeStatus{Supported: true, State: OptimizeStateHidden}, want: OptimizeSnapshot{State: OptimizeStateHidden}},
		{status: &OptimizeStatus{Supported: true, State: "later"}, want: OptimizeSnapshot{State: OptimizeStateHidden}},
		{status: &OptimizeStatus{Supported: true, State: OptimizeStateWaiting}, want: OptimizeSnapshot{Shown: true, State: OptimizeStateWaiting}},
		{
			status: &OptimizeStatus{Supported: true, State: OptimizeStateReady, CanTap: true},
			want:   OptimizeSnapshot{Shown: true, State: OptimizeStateReady, CanTap: true, TextKey: "connect_optimize"},
		},
		{
			status: &OptimizeStatus{Supported: true, State: OptimizeStateRunning, Progress: 0.5, Automatic: true, TestRunId: 7},
			want:   OptimizeSnapshot{Shown: true, State: OptimizeStateRunning, Progress: 0.5, Automatic: true, TextKey: "connect_optimizing"},
		},
		{
			status: &OptimizeStatus{Supported: true, State: OptimizeStateDone, Result: OptimizeResultRemoved, RemovedCount: 2},
			want:   OptimizeSnapshot{Shown: true, State: OptimizeStateDone, Result: OptimizeResultRemoved, RemovedCount: 2, TextKey: "connect_optimize_removed"},
		},
		{
			status: &OptimizeStatus{Supported: true, State: OptimizeStateDone, Result: OptimizeResultNone},
			want:   OptimizeSnapshot{Shown: true, State: OptimizeStateDone, Result: OptimizeResultNone, TextKey: "connect_optimize_none"},
		},
		{
			status: &OptimizeStatus{Supported: true, State: OptimizeStateDone, Result: OptimizeResultFailed},
			want:   OptimizeSnapshot{Shown: true, State: OptimizeStateDone, Result: OptimizeResultFailed, TextKey: "connect_optimize_failed"},
		},
	} {
		if snapshot := optimizeSnapshot(c.status); snapshot != c.want {
			t.Fatalf("%+v shows %+v, not %+v", c.status, snapshot, c.want)
		}
	}
}

// A view controller opened during a run shows it at once, follows it to its
// result, and leaves it alone when it stops and closes.
func TestOptimizeViewControllerFollowsTheDevice(t *testing.T) {
	device := newTestingOptimizeDevice(OptimizeStatus{Supported: true, State: OptimizeStateRunning, Progress: 0.4, Automatic: true})
	vc := newOptimizeViewController(context.Background(), device)
	vc.Start()
	snapshot := vc.GetSnapshot()
	if !snapshot.Shown || snapshot.State != OptimizeStateRunning || snapshot.Progress != 0.4 || snapshot.Version == 0 {
		t.Fatalf("opened with %+v", snapshot)
	}
	listener := &testingOptimizeListener{snapshots: make(chan *OptimizeSnapshot, 16)}
	sub := vc.AddListener(listener)
	defer sub.Close()

	device.set(OptimizeStatus{Supported: true, State: OptimizeStateRunning, Progress: 0.6, Automatic: true})
	if next := listener.next(t); next.Progress != 0.6 || next.Version <= snapshot.Version {
		t.Fatalf("then %+v", next)
	}
	// a tap that can't be taken is not passed on
	vc.Optimize()

	device.set(OptimizeStatus{Supported: true, State: OptimizeStateReady, CanTap: true})
	if next := listener.next(t); !next.CanTap {
		t.Fatalf("then %+v", next)
	}
	vc.Optimize()
	select {
	case <-device.taps:
	case <-time.After(15 * time.Second):
		t.Fatal("the tap did not reach the device")
	}
	if len(device.taps) != 0 {
		t.Fatal("two taps for one")
	}

	device.set(OptimizeStatus{Supported: true, State: OptimizeStateHidden})
	if next := listener.next(t); next.Shown || next.CanTap {
		t.Fatalf("disconnected %+v", next)
	}
	vc.Stop()
	vc.Close()
	if len(device.statusListeners.Get()) != 0 {
		t.Fatal("a closed view controller still listens")
	}
	if len(device.taps) != 0 {
		t.Fatal("closing asked the device for something")
	}
}

// The speed check's device with an Optimize of its own.
type testingOptimizeSpeedCheckDevice struct {
	*testingSpeedCheckDevice
	optimize *testingOptimizeDevice
}

func (self *testingOptimizeSpeedCheckDevice) GetOptimizeStatus() *OptimizeStatus {
	return self.optimize.GetOptimizeStatus()
}

func (self *testingOptimizeSpeedCheckDevice) AddOptimizeStatusChangeListener(listener OptimizeStatusChangeListener) Sub {
	return self.optimize.AddOptimizeStatusChangeListener(listener)
}

// The device's own run shows in the Advanced editor as a test, its rows
// filling, and neither starts a pass there nor is stopped once the rows have
// their results: Optimize goes on with it.
func TestProviderSpeedCheckShowsARunOfOptimize(t *testing.T) {
	a := NewId()
	device := &testingOptimizeSpeedCheckDevice{
		testingSpeedCheckDevice: newTestingSpeedCheckDevice(a),
		optimize:                newTestingOptimizeDevice(OptimizeStatus{Supported: true, State: OptimizeStateReady}),
	}
	// the pass runs already, started by the device
	device.runId = 9
	device.testing = true
	device.steps = [][]*Exit{
		{testingProgressExit(a, 100, ProviderSpeedStateTestingSpeed, 30, 0)},
		// its row has its result while the pass goes on
		{testingProgressExit(a, 100, ProviderSpeedStateDone, 30, 4_000_000)},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newProviderSpeedCheckViewControllerWithDevice(ctx, device, testingSpeedCheckSettings())
	defer vc.Close()
	listener := newTestingSpeedCheckListener(vc)
	sub := vc.AddListener(listener)
	defer sub.Close()

	running := OptimizeStatus{Supported: true, State: OptimizeStateRunning, Automatic: true, TestRunId: 9}
	device.optimize.set(running)
	testingSpeedCheckCompletes(t, vc, listener)
	if row := vc.GetResults().Get(0); row.SpeedBytesPerSecond != 4_000_000 {
		t.Fatalf("the run's results were not followed: %+v", row)
	}
	device.stateLock.Lock()
	testStarts, stopCalls := device.testStarts, device.stopCalls
	device.stateLock.Unlock()
	if testStarts != 0 || stopCalls != 0 {
		t.Fatalf("started %d passes and stopped %d", testStarts, stopCalls)
	}
	// the same run told again is not a new test
	if vc.joinsRun(9) {
		t.Fatal("a run is joined twice")
	}
}
