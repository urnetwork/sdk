//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The time of a Sidecar whose connection reads meet: hold's read stops inside the device's own locks.
type testSettleClock struct {
	sidecar.RealClock

	stateLock sync.Mutex
	current   *testSettleHold
}

// One held read.
type testSettleHold struct {
	stopped sync.Once
	// closed once the read has the device's locks
	held chan struct{}
	// closed to let the read end
	release chan struct{}
	// tells that another read found the locks taken and waits to be made again
	moved chan struct{}
	// closed to let that one go on
	again chan struct{}
}

func (self *testSettleClock) Now() time.Time {
	// the scope's admission check reads the time before it takes the locks
	if testTeamStandsIn("holdTestSettleRead") && testTeamStandsIn("connectionStatusScope") && !testTeamStandsIn("admittedBy") {
		hold := self.hold()
		hold.stopped.Do(func() {
			close(hold.held)
			<-hold.release
		})
	}
	return self.RealClock.Now()
}

func (self *testSettleClock) After(timeout time.Duration) <-chan time.Time {
	if !testTeamStandsIn("SettledConnectionRead") || testTeamStandsIn("holdTestSettleRead") {
		return self.RealClock.After(timeout)
	}
	hold := self.hold()
	select {
	case hold.moved <- struct{}{}:
	default:
	}
	fired := make(chan time.Time, 1)
	go func() {
		<-hold.again
		fired <- <-self.RealClock.After(timeout)
	}()
	return fired
}

func (self *testSettleClock) hold() *testSettleHold {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.current
}

// Starts a read of core's connections that clock stops while it has the device's locks, and answers how it ends.
func holdTestSettleRead(ctx context.Context, clock *testSettleClock, core *sidecar.Sidecar) (*testSettleHold, <-chan error) {
	hold := &testSettleHold{held: make(chan struct{}), release: make(chan struct{}), moved: make(chan struct{}, 1), again: make(chan struct{})}
	func() {
		clock.stateLock.Lock()
		defer clock.stateLock.Unlock()
		clock.current = hold
	}()
	finished := make(chan error, 1)
	go func() {
		// a lock busy at this instant is not the read's own
		_, err := sidecar.SettledConnectionRead(ctx, core, core.ConnectionViews)
		finished <- err
	}()
	return hold, finished
}

// An app's read or act that meets another read of the same device is made again once that one has ended, and answers
// what stands then: a lock held for a moment says nothing about the person's connections.
func TestSidecarConnectionsReadAgainWhereAnotherReadHoldsTheDevice(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	clock := &testSettleClock{}
	owner := newTestTeamEnrolledOwnerWith(t, ctx, nil, func(settings *sidecar.SidecarSettings) {
		settings.Clock = clock
		settings.Oauth = sidecar.DefaultOauthSettings()
		settings.Oauth.ConnectionReadMovedTimeout = testTeamEnrolledTimeout
	})
	connections := owner.local.Connections()
	for _, test := range []struct {
		name string
		call func() error
		want error
	}{
		{name: "the list", call: func() error {
			data, err := connections.List()
			if err == nil && data != "[]" {
				return errors.New("the list was " + data)
			}
			return err
		}},
		{name: "a disconnect", call: func() error { return connections.Disconnect("Personal calendar") }, want: sidecar.ErrConnectionNotFound},
	} {
		hold, finished := holdTestSettleRead(ctx, clock, owner.local.Core())
		release, again := sync.OnceFunc(func() { close(hold.release) }), sync.OnceFunc(func() { close(hold.again) })
		// before the owner's own cleanup, which waits for both reads
		t.Cleanup(again)
		t.Cleanup(release)
		select {
		case <-hold.held:
		case err := <-finished:
			t.Fatalf("%s: the first read ended before it held the device: %v", test.name, err)
		}
		called := make(chan error, 1)
		go func() { called <- test.call() }()
		select {
		case <-hold.moved:
		case err := <-called:
			t.Fatalf("%s: answered %v while another read held the device", test.name, err)
		}
		release()
		if err := awaitTestSidecarCloseValue(t, finished); err != nil {
			t.Fatalf("%s: the first read ended with %v", test.name, err)
		}
		again()
		if err := awaitTestSidecarCloseValue(t, called); !errors.Is(err, test.want) {
			t.Fatalf("%s: answered %v once the device was free, want %v", test.name, err, test.want)
		}
	}
}
