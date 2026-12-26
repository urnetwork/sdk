package sdk

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Fails every dial with err, sending each attempt's time first.
type testingScriptedDeviceRpcDialer struct {
	attemptTimes chan time.Time
	err          error
}

func (self *testingScriptedDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case self.attemptTimes <- time.Now():
		return nil, nil, self.err
	}
}

func testingNewScriptedDeviceRpcDialer(err error) *testingScriptedDeviceRpcDialer {
	return &testingScriptedDeviceRpcDialer{
		attemptTimes: make(chan time.Time, 16),
		err:          err,
	}
}

// A remote running its reconnect loop on dialer, with nothing behind it.
func testingNewScriptedDeviceRemote(
	settings *deviceRpcSettings,
	dialer deviceRpcDialer,
) (*DeviceRemote, <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	deviceRemote := &DeviceRemote{
		ctx:              ctx,
		cancel:           cancel,
		log:              settings.logger(),
		settings:         settings,
		reconnectMonitor: connect.NewMonitor(),
		syncMonitor:      connect.NewMonitor(),
		dialer:           dialer,
		dialerChanged:    make(chan struct{}),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		deviceRemote.run()
	}()
	return deviceRemote, done
}

func testingDeviceRpcBackoffSettings() *deviceRpcSettings {
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	settings.RpcReconnectTimeout = 500 * time.Millisecond
	settings.RpcReconnectFailureMaxTimeout = 4 * time.Second
	settings.RpcRefusedReconnectTimeout = time.Minute
	settings.RpcRefusedReconnectMaxTimeout = 4 * time.Minute
	return settings
}

// The proxy's refusal of a gone proxy's signed id, as a framed upgrade reports
// it (server proxy/proxy_gone.go).
func testingDeviceRpcRefusal() error {
	return &connect.HTTPUpgradeError{StatusCode: http.StatusUnauthorized, Reason: "rejected", Terminal: true}
}

// Receives the next attempt's time and checks it came want after previous.
func testingRequireDeviceRpcAttemptAfter(
	t *testing.T,
	attemptTimes <-chan time.Time,
	previous time.Time,
	want time.Duration,
) time.Time {
	t.Helper()
	next := <-attemptTimes
	if got := next.Sub(previous); got != want {
		t.Fatalf("next attempt %s after the last, want %s", got, want)
	}
	return next
}

// A dial the host refused for good is waited out, doubling up to the cap, and
// a state change does not end the wait. The remote retried it at the fixed
// half-second pace, and at once on every state change: on 2026-12-08 the
// remotes of removed hosted proxies retried /device-rpc about 2.7 times a
// second each.
func TestDeviceRemoteWaitsOutRefusedDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dialer := testingNewScriptedDeviceRpcDialer(testingDeviceRpcRefusal())
		deviceRemote, done := testingNewScriptedDeviceRemote(testingDeviceRpcBackoffSettings(), dialer)
		defer func() {
			deviceRemote.cancel()
			<-done
		}()

		previous := <-dialer.attemptTimes
		// a state change while refused
		deviceRemote.Sync()
		for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 4 * time.Minute} {
			previous = testingRequireDeviceRpcAttemptAfter(t, dialer.attemptTimes, previous, want)
		}
	})
}

// A dial refused while the network's plan has no hosted proxies waits the same
// time each time, so the remote is back within one wait of an upgrade, and a
// state change does not end the wait. The remote retried it as a failure, and at
// once on every state change.
func TestDeviceRemoteWaitsOutPlanRefusedDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dialer := testingNewScriptedDeviceRpcDialer(
			errors.Join(&connect.HTTPUpgradeError{StatusCode: http.StatusForbidden, Reason: "rejected", Terminal: true}),
		)
		deviceRemote, done := testingNewScriptedDeviceRemote(testingDeviceRpcBackoffSettings(), dialer)
		defer func() {
			deviceRemote.cancel()
			<-done
		}()

		previous := <-dialer.attemptTimes
		// a state change while refused
		deviceRemote.Sync()
		for range 5 {
			previous = testingRequireDeviceRpcAttemptAfter(t, dialer.attemptTimes, previous, time.Minute)
		}
	})
}

// A new dialer ends a refusal's wait at once, and its own refusal waits from
// the start again.
func TestDeviceRemoteNewDialerEndsRefusedWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dialer := testingNewScriptedDeviceRpcDialer(testingDeviceRpcRefusal())
		deviceRemote, done := testingNewScriptedDeviceRemote(testingDeviceRpcBackoffSettings(), dialer)
		defer func() {
			deviceRemote.cancel()
			<-done
		}()

		previous := <-dialer.attemptTimes
		previous = testingRequireDeviceRpcAttemptAfter(t, dialer.attemptTimes, previous, time.Minute)

		// as SetRpcServer replaces the transport
		replacement := testingNewScriptedDeviceRpcDialer(testingDeviceRpcRefusal())
		func() {
			deviceRemote.stateLock.Lock()
			defer deviceRemote.stateLock.Unlock()
			deviceRemote.dialer = replacement
			close(deviceRemote.dialerChanged)
			deviceRemote.dialerChanged = make(chan struct{})
		}()
		previous = testingRequireDeviceRpcAttemptAfter(t, replacement.attemptTimes, previous, 0)
		testingRequireDeviceRpcAttemptAfter(t, replacement.attemptTimes, previous, time.Minute)
	})
}

