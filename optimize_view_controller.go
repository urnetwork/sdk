//go:build !ios_extension && !sidecar_page

package sdk

// optimize_view_controller.go -- the connect screen's Optimize control, under
// "connected to N providers" (owner, 2026-12-26: "a subtle "optimize" button",
// with "a spinner to show the overall progress").
//
// The run lives in the device (device_optimize.go) and starts by itself for
// each new window, also while no screen is open. This view controller reads
// it and passes the tap on, with no rule of its own: opened during a run it
// shows that run at once, and neither Stop nor Close ends one. OptimizeSnapshot
// is everything the apps draw. They keep the
// control's space at all times, draw it by State and TextKey, enable it by
// CanTap, and have no timers of their own.
//
// On a hosted device an open controller also says that somebody is there: only
// then does the device start a new window's run by itself.

import (
	"context"
	"sync"

	"github.com/urnetwork/connect"
)

// The localization keys of the control's text (OptimizeSnapshot.TextKey).
const (
	optimizeTextKeyReady   = "connect_optimize"
	optimizeTextKeyRunning = "connect_optimizing"
	// a plural on RemovedCount
	optimizeTextKeyRemoved = "connect_optimize_removed"
	optimizeTextKeyNone    = "connect_optimize_none"
	optimizeTextKeyFailed  = "connect_optimize_failed"
)

// What the Optimize control shows.
type OptimizeSnapshot struct {
	// A later one each time the rest changes.
	Version int64
	// false: draw nothing and read nothing out. Its space stays.
	Shown bool
	// an OptimizeState* value
	State string
	// Optimize starts a run now
	CanTap bool
	// the whole run, 0 to 1, never back; 0 unless running
	Progress float64
	// the run started by itself, for a screen reader to stay quiet
	Automatic bool
	// an OptimizeResult* value, "" unless done
	Result string
	// how many providers the run removed, 0 unless done
	RemovedCount int
	// the localization key of its text, "" for none
	TextKey string
}

// fires on every change of the snapshot, one at a time. Called with no lock
// held.
type OptimizeListener interface {
	OptimizeChanged(snapshot *OptimizeSnapshot)
}

// What the control reads of a device and asks of it. DeviceLocal and
// DeviceRemote both have it.
type optimizeViewControllerDevice interface {
	GetOptimizeStatus() *OptimizeStatus
	AddOptimizeStatusChangeListener(listener OptimizeStatusChangeListener) Sub
	Optimize()
}

// Safe for concurrent use.
type OptimizeViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device optimizeViewControllerDevice

	// the device changed
	monitor   *connect.Monitor
	versions  snapshotVersions
	listeners *connect.CallbackList[OptimizeListener]

	stateLock sync.Mutex
	snapshot  OptimizeSnapshot
	statusSub Sub
}

func newOptimizeViewController(ctx context.Context, device optimizeViewControllerDevice) *OptimizeViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	self := &OptimizeViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		device:    device,
		monitor:   connect.NewMonitor(),
		listeners: connect.NewCallbackList[OptimizeListener](),
	}
	// listens before it reads, so a change in between is not missed
	self.statusSub = device.AddOptimizeStatusChangeListener(optimizeViewControllerStatusListener{self})
	update := self.monitor.NotifyChannel()
	self.refresh()
	go connect.HandleError(func() {
		self.run(update)
	})
	return self
}

type optimizeViewControllerStatusListener struct {
	viewController *OptimizeViewController
}

func (self optimizeViewControllerStatusListener) OptimizeStatusChanged(status *OptimizeStatus) {
	self.viewController.monitor.NotifyAll()
}

// Takes each change of the device and tells the listeners, until closed. update
// is the changes since the snapshot was last read.
func (self *OptimizeViewController) run(update <-chan struct{}) {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-update:
		}
		update = self.monitor.NotifyChannel()
		if !self.refresh() {
			continue
		}
		for _, listener := range self.listeners.Get() {
			if self.ctx.Err() != nil {
				return
			}
			connect.HandleError(func() {
				listener.OptimizeChanged(self.GetSnapshot())
			})
		}
	}
}

// Reads the device. Returns whether the snapshot changed.
func (self *OptimizeViewController) refresh() bool {
	snapshot := optimizeSnapshot(self.device.GetOptimizeStatus())
	snapshot.Version = self.versions.of(snapshot)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.snapshot == snapshot {
		return false
	}
	self.snapshot = snapshot
	return true
}

// The device's status with the key of its text.
func optimizeSnapshot(status *OptimizeStatus) OptimizeSnapshot {
	if status == nil || !status.Supported || status.State == OptimizeStateHidden {
		return OptimizeSnapshot{State: OptimizeStateHidden}
	}
	snapshot := OptimizeSnapshot{
		Shown:        true,
		State:        status.State,
		CanTap:       status.CanTap,
		Progress:     status.Progress,
		Automatic:    status.Automatic,
		Result:       status.Result,
		RemovedCount: status.RemovedCount,
	}
	switch status.State {
	case OptimizeStateWaiting:
	case OptimizeStateReady:
		snapshot.TextKey = optimizeTextKeyReady
	case OptimizeStateRunning:
		snapshot.TextKey = optimizeTextKeyRunning
	case OptimizeStateDone:
		switch status.Result {
		case OptimizeResultRemoved:
			snapshot.TextKey = optimizeTextKeyRemoved
		case OptimizeResultNone:
			snapshot.TextKey = optimizeTextKeyNone
		case OptimizeResultFailed:
			snapshot.TextKey = optimizeTextKeyFailed
		}
	default:
		// a state of a later device process
		return OptimizeSnapshot{State: OptimizeStateHidden}
	}
	return snapshot
}

func (self *OptimizeViewController) Start() {}

// Stop ends nothing: a run is the device's.
func (self *OptimizeViewController) Stop() {}

// Close ends the view controller, not a run.
func (self *OptimizeViewController) Close() {
	self.cancel()
	self.statusSub.Close()
}

// GetSnapshot is what the control shows now, whole from the start and never
// nil.
func (self *OptimizeViewController) GetSnapshot() *OptimizeSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	snapshot := self.snapshot
	return &snapshot
}

func (self *OptimizeViewController) AddListener(listener OptimizeListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Optimize starts a run: the control's tap. Nothing happens unless CanTap.
// Returns at once.
func (self *OptimizeViewController) Optimize() {
	if !self.GetSnapshot().CanTap {
		return
	}
	// a remote device asks its device process
	go connect.HandleError(self.device.Optimize)
}
