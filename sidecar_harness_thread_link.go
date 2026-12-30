//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_harness_thread_link.go -- a thread's own link to a session on another
// device or in an enclave (DESIGN-COMPUTE.md, 7.10): it opens the session, asks for
// its events from the oldest that the other side keeps, and puts them into the log
// that the thread follows (sidecar.HarnessLinkLog).
//
// The link is the thread's alone. A view that another screen has of the same
// harness stays as it is, and this one's events go to no other listener. What the
// person tells the agent while the thread is open goes by this link.
//
//   - "enclave:<name>" attaches, with every control. "device:<id>" joins, which
//     takes a prompt and nothing else, but on ur.io, which attaches there too.
//     ur daemon asks the person for this computer's unlock before the first link to
//     a device, and the thread waits for them (sidecar_harness_device_link.go).
//   - A link that ends says so once, and is not opened again by itself: the thread
//     decides that (sidecar_session_thread_source_link.go).

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// between two reads of a link that brings events, or may soon: two frames
	sidecarThreadLinkInterval = 33 * time.Millisecond
	// how long it is read so often after the last event
	sidecarThreadLinkBusy = 2 * time.Second
	// how long a thread waits for a session's first event, and then for the rest of
	// those that were kept
	sidecarThreadLinkQuiet   = 700 * time.Millisecond
	sidecarThreadLinkCatchUp = 3 * time.Second
)

type sidecarHarnessThreadLink struct {
	caller  *sidecarHarnessCaller
	view    *sidecarManagedHarness
	agentId string
	log     *sidecar.HarnessLinkLog
	// see sidecarLinkThreadSource
	shown func(event *sidecar.HarnessEvent) *sidecar.HarnessEvent
	// the session has events before now, so some come
	expects bool
	// closed with the first event, and with the first read after it that had none
	arrived  chan struct{}
	caughtUp chan struct{}

	stateLock sync.Mutex
	err       error
	closed    bool
}

// Opens a link to the session runId that harness holds. log is the one of the
// link before, nil for none.
func (self *sidecarHarnessCaller) openThreadLink(
	ctx context.Context, harness string, runId string, log *sidecar.HarnessLinkLog, shown func(event *sidecar.HarnessEvent) *sidecar.HarnessEvent,
) (*sidecarHarnessThreadLink, error) {
	life, stop := context.WithCancel(self.ctx)
	view := &sidecarManagedHarness{
		name:    harness,
		session: runId,
		joined:  self.isJoin(harness),
		life:    life,
		stop:    stop,
		told:    make(chan struct{}, 1),
	}
	link := &sidecarHarnessThreadLink{caller: self, view: view, log: log, shown: shown, arrived: make(chan struct{}), caughtUp: make(chan struct{})}
	mode := "attach"
	if view.joined {
		mode, view.member = "join", self.member
	}
	reply, err := self.open(ctx, view, mode, map[string]string{"session": runId})
	if err != nil {
		stop()
		return nil, err
	}
	view.handle, view.agent = reply.View, reply.Agent
	link.agentId = reply.Agent
	agentId, idErr := sidecar.ParseId(reply.Agent)
	if idErr != nil || len(reply.Agents) != 1 || reply.Agents[0].Id != agentId || reply.Agents[0].Run.String() != runId {
		link.close()
		return nil, errSidecarHarnessAgent
	}
	if self.isHere(agentId) {
		// an agent of this device is never taken for one of another's
		link.close()
		return nil, errSidecarHarnessAgent
	}
	if link.log == nil {
		link.log = sidecar.NewHarnessLinkLog(agentId, reply.Agents[0].Status == sidecar.AgentStateWorking, nil)
	}
	if err := link.watch(ctx); err != nil {
		link.close()
		return nil, err
	}
	view.log = link.log
	func() {
		self.views.lock.Lock()
		defer self.views.lock.Unlock()
		self.views.threads[link.agentId] = append(self.views.threads[link.agentId], view)
	}()
	go link.follow()
	return link, nil
}

// Asks for the session's events: after the last one that the log has, else from
// the oldest that the other side keeps, which it may have let go of since. A
// session that is managed is followed from now on where neither is served, by a
// device of an earlier version, and once two links in a row have fallen behind
// what the other side keeps: a third from the oldest would do so too, and never
// reach the present. A joined one is not, since the reason is its own to tell, and
// the person opens it again.
func (self *sidecarHarnessThreadLink) watch(ctx context.Context) error {
	ask := func(from map[string]uint64) error {
		options := &sidecar.HarnessWatchOptions{Agents: []string{self.agentId}, From: from, Level: "all"}
		reply, err := self.caller.call(ctx, self.view, "watch", options)
		if err != nil {
			return err
		}
		if start, told := reply.Starts[self.agentId]; told {
			self.expects = 0 < start && from != nil && from[self.agentId] == 0
			self.log.Begin(start)
		} else if after, asked := from[self.agentId]; asked {
			// one that says nothing has all of what was asked
			self.log.Begin(after)
		}
		return nil
	}
	if seq := self.log.Seq(); seq != 0 && !self.log.Waits() {
		if ask(map[string]uint64{self.agentId: seq}) == nil {
			return nil
		}
	}
	if !self.view.joined && 0 < self.log.MissedCount() && ask(nil) == nil {
		return nil
	}
	err := ask(map[string]uint64{self.agentId: 0})
	if err == nil || self.view.joined {
		return err
	}
	return ask(nil)
}