// Dials that fail in a row back off, doubling up to the cap. A browser cannot
// read a refused handshake's status, so this is what bounds its retries of a
// gone proxy. The remote retried every failure at the fixed half-second pace.
func TestDeviceRemoteBacksOffDialFailuresInARow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dialer := testingNewScriptedDeviceRpcDialer(errors.New("device rpc websocket error"))
		deviceRemote, done := testingNewScriptedDeviceRemote(testingDeviceRpcBackoffSettings(), dialer)
		defer func() {
			deviceRemote.cancel()
			<-done
		}()

		previous := <-dialer.attemptTimes
		for _, want := range []time.Duration{
			500 * time.Millisecond,
			time.Second,
			2 * time.Second,
			4 * time.Second,
			4 * time.Second,
		} {
			previous = testingRequireDeviceRpcAttemptAfter(t, dialer.attemptTimes, previous, want)
		}
	})
}

// A state change still ends a failure backoff's wait at once, so an explicit
// retry is not held back.
func TestDeviceRemoteSyncEndsFailureBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dialer := testingNewScriptedDeviceRpcDialer(errors.New("device rpc websocket error"))
		deviceRemote, done := testingNewScriptedDeviceRemote(testingDeviceRpcBackoffSettings(), dialer)
		defer func() {
			deviceRemote.cancel()
			<-done
		}()

		previous := <-dialer.attemptTimes
		for _, want := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second} {
			previous = testingRequireDeviceRpcAttemptAfter(t, dialer.attemptTimes, previous, want)
		}
		deviceRemote.Sync()
		testingRequireDeviceRpcAttemptAfter(t, dialer.attemptTimes, previous, 0)
	})
}

// Only a 401 or 410 upgrade refusal is a refusal for good, and only a 403 one
// for the network's plan, also when it is joined with the WebSocket fallback's
// error.
func TestDeviceRpcDialRefusedClassifiesRefusals(t *testing.T) {
	badHandshake := errors.New("websocket: bad handshake")
	cases := []struct {
		err         error
		refused     bool
		planRefused bool
	}{
		{err: testingDeviceRpcRefusal(), refused: true},
		{err: errors.Join(&connect.HTTPUpgradeError{StatusCode: http.StatusGone, Reason: "rejected"}, badHandshake), refused: true},
		{err: &connect.HTTPUpgradeError{StatusCode: http.StatusForbidden, Reason: "rejected", Terminal: true}, planRefused: true},
		{err: errors.Join(&connect.HTTPUpgradeError{StatusCode: http.StatusForbidden, Reason: "rejected"}, badHandshake), planRefused: true},
		{err: &connect.HTTPUpgradeError{StatusCode: http.StatusServiceUnavailable, Reason: "rejected"}, refused: false},
		{err: &connect.HTTPUpgradeError{StatusCode: http.StatusTooManyRequests, Reason: "rejected", RetryAfter: time.Second, Terminal: true}, refused: false},
		{err: badHandshake, refused: false},
		{err: context.DeadlineExceeded, refused: false},
		{err: nil, refused: false},
	}
	for _, c := range cases {
		if refused := deviceRpcDialRefused(c.err); refused != c.refused {
			t.Errorf("deviceRpcDialRefused(%v) = %t, want %t", c.err, refused, c.refused)
		}
		if planRefused := deviceRpcDialPlanRefused(c.err); planRefused != c.planRefused {
			t.Errorf("deviceRpcDialPlanRefused(%v) = %t, want %t", c.err, planRefused, c.planRefused)
		}
		if result := deviceRpcAttemptErrorResult(c.err); (result == "refused") != (c.refused || c.planRefused) {
			t.Errorf("the attempt result of %v is %q", c.err, result)
		}
	}
}

// The backoff's waits: a sync or a reset starts again from the pace, and a
// non-positive refusal wait treats a refusal as a failure.
func TestDeviceRemoteReconnectBackoffWaits(t *testing.T) {
	settings := testingDeviceRpcBackoffSettings()
	backoff := newDeviceRemoteReconnectBackoff(settings)
	requireWait := func(want time.Duration, wantStateWakes bool) {
		t.Helper()
		wait, stateWakes := backoff.wait()
		if wait != want || stateWakes != wantStateWakes {
			t.Fatalf("wait %s (state wakes %t), want %s (%t)", wait, stateWakes, want, wantStateWakes)
		}
	}

	requireWait(500*time.Millisecond, true)
	backoff.failed()
	backoff.failed()
	backoff.failed()
	requireWait(2*time.Second, true)
	backoff.synced()
	requireWait(500*time.Millisecond, true)
	backoff.refused()
	requireWait(time.Minute, false)
	backoff.refused()
	requireWait(2*time.Minute, false)
	// a refusal for the plan does not double, whatever came before it
	backoff.planRefused()
	requireWait(time.Minute, false)
	backoff.planRefused()
	requireWait(time.Minute, false)
	// a failure after refusals starts the failure backoff
	backoff.failed()
	requireWait(500*time.Millisecond, true)
	backoff.refused()
	backoff.reset()
	requireWait(500*time.Millisecond, true)

	settings.RpcRefusedReconnectTimeout = 0
	backoff.refused()
	backoff.refused()
	requireWait(time.Second, true)

	// no cap above the pace keeps the fixed pace
	settings.RpcReconnectFailureMaxTimeout = 0
	backoff.failed()
	requireWait(500*time.Millisecond, true)
}
