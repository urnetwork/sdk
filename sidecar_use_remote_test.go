//go:build !ios_extension && !js && !ios && !android

package sdk

// The desktop's half of the idle lock (sidecar_use.go): an app that is open looks at the daemon without using its
// keychain, an idle lock leaves its page as it is, and what the person sends next waits for the client.

import (
	"context"
	"sync"
	"testing"
)

// A daemon that answers status with what a test sets, and events with what it raises.
type testIdleDaemon struct {
	networkId *Id
	sidecarId *Id
	events    chan *sidecarControlEvent
	// each status call that somebody asked for
	asked chan struct{}

	stateLock sync.Mutex
	state     string
	// the calls of the events loop that weren't quiet
	loudCount int
}

func (self *testIdleDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	switch method {
	case sidecarControlMethodStatus:
		if !isSidecarQuiet(ctx) {
			self.asked <- struct{}{}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		*result.(*sidecarControlStatus) = sidecarControlStatus{Networks: []sidecarControlNetworkStatus{
			{NetworkId: self.networkId, SidecarId: self.sidecarId, State: self.state, Generation: 1},
		}}
	case sidecarControlMethodEvents:
		if !isSidecarQuiet(ctx) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.loudCount++
		}
		reply := result.(*sidecarControlEventsReply)
		reply.Cursor = "cursor"
		if params.(*sidecarControlEventsParams).After == "" {
			return nil
		}
		select {
		case event := <-self.events:
			reply.Events = append(reply.Events, event)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (self *testIdleDaemon) close() {}

func (self *testIdleDaemon) raise(state string, idleLocked bool) {
	self.events <- &sidecarControlEvent{
		Kind: sidecarControlEventKindState, NetworkId: self.networkId, OriginSidecarId: self.sidecarId, Generation: 1,
		State: state, IdleLocked: idleLocked,
	}
}

func TestAnIdleLockLeavesADesktopPageAsItIs(t *testing.T) {
	daemon := &testIdleDaemon{
		networkId: NewId(), sidecarId: NewId(), events: make(chan *sidecarControlEvent), asked: make(chan struct{}, 1),
		state: sidecarRemoteStateOnline,
	}
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	states := make(chan string, 16)
	backend := newSidecarRemoteBackend(ctx, func(ctx context.Context) (sidecarControlChannel, error) {
		return daemon, nil
	}, defaultSidecarRemoteSettings(), func(generation int64, state string, reason string, fresh bool) {
		states <- state
	}, func(event *sidecarControlEvent, fresh bool) {
		states <- event.State
	})
	defer backend.close()
	go backend.followEvents()
	next := func(want string) {
		t.Helper()
		select {
		case state := <-states:
			if state != want {
				t.Fatalf("the app saw %q, want %q", state, want)
			}
		case <-ctx.Done():
			t.Fatalf("the app never saw %q", want)
		}
	}
	next(sidecarRemoteStateOnline)

	daemon.raise(sidecarRemoteStateLocked, true)
	if err := backend.awaitIdle(ctx, func(idle sidecarRemoteIdle) bool { return idle == sidecarRemoteIdleLocked }); err != nil {
		t.Fatal(err)
	}
	if state, _ := backend.state(); state != sidecarRemoteStateOnline {
		t.Fatalf("the page went away: %s", state)
	}
	// what a page reads by itself waits, and what the person sends asks the daemon first
	waited := make(chan struct{})
	go func() {
		defer close(waited)
		backend.awaitUse(ctx)
	}()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		backend.use(ctx, true)
	}()
	select {
	case <-daemon.asked:
	case <-ctx.Done():
		t.Fatal("a send didn't open the keychain")
	}
	daemon.raise(sidecarRemoteStateOffline, false)
	next(sidecarRemoteStateOffline)
	<-waited
	select {
	case <-sent:
		t.Fatal("it was sent before the client was back")
	default:
	}
	daemon.raise(sidecarRemoteStateOnline, false)
	next(sidecarRemoteStateOnline)
	<-sent

	// ur lock is the person's, so the page says so
	daemon.raise(sidecarRemoteStateLocked, false)
	next(sidecarRemoteStateLocked)
	daemon.stateLock.Lock()
	defer daemon.stateLock.Unlock()
	if 0 < daemon.loudCount {
		t.Errorf("%d waits for events counted as use", daemon.loudCount)
	}
	select {
	case <-daemon.asked:
		t.Error("a look of the app's own counted as use")
	default:
	}
}

// An app that opens beside a daemon whose keychain the idle time closed.
func TestAnIdleLockedDaemonReadsAsOffline(t *testing.T) {
	networkId := NewId()
	backend := newSidecarRemoteBackend(t.Context(), nil, defaultSidecarRemoteSettings(), nil, nil)
	defer backend.close()
	reply := &sidecarControlStatus{Networks: []sidecarControlNetworkStatus{
		{NetworkId: networkId, SidecarId: NewId(), State: sidecarRemoteStateLocked, IdleLocked: true, Generation: 1},
	}}
	if status, hosted := backend.statusOf(reply, networkId); !hosted || status.state != sidecarRemoteStateOffline || !status.idleLocked {
		t.Errorf("%+v", status)
	}
	reply.Networks[0].IdleLocked = false
	if status, _ := backend.statusOf(reply, networkId); status.state != sidecarRemoteStateLocked {
		t.Errorf("the person's lock reads as %s", status.state)
	}
}