// Reads the link's events into the log until it ends: often while the agent works,
// and as rarely as any managed view after that.
func (self *sidecarHarnessThreadLink) follow() {
	caller, view := self.caller, self.view
	busyUntil := caller.clock.Now().Add(sidecarThreadLinkBusy)
	interval := sidecarThreadLinkInterval
	hasArrived, isCaughtUp := false, false
	for {
		reply, err := caller.call(view.life, view, "events", nil)
		if err == nil && reply.Reconnecting {
			// its dialogs are gone with the connection, so a link after this one asks for them again
			err = errSidecarRemoteOffline
		}
		for i := 0; err == nil && i < len(reply.Events); i += 1 {
			err = self.take(reply.Events[i])
		}
		if err != nil {
			self.end(err)
			return
		}
		if 0 < len(reply.Events) {
			busyUntil = caller.clock.Now().Add(sidecarThreadLinkBusy)
			if !hasArrived {
				hasArrived = true
				close(self.arrived)
			}
			continue
		}
		if hasArrived && !isCaughtUp {
			isCaughtUp = true
			close(self.caughtUp)
		}
		if caller.clock.Now().Before(busyUntil) {
			interval = sidecarThreadLinkInterval
		} else {
			interval = min(2*interval, caller.idleInterval)
		}
		select {
		case <-view.life.Done():
			self.end(view.life.Err())
			return
		case <-caller.clock.After(interval):
		case <-view.told:
			busyUntil = caller.clock.Now().Add(sidecarThreadLinkBusy)
		}
	}
}

// Takes one event, which must be of the thread's agent.
func (self *sidecarHarnessThreadLink) take(raw json.RawMessage) error {
	event := &sidecar.HarnessEvent{}
	if json.Unmarshal(raw, event) != nil || event.Enclave != self.view.name || event.Seq == 0 || event.Agent != self.agentId {
		return errSidecarHarnessAgent
	}
	if request := event.UiRequest(); request != nil {
		state := self.caller.views
		state.lock.Lock()
		defer state.lock.Unlock()
		if _, isKnown := state.dialogs[request.Id]; isKnown || self.view.joined {
			return errSidecarHarnessAgent
		}
		state.dialogs[request.Id] = self.view
	}
	if event.Type == sidecar.HarnessEventRedaction {
		// this device's list redacts a value more: what came before may hold it
		self.log.Redact(self.shown)
		return nil
	}
	self.log.Add(event)
	return nil
}

// Waits until what the other side kept has come, so that a thread shows it at once
// and not a piece at a time: to the first read that brings nothing more. A session
// that brings nothing soon has nothing, or is slow to, and no wait helps.
func (self *sidecarHarnessThreadLink) catchUp(ctx context.Context) {
	quiet := sidecarThreadLinkQuiet
	if self.expects {
		quiet = sidecarThreadLinkCatchUp
	}
	for _, wait := range []struct {
		told   chan struct{}
		within time.Duration
	}{
		{told: self.arrived, within: quiet},
		{told: self.caughtUp, within: sidecarThreadLinkCatchUp},
	} {
		select {
		case <-wait.told:
		case <-self.caller.clock.After(wait.within):
			return
		case <-self.view.life.Done():
			return
		case <-ctx.Done():
			return
		}
	}
}

// Why the link ended, nil while it has not.
func (self *sidecarHarnessThreadLink) ended() error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.err
}

// Ends the link once: its session is let go of, and its dialogs can't be answered.
func (self *sidecarHarnessThreadLink) end(err error) {
	isFirst := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return false
		}
		self.closed, self.err = true, err
		return true
	}()
	if !isFirst {
		return
	}
	state := self.caller.views
	func() {
		state.lock.Lock()
		defer state.lock.Unlock()
		if threads, ok := state.threads[self.agentId]; ok {
			state.threads[self.agentId] = slices.DeleteFunc(slices.Clone(threads), func(view *sidecarManagedHarness) bool { return view == self.view })
		}
		for id, view := range state.dialogs {
			if view == self.view {
				state.dialogs[id] = nil
			}
		}
	}()
	self.view.stop()
	if self.view.handle != "" {
		self.caller.call(self.caller.ctx, self.view, "unmanage", nil)
	}
}

func (self *sidecarHarnessThreadLink) close() {
	self.end(context.Canceled)
}
