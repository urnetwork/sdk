package sdk

import (
	"sync"

	"github.com/urnetwork/connect/v2026"
)

// testing_gridWindowMonitor is a windowMonitor with a controllable retained
// event map, so tests can simulate events lost between the monitor and the grid.
type testing_gridWindowMonitor struct {
	mu                sync.Mutex
	windowExpandEvent connect.WindowExpandEvent
	providerEvents    map[connect.Id]*connect.ProviderEvent
	callbacks         map[int]connect.MonitorEventFunction
	nextCallbackId    int
	// simulates the rpc to a remote device being down
	unavailable bool
}

func newTestingGridWindowMonitor() *testing_gridWindowMonitor {
	return &testing_gridWindowMonitor{
		windowExpandEvent: connect.WindowExpandEvent{TargetSize: 2, MinSatisfied: false},
		providerEvents:    map[connect.Id]*connect.ProviderEvent{},
		callbacks:         map[int]connect.MonitorEventFunction{},
	}
}

func (self *testing_gridWindowMonitor) setUnavailable(unavailable bool) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.unavailable = unavailable
}

// windowMonitorWithAvailability
func (self *testing_gridWindowMonitor) EventsWithAvailability() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent, bool) {
	unavailable := func() bool {
		self.mu.Lock()
		defer self.mu.Unlock()
		return self.unavailable
	}()
	if unavailable {
		return &connect.WindowExpandEvent{}, map[connect.Id]*connect.ProviderEvent{}, false
	}
	windowExpandEvent, providerEvents := self.Events()
	return windowExpandEvent, providerEvents, true
}

func (self *testing_gridWindowMonitor) AddMonitorEventCallback(monitorEventCallback connect.MonitorEventFunction) func() {
	self.mu.Lock()
	defer self.mu.Unlock()
	callbackId := self.nextCallbackId
	self.nextCallbackId += 1
	self.callbacks[callbackId] = monitorEventCallback
	return func() {
		self.mu.Lock()
		defer self.mu.Unlock()
		delete(self.callbacks, callbackId)
	}
}

func (self *testing_gridWindowMonitor) Events() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent) {
	self.mu.Lock()
	defer self.mu.Unlock()
	windowExpandEvent := self.windowExpandEvent
	providerEvents := map[connect.Id]*connect.ProviderEvent{}
	for clientId, providerEvent := range self.providerEvents {
		providerEvents[clientId] = providerEvent
	}
	return &windowExpandEvent, providerEvents
}

// emit delivers a diff to subscribers and updates the retained map like the
// real monitor (terminal deletes, non-terminal upserts)
func (self *testing_gridWindowMonitor) emit(events map[connect.Id]*connect.ProviderEvent) {
	callbacks := []connect.MonitorEventFunction{}
	var windowExpandEvent connect.WindowExpandEvent
	func() {
		self.mu.Lock()
		defer self.mu.Unlock()
		for clientId, providerEvent := range events {
			if providerEvent.State.IsTerminal() {
				delete(self.providerEvents, clientId)
			} else {
				self.providerEvents[clientId] = providerEvent
			}
		}
		windowExpandEvent = self.windowExpandEvent
		for _, callback := range self.callbacks {
			callbacks = append(callbacks, callback)
		}
	}()
	for _, callback := range callbacks {
		callback(&windowExpandEvent, events, false)
	}
}

// setRetained force-sets the retained map WITHOUT delivering events, simulating
// events lost between the monitor and the grid (an rpc gap, a dropped callback)
func (self *testing_gridWindowMonitor) setRetained(events map[connect.Id]*connect.ProviderEvent) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.providerEvents = events
}
