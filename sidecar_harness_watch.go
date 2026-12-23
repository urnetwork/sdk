//go:build !ios_extension && !js

package sdk

// sidecar_harness_watch.go -- how a SidecarHarness hands its agents' events to who listens: an app's listener, as JSON
// (AddListener), and the sdk's own view controllers, as events (watchEvents). Each has a queue and a goroutine of its own,
// so one that is slow holds no loop and no other listener.
//
// No text is lost. A delta joins the text of its agent that waits already, so a listener that stands still finds the
// whole of it as a few events (sidecar.HarnessEventQueue). The queue is bounded, in events and in bytes. When what cannot
// be joined fills it, the queue is emptied and the listener is told so, in its place among the events: the listener then
// reads the run's session from the record from where it stopped, and the events go on. A listener of the app is told by an
// event of the sdk's own:
//
//	{"type":"view_gap","agent":"<id>","after":<seq>}  events of the agent after seq may be missing. With no agent, of any
//	                                                  agent
//	{"type":"view_gap","ended":true}                  the feed ended: nothing more comes until the listener is added again
//
// One thread of one run is shown by SidecarSessionThreadViewController, which reads its agent's own log and is not woken by
// the others. Both of these here are for what shows many agents: the list of runs, what waits on the person, a badge.

import (
	"maps"
	"slices"
	"sync"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Tells an app's listener that events are missing. No agent emits it.
const sidecarHarnessEventViewGap sidecar.HarnessEventType = "view_gap"

// One listener: its queue, its goroutine, and what it is told when events were lost. Safe for concurrent use.
type sidecarHarnessWatch struct {
	// the one agent watched, "" for every agent
	agentId string
	// message_update is wanted
	deltas bool
	// the app's own listener, which ends with a feed that overran. A watch of the sdk goes on with the next feed
	isListener bool
	// events were lost: of each agent named, those after its seq. An agent of "" stands for every agent
	behind func(agentAfters map[string]uint64)
	queue  *sidecar.HarnessEventQueue

	// held where an event and what was lost before it must keep their order
	stateLock sync.Mutex
	receive   func(event *sidecar.HarnessEvent)
	lost      map[string]uint64
	closed    bool
	wake      chan struct{}
}

func newSidecarHarnessWatch(settings *sidecar.HarnessSettings, watch *sidecarHarnessWatch) *sidecarHarnessWatch {
	watch.queue = sidecar.NewHarnessEventQueue(settings)
	watch.wake = make(chan struct{}, 1)
	go connect.HandleError(watch.run)
	return watch
}

// A watch that hands listener each event as its JSON.
func newSidecarHarnessListenerWatch(settings *sidecar.HarnessSettings, listener SidecarHarnessListener) *sidecarHarnessWatch {
	tell := func(event *sidecar.HarnessEvent) {
		if encoded, err := event.Json(); err == nil {
			listener.OnEvent(string(encoded))
		}
	}
	return newSidecarHarnessWatch(settings, &sidecarHarnessWatch{
		deltas:     true,
		isListener: true,
		receive:    tell,
		behind: func(agentAfters map[string]uint64) {
			for _, agentId := range slices.Sorted(maps.Keys(agentAfters)) {
				tell(sidecarHarnessGapEvent(agentId, agentAfters[agentId]))
			}
		},
	})
}

func sidecarHarnessGapEvent(agentId string, after uint64) *sidecar.HarnessEvent {
	event := sidecar.NewHarnessEvent(sidecarHarnessEventViewGap)
	event.Agent = agentId
	if agentId != "" {
		event.SetField("after", after)
	}
	return event
}

// Whether the watch wants event.
func (self *sidecarHarnessWatch) wants(event *sidecar.HarnessEvent) bool {
	return (self.agentId == "" || self.agentId == event.Agent) &&
		(self.deltas || event.Type != sidecar.HarnessEventMessageUpdate)
}

// Queues event without waiting.
func (self *sidecarHarnessWatch) offer(event *sidecar.HarnessEvent) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed || self.queue.Offer(event) {
			return
		}
		self.loseWithLock(self.queue.Clear())
		// an empty queue takes any one event
		self.queue.Offer(event)
	}()
	self.wakeUp()
}

// Tells the watch that events of agentId after its seq were lost, "" for every agent. What waits goes too, so that what
// was lost comes before what follows it.
func (self *sidecarHarnessWatch) lose(agentId string, after uint64) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		self.loseWithLock(self.queue.Clear())
		self.loseWithLock(map[string]uint64{agentId: after})
	}()
	self.wakeUp()
}

func (self *sidecarHarnessWatch) loseWithLock(agentAfters map[string]uint64) {
	if self.lost == nil {
		self.lost = map[string]uint64{}
	}
	for agentId, after := range agentAfters {
		if held, ok := self.lost[agentId]; !ok || after < held {
			self.lost[agentId] = after
		}
	}
}

func (self *sidecarHarnessWatch) wakeUp() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Calls receive and behind in order until closed. A panic is the called function's own.
func (self *sidecarHarnessWatch) run() {
	for {
		next, closed := self.next()
		switch {
		case closed:
			return
		case next != nil:
			connect.HandleError(next)
		default:
			<-self.wake
		}
	}
}

// The next call to make, nil where nothing waits.
func (self *sidecarHarnessWatch) next() (call func(), closed bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return nil, true
	}
	if lost := self.lost; lost != nil {
		self.lost = nil
		return func() { self.behind(lost) }, false
	}
	if event := self.queue.Take(); event != nil {
		receive := self.receive
		return func() { receive(event) }, false
	}
	return nil, false
}

// Ends the watch. No call starts after it, and one under way may still run.
func (self *sidecarHarnessWatch) close() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		self.lost = nil
		self.queue.Clear()
	}()
	self.wakeUp()
}

// Ends an app's listener whose feed overran, telling it so last. A call under way delays that, never this.
func (self *sidecarHarnessWatch) end() {
	ended := sidecarHarnessGapEvent("", 0)
	ended.SetField("ended", true)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		receive := self.receive
		self.queue.Clear()
		self.lost = nil
		self.receive = func(event *sidecar.HarnessEvent) {
			defer self.close()
			receive(event)
		}
		self.queue.Offer(ended)
	}()
	self.wakeUp()
}

// The events of agentId, "" for every agent, as they are emitted, for a view controller of the sdk. An agent that is not
// open yet is watched from its first event.
//
// receive is called for each event, in each agent's order, and shares it: it must not change it. Without deltas
// message_update is left out, and nothing else. behind is called where events were lost, in its place among the others,
// and the watch goes on by itself; what the events before it said may be out of date, so the caller reads its state
// again. Both run on the watch's own goroutine, never under a lock. In process nothing from before the call is delivered.
// A daemon first tells the events it still holds, so receive must bear to be told one again.
//
// While the watch is open the person counts as attached to the agents' runs, so that a run may ask them. After Close no
// call starts.
func (self *SidecarHarness) watchEvents(agentId string, deltas bool, receive func(event *sidecar.HarnessEvent), behind func()) Sub {
	return self.addWatch(newSidecarHarnessWatch(self.settings, &sidecarHarnessWatch{
		agentId: agentId,
		deltas:  deltas,
		receive: receive,
		behind:  func(map[string]uint64) { behind() },
	}))
}
