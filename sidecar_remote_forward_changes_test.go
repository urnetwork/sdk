//go:build !ios_extension && !js

package sdk

import (
	"context"
	"io"
	"testing"
	"time"
)

// One wait in the daemon as the fake answers it.
type testingForwardingChange struct {
	change uint64
	err    error
}

// The sessions of a fake daemon's waits: each call reports the change it names and takes the next answer.
type testingForwardingChangesChannel struct {
	afters  chan uint64
	answers chan testingForwardingChange
	closed  chan struct{}
}

func (self *testingForwardingChangesChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method != sidecarControlMethodForwardingChanges {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	}
	self.afters <- params.(*sidecarControlForwardingChangesParams).After
	select {
	case answer := <-self.answers:
		result.(*sidecarControlForwardingChangesReply).Change = answer.change
		return answer.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (self *testingForwardingChangesChannel) close() {
	self.closed <- struct{}{}
}

func TestDesktopFollowsTheDaemonsForwardingChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	settings := defaultSidecarRemoteSettings()
	settings.EventReconnectMinTimeout = time.Millisecond
	channel := &testingForwardingChangesChannel{afters: make(chan uint64), answers: make(chan testingForwardingChange), closed: make(chan struct{}, 8)}
	dials := 0
	backend := &sidecarRemoteBackend{ctx: ctx, cancel: cancel, settings: settings, dial: func(context.Context) (sidecarControlChannel, error) {
		dials += 1
		return channel, nil
	}}
	changes := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		backend.followForwardingChanges(ctx, func() { changes <- struct{}{} })
	}()
	after := func() uint64 {
		t.Helper()
		select {
		case named := <-channel.afters:
			return named
		case <-ctx.Done():
			t.Fatal("no wait went to the daemon")
		}
		return 0
	}
	for _, step := range []struct {
		name   string
		after  uint64
		answer testingForwardingChange
		// the changes told once the next wait is asked
		changes int
	}{
		{name: "the first answer of a session", after: 0, answer: testingForwardingChange{change: 3}, changes: 1},
		{name: "a wait at its bound", after: 3, answer: testingForwardingChange{change: 3}},
		{name: "a change", after: 3, answer: testingForwardingChange{change: 5}, changes: 1},
		{name: "a daemon that went away", after: 5, answer: testingForwardingChange{err: io.EOF}},
		{name: "a daemon that counts anew", after: 0, answer: testingForwardingChange{change: 1}, changes: 1},
	} {
		if named := after(); named != step.after {
			t.Fatalf("%s: the wait named change %d, want %d", step.name, named, step.after)
		}
		if len(changes) != 0 {
			t.Fatalf("%s: a change was told before its answer", step.name)
		}
		channel.answers <- step.answer
		for range step.changes {
			select {
			case <-changes:
			case <-ctx.Done():
				t.Fatalf("%s: no change was told", step.name)
			}
		}
	}
	// a daemon that no longer knows the method, as an older one installed again, ends the wait
	if named := after(); named != 1 || len(changes) != 0 {
		t.Fatalf("the last wait named change %d", named)
	}
	channel.answers <- testingForwardingChange{err: &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the wait did not end")
	}
	if dials != 2 || len(channel.closed) != 2 {
		t.Fatalf("%d sessions, %d closed, want 2 of each", dials, len(channel.closed))
	}
}
