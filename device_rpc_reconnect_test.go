// Device RPC reconnect tests guard retry pacing and explicit low-latency wakes.
package sdk

import (
	"context"
	"errors"
	"io"
	"net"
	"net/rpc"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testingFailingDeviceRpcDialer struct {
	attemptTimes chan time.Time
}

type testingBlockedDeviceRpcDialer struct {
	entered chan struct{}
	release chan struct{}
}

func (self *testingBlockedDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case self.entered <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	select {
	case <-self.release:
		return nil, nil, errors.New("released blocked dial")
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func (self *testingFailingDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case self.attemptTimes <- time.Now():
		return nil, nil, errors.New("expected dial failure")
	}
}

type testingFailingDeviceRpcListener struct {
	attemptTimes chan time.Time
	closeCount   atomic.Int64
}

type testingBlockedDeviceRpcListener struct {
	entered    chan struct{}
	acceptDone chan struct{}
	closeCount atomic.Int64
}

type testingBlockedRpcCall struct {
	entered chan struct{}
	release chan struct{}
}

func (self *testingBlockedRpcCall) Wait(_ RpcNoArg, _ RpcVoid) error {
	close(self.entered)
	<-self.release
	return nil
}

func (self *testingBlockedDeviceRpcListener) Accept(ctx context.Context) (net.Conn, net.Conn, error) {
	close(self.entered)
	<-ctx.Done()
	close(self.acceptDone)
	return nil, nil, ctx.Err()
}

func (self *testingBlockedDeviceRpcListener) Close() error {
	self.closeCount.Add(1)
	return nil
}

func (self *testingFailingDeviceRpcListener) Accept(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case self.attemptTimes <- time.Now():
		return nil, nil, errors.New("expected accept failure")
	}
}

func (self *testingFailingDeviceRpcListener) Close() error {
	self.closeCount.Add(1)
	return nil
}

// TestDeviceLocalRpcManagerCloseAndWaitJoinsAccept verifies that manager
// shutdown does not merely signal a listener whose accept loop is still live.
func TestDeviceLocalRpcManagerCloseAndWaitJoinsAccept(t *testing.T) {
	listener := &testingBlockedDeviceRpcListener{
		entered:    make(chan struct{}),
		acceptDone: make(chan struct{}),
	}
	manager := newDeviceLocalRpcManager(
		context.Background(),
		nil,
		defaultDeviceRpcSettings(),
		listener,
	)
	select {
	case <-listener.entered:
	case <-time.After(time.Second):
		t.Fatal("device rpc manager did not enter accept")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := manager.CloseAndWait(ctx); err != nil {
		t.Fatalf("close device rpc manager: %v", err)
	}
	select {
	case <-listener.acceptDone:
	default:
		t.Fatal("device rpc manager returned before accept exited")
	}
}

// TestDeviceRemoteRpcCloseAndWaitJoinsAdmittedCallback verifies that closing a
// reverse dispatcher waits for a callback it already took ownership of.
func TestDeviceRemoteRpcCloseAndWaitJoinsAdmittedCallback(t *testing.T) {
	deviceRemote := &DeviceRemote{
		settings: &deviceRpcSettings{CallbackBufferSize: 1},
	}
	deviceRemoteRpc := newDeviceRemoteRpc(context.Background(), deviceRemote)
	callbackEntered := make(chan struct{})
	callbackRelease := make(chan struct{})
	deviceRemoteRpc.dispatch(func() {
		close(callbackEntered)
		<-callbackRelease
	})
	select {
	case <-callbackEntered:
	case <-time.After(time.Second):
		t.Fatal("reverse rpc callback did not start")
	}

	closeResult := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		closeResult <- deviceRemoteRpc.CloseAndWait(ctx)
	}()
	select {
	case err := <-closeResult:
		t.Fatalf("close returned before admitted callback exited: %v", err)
	default:
	}
	close(callbackRelease)
	if err := <-closeResult; err != nil {
		t.Fatalf("close reverse rpc: %v", err)
	}
}

// TestRpcClientCallParentCancellationClosesTransport verifies that an owner
// cancellation interrupts an in-flight RPC immediately rather than retaining
// the call and its timeout watcher until the wall-clock deadline.
func TestRpcClientCallParentCancellationClosesTransport(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	receiver := &testingBlockedRpcCall{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	server := rpc.NewServer()
	if err := server.RegisterName("Blocked", receiver); err != nil {
		t.Fatal(err)
	}
	serverDone := make(chan struct{})
	go func() {
		server.ServeConn(serverConn)
		close(serverDone)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	service := &rpcClientWithTimeout{
		ctx:         ctx,
		log:         connect.NewNoopLogger(),
		timeout:     time.Hour,
		closeClient: clientConn.Close,
		client:      newDeviceRpcClient(clientConn),
	}
	callResult := make(chan error, 1)
	go func() {
		var reply RpcVoid
		callResult <- service.Call("Blocked.Wait", RpcNoArg(0), &reply)
	}()
	select {
	case <-receiver.entered:
	case <-time.After(time.Second):
		t.Fatal("rpc call did not reach the deterministic barrier")
	}
	cancel()
	select {
	case err := <-callResult:
		if err == nil {
			t.Fatal("canceled rpc call unexpectedly succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("parent cancellation did not interrupt the rpc call")
	}
	close(receiver.release)
	select {
	case <-serverDone:
	case <-time.After(time.Second):
		t.Fatal("rpc server retained the released request")
	}
}

type testingCountingDeviceRpcLogger struct {
	infoFormat   string
	infoCount    atomic.Int64
	warningCount atomic.Int64
	errorCount   atomic.Int64
}

func (self *testingCountingDeviceRpcLogger) Info(args ...any) {
	self.infoCount.Add(1)
}

func (self *testingCountingDeviceRpcLogger) Infof(format string, args ...any) {
	if self.infoFormat == "" || self.infoFormat == format {
		self.infoCount.Add(1)
	}
}

func (self *testingCountingDeviceRpcLogger) Warningf(format string, args ...any) {
	self.warningCount.Add(1)
}

func (self *testingCountingDeviceRpcLogger) Errorf(format string, args ...any) {
	self.errorCount.Add(1)
}

func (self *testingCountingDeviceRpcLogger) V(level int32) connect.Verbose {
	return testingDisabledDeviceRpcVerbose{}
}

type testingDisabledDeviceRpcVerbose struct {
}

func (self testingDisabledDeviceRpcVerbose) Enabled() bool {
	return false
}

func (self testingDisabledDeviceRpcVerbose) Info(args ...any) {
}

func (self testingDisabledDeviceRpcVerbose) Infof(format string, args ...any) {
}

func testingRunDeviceRemoteReconnect(
	reconnectTimeout time.Duration,
	dialer deviceRpcDialer,
) (*DeviceRemote, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	settings.RpcReconnectTimeout = reconnectTimeout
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
	return deviceRemote, func() {
		deviceRemote.cancel()
		<-done
	}
}

// A transport replacement must publish its fresh notification channel in the
// same generation as its dialer. Otherwise a connection made with the new
// dialer can consume the old closed edge and immediately tear itself down.
func TestDeviceRemoteDialerReplacementPublishesOneGeneration(t *testing.T) {
	settings := defaultDeviceRpcSettings()
	deviceRemote := &DeviceRemote{
		settings:      settings,
		log:           settings.logger(),
		dialer:        &testingFailingDeviceRpcDialer{attemptTimes: make(chan time.Time, 1)},
		dialerChanged: make(chan struct{}),
	}
	oldDialerChanged := deviceRemote.dialerChanged

	err := deviceRemote.SetRpcServer("", "", "127.0.0.1:12042")
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-oldDialerChanged:
	default:
		t.Fatal("replaced dialer generation was not notified")
	}
	dialer, dialerChanged := func() (deviceRpcDialer, <-chan struct{}) {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return deviceRemote.dialer, deviceRemote.dialerChanged
	}()
	if dialer == nil {
		t.Fatal("replacement dialer is nil")
	}
	select {
	case <-dialerChanged:
		t.Fatal("replacement dialer was paired with the stale closed edge")
	default:
	}
}

func testingReceiveDeviceRpcAttempt(
	t *testing.T,
	attemptTimes <-chan time.Time,
	timeout time.Duration,
) time.Time {
	t.Helper()
	select {
	case attemptTime := <-attemptTimes:
		return attemptTime
	case <-time.After(timeout):
		t.Fatal("timed out waiting for device rpc attempt")
		return time.Time{}
	}
}

// Browser WebSocket completion is delivered by the same JavaScript event loop
// that invokes synchronous getters. Holding stateLock across Dial makes the
// getter wait for an event that cannot run until the getter returns, freezing
// the page and hot-spinning the wasm runtime.
func TestDeviceRemoteGetterDoesNotWaitBehindBlockedDial(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	dialer := &testingBlockedDeviceRpcDialer{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		NewId(),
		settings,
		connect.NewId(),
		dialer,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	select {
	case <-dialer.entered:
	case <-time.After(time.Second):
		t.Fatal("device rpc dial did not reach the deterministic barrier")
	}
	getterResult := make(chan bool, 1)
	go func() {
		getterResult <- deviceRemote.GetRemoteConnected()
	}()
	select {
	case connected := <-getterResult:
		if connected {
			t.Fatal("blocked dial reported a connected remote")
		}
	case <-time.After(time.Second):
		t.Fatal("state getter waited behind external device rpc dial")
	}
	close(dialer.release)
}

// TestDeviceRemoteCloseAndWaitJoinsBlockedDial verifies that closing the
// top-level remote joins its reconnect worker while an admitted dial is live.
func TestDeviceRemoteCloseAndWaitJoinsBlockedDial(t *testing.T) {
	networkCtx, networkCancel := context.WithCancel(t.Context())
	defer networkCancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(t, networkCtx)
	if err != nil {
		t.Fatal(err)
	}
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	dialer := &testingBlockedDeviceRpcDialer{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		NewId(),
		settings,
		connect.NewId(),
		dialer,
	)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-dialer.entered:
	case <-time.After(time.Second):
		t.Fatal("device rpc dial did not reach the deterministic barrier")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := deviceRemote.CloseAndWait(ctx); err != nil {
		t.Fatalf("close device remote: %v", err)
	}
	select {
	case <-deviceRemote.runDone:
	default:
		t.Fatal("device remote returned before its reconnect worker exited")
	}
}

func TestDeviceRemoteSetRpcServerRejectsAfterClose(t *testing.T) {
	deviceRemote := &DeviceRemote{closed: true}
	if err := deviceRemote.SetRpcServer("", "", "127.0.0.1:12042"); err == nil {
		t.Fatal("closed device remote accepted a replacement rpc transport")
	}
}

func TestDeviceRemoteFailedSyncRestoreKeepsNewerPendingState(t *testing.T) {
	deviceRemote := &DeviceRemote{
		settings: defaultDeviceRpcSettings(),
		state: DeviceRemoteState{
			BlockerEnabled: deviceRemoteValue[bool]{Value: false, IsSet: true},
		},
	}

	request := deviceRemote.takeSyncRequest()
	deviceRemote.state.BlockerEnabled.Set(true)
	deviceRemote.restoreSyncState(request.State)
	if !deviceRemote.state.BlockerEnabled.IsSet || !deviceRemote.state.BlockerEnabled.Value {
		t.Fatal("failed sync restoration overwrote a newer pending blocker value")
	}
}

func TestDeviceRemoteFailedSyncRestoreKeepsNewestDestinationCommand(t *testing.T) {
	type destinationCommand struct {
		name  string
		apply func(*DeviceRemote, string)
		check func(*testing.T, *DeviceRemoteState, string)
	}
	commands := []destinationCommand{
		{
			name: "remove",
			apply: func(device *DeviceRemote, _ string) {
				device.RemoveDestination()
			},
			check: func(t *testing.T, state *DeviceRemoteState, _ string) {
				t.Helper()
				if !state.RemoveDestination.IsSet || !state.RemoveDestination.Value {
					t.Fatal("newer destination removal was not restored")
				}
			},
		},
		{
			name: "destination",
			apply: func(device *DeviceRemote, value string) {
				device.SetDestination(&ConnectLocation{Name: value}, nil)
			},
			check: func(t *testing.T, state *DeviceRemoteState, value string) {
				t.Helper()
				if !state.Destination.IsSet || state.Destination.Value == nil || state.Destination.Value.Location == nil {
					t.Fatal("newer explicit destination was not restored")
				}
				location := state.Destination.Value.Location.toConnectLocation()
				if location == nil || location.Name != value {
					t.Fatalf("restored explicit destination = %+v, want name %q", location, value)
				}
			},
		},
		{
			name: "location",
			apply: func(device *DeviceRemote, value string) {
				device.SetConnectLocation(&ConnectLocation{Name: value})
			},
			check: func(t *testing.T, state *DeviceRemoteState, value string) {
				t.Helper()
				if !state.Location.IsSet || state.Location.Value == nil {
					t.Fatal("newer connect location was not restored")
				}
				location := state.Location.Value.toConnectLocation()
				if location == nil || location.Name != value {
					t.Fatalf("restored connect location = %+v, want name %q", location, value)
				}
			},
		},
		{
			name: "nil-location",
			apply: func(device *DeviceRemote, _ string) {
				device.SetConnectLocation(nil)
			},
			check: func(t *testing.T, state *DeviceRemoteState, _ string) {
				t.Helper()
				if !state.Location.IsSet || state.Location.Value == nil {
					t.Fatal("newer nil connect location was not restored")
				}
				if location := state.Location.Value.toConnectLocation(); location != nil {
					t.Fatalf("restored nil connect location = %+v", location)
				}
			},
		},
	}

	for _, older := range commands {
		for _, newer := range commands {
			caseName := older.name + "/" + newer.name
			deviceRemote := &DeviceRemote{settings: defaultDeviceRpcSettings()}
			older.apply(deviceRemote, "older")
			deviceRemote.state.BlockerEnabled.Set(true)

			request := deviceRemote.takeSyncRequest()
			if got := testingDestinationCommandCount(&request.State); got != 1 {
				t.Fatalf("%s: in-flight destination command count = %d, want 1", caseName, got)
			}
			newer.apply(deviceRemote, "newer")
			if got := testingDestinationCommandCount(&deviceRemote.state); got != 1 {
				t.Fatalf("%s: newer pending destination command count = %d, want 1", caseName, got)
			}
			deviceRemote.state.CanRefer.Set(true)
			deviceRemote.restoreSyncState(request.State)

			state := &deviceRemote.state
			if got := testingDestinationCommandCount(state); got != 1 {
				t.Fatalf("%s: restored destination command count = %d, want 1", caseName, got)
			}
			newer.check(t, state, "newer")
			if !state.BlockerEnabled.IsSet || !state.BlockerEnabled.Value {
				t.Fatalf("%s: older unrelated field was not restored", caseName)
			}
			if !state.CanRefer.IsSet || !state.CanRefer.Value {
				t.Fatalf("%s: newer unrelated field was not preserved", caseName)
			}
		}
	}
}

func testingDestinationCommandCount(state *DeviceRemoteState) int {
	count := 0
	if state.RemoveDestination.IsSet {
		count++
	}
	if state.Destination.IsSet {
		count++
	}
	if state.Location.IsSet {
		count++
	}
	return count
}

// TestDeviceRemotePacesFailedDialAttempts verifies a missing local extension
// cannot cause randomly clustered reconnect work. The pace runs from an
// attempt's start and the dialer sees it later, so on a real clock a slow first
// attempt brings two dials closer together than the pace.
func TestDeviceRemotePacesFailedDialAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reconnectTimeout := 40 * time.Millisecond
		dialer := &testingFailingDeviceRpcDialer{attemptTimes: make(chan time.Time, 16)}
		_, stop := testingRunDeviceRemoteReconnect(reconnectTimeout, dialer)
		defer stop()

		previousTime := testingReceiveDeviceRpcAttempt(t, dialer.attemptTimes, time.Second)
		for range 3 {
			attemptTime := testingReceiveDeviceRpcAttempt(t, dialer.attemptTimes, time.Second)
			if elapsed := attemptTime.Sub(previousTime); elapsed < reconnectTimeout {
				t.Fatalf("failed dials were %s apart, want at least %s", elapsed, reconnectTimeout)
			}
			previousTime = attemptTime
		}
	})
}

// A blocked transport can fail as soon as it resumes, even after the original
// attempt's reconnect interval has elapsed.
func TestDeviceRemotePacesRetryAfterDelayedDialFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reconnectTimeout := 40 * time.Millisecond
		dialer := &testingBlockedDeviceRpcDialer{
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		_, stop := testingRunDeviceRemoteReconnect(reconnectTimeout, dialer)
		defer stop()

		<-dialer.entered
		time.Sleep(reconnectTimeout)
		releasedAt := time.Now()
		close(dialer.release)
		<-dialer.entered
		if elapsed := time.Since(releasedAt); elapsed < reconnectTimeout {
			t.Fatalf("retry started %s after release of the failed dial, want at least %s", elapsed, reconnectTimeout)
		}
	})
}

// TestDeviceRemoteSyncBypassesFailedDialPacing verifies an explicit lifecycle
// wake still attempts immediately instead of adding page-load latency.
func TestDeviceRemoteSyncBypassesFailedDialPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reconnectTimeout := 500 * time.Millisecond
		dialer := &testingFailingDeviceRpcDialer{attemptTimes: make(chan time.Time, 16)}
		deviceRemote, stop := testingRunDeviceRemoteReconnect(reconnectTimeout, dialer)
		defer stop()

		firstTime := testingReceiveDeviceRpcAttempt(t, dialer.attemptTimes, time.Second)
		deviceRemote.Sync()
		secondTime := testingReceiveDeviceRpcAttempt(t, dialer.attemptTimes, time.Second)
		if elapsed := secondTime.Sub(firstTime); elapsed >= reconnectTimeout {
			t.Fatalf("explicit sync waited %s for reconnect pace %s", elapsed, reconnectTimeout)
		}
	})
}

// TestDeviceLocalRpcManagerPacesRepeatedAcceptErrors verifies a persistent
// listener error cannot reuse an expired deadline and hot-spin. The bubble's
// clock is for the same reason as in TestDeviceRemotePacesFailedDialAttempts.
func TestDeviceLocalRpcManagerPacesRepeatedAcceptErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reconnectTimeout := 40 * time.Millisecond
		settings := defaultDeviceRpcSettings()
		settings.DisableLogging = true
		settings.RpcReconnectTimeout = reconnectTimeout
		listener := &testingFailingDeviceRpcListener{
			attemptTimes: make(chan time.Time, 16),
		}
		deviceLocal := &DeviceLocal{
			log: settings.logger(),
		}
		manager := newDeviceLocalRpcManager(
			context.Background(),
			deviceLocal,
			settings,
			listener,
		)
		defer testingCloseAndJoin(t, "manager", manager)

		previousTime := testingReceiveDeviceRpcAttempt(t, listener.attemptTimes, time.Second)
		for range 3 {
			attemptTime := testingReceiveDeviceRpcAttempt(t, listener.attemptTimes, time.Second)
			if elapsed := attemptTime.Sub(previousTime); elapsed < reconnectTimeout {
				t.Fatalf("accept errors were %s apart, want at least %s", elapsed, reconnectTimeout)
			}
			previousTime = attemptTime
		}
	})
}

// Changed error text within one listener outage must not restart its log streak.
func TestDeviceLocalRpcManagerLogsRepeatedAcceptErrorOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logger := &testingCountingDeviceRpcLogger{infoFormat: "[dlrcp]accept err = %s"}
		settings := defaultDeviceRpcSettings()
		listener := &testingScriptedDeviceRpcListener{
			entered: make(chan struct{}),
			results: make(chan testingDeviceRpcAcceptResult),
		}
		manager := newDeviceLocalRpcManager(t.Context(), &DeviceLocal{log: logger}, settings, listener)
		defer manager.CloseAndWait(context.Background())

		<-listener.entered
		for _, err := range []error{io.EOF, net.ErrClosed, io.EOF, net.ErrClosed} {
			listener.results <- testingDeviceRpcAcceptResult{err: err}
			// The next Accept proves the previous error and reconnect pace were
			// processed; virtual time advances only while both sides are blocked.
			<-listener.entered
		}
		if infoCount := logger.infoCount.Load(); infoCount != 1 {
			t.Fatalf("repeated accept failure logged %d times, want one", infoCount)
		}
	})
}

// Supplies one explicit transport outcome at each accept boundary.
type testingDeviceRpcAcceptResult struct {
	forward net.Conn
	reverse net.Conn
	err     error
}

// Exposes the next Accept as a barrier after the prior result was processed.
type testingScriptedDeviceRpcListener struct {
	entered chan struct{}
	results chan testingDeviceRpcAcceptResult
}

// Announces entry, then consumes one result or observes manager cancellation.
func (self *testingScriptedDeviceRpcListener) Accept(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case self.entered <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	select {
	case result := <-self.results:
		return result.forward, result.reverse, result.err
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// The manager owns cancellation; this fixture has no separate listener socket.
func (self *testingScriptedDeviceRpcListener) Close() error {
	return nil
}

// A successful accept ends the outage, and shutdown joins the accepted session.
func TestDeviceLocalRpcManagerLogsNewFailureAfterRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logger := &testingCountingDeviceRpcLogger{infoFormat: "[dlrcp]accept err = %s"}
		// A successful accept constructs a real RPC session, including its API
		// subscription. Error-only listener fixtures never reach that boundary.
		api := newApi(t.Context(), nil, "https://rpc.example")
		defer func() {
			if err := api.CloseAndWait(context.Background()); err != nil {
				t.Errorf("close fixture API: %v", err)
			}
		}()
		listener := &testingScriptedDeviceRpcListener{
			entered: make(chan struct{}),
			results: make(chan testingDeviceRpcAcceptResult),
		}
		manager := newDeviceLocalRpcManager(t.Context(), &DeviceLocal{log: logger, api: api}, defaultDeviceRpcSettings(), listener)
		defer manager.CloseAndWait(context.Background())
		waitForAccept := func() {
			t.Helper()
			select {
			case <-listener.entered:
			case <-manager.done:
				t.Fatal("RPC manager exited before the next accept")
			}
		}
		waitForAccept()
		listener.results <- testingDeviceRpcAcceptResult{err: io.EOF}
		waitForAccept()
		forward, forwardPeer := net.Pipe()
		reverse, reversePeer := net.Pipe()
		defer forwardPeer.Close()
		defer reversePeer.Close()
		listener.results <- testingDeviceRpcAcceptResult{forward: forward, reverse: reverse}
		waitForAccept()
		listener.results <- testingDeviceRpcAcceptResult{err: io.EOF}
		waitForAccept()
		if count := logger.infoCount.Load(); count != 2 {
			t.Fatalf("failures separated by recovery logged %d times, want two", count)
		}
		if err := manager.CloseAndWait(context.Background()); err != nil {
			t.Fatalf("close recovered manager: %v", err)
		}
		for _, peer := range []net.Conn{forwardPeer, reversePeer} {
			var packet [1]byte
			if n, err := peer.Read(packet[:]); n != 0 || err != io.EOF {
				t.Fatalf("accepted connection after manager join = %d, %v; want EOF", n, err)
			}
		}
	})
}

func TestDeviceRemoteDefaultLocationFallsBackToLastKnownValue(t *testing.T) {
	device := &DeviceRemote{}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
		Name:              "persisted",
	}
	device.lastKnownState.DefaultLocation.Set(newDeviceRemoteDefaultLocation(location))

	got := device.GetDefaultLocation()

	if !connectLocationValuesEqual(got, location) {
		t.Fatalf("default location fallback = %+v, want %+v", got, location)
	}
}

func TestDeviceRemoteEquivalentDefaultLocationIsNoOp(t *testing.T) {
	device := &DeviceRemote{}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
		Name:              "persisted",
	}
	device.lastKnownState.DefaultLocation.Set(newDeviceRemoteDefaultLocation(location))

	device.SetDefaultLocation(cloneConnectLocation(location))

	if device.state.DefaultLocation.IsSet {
		t.Fatalf("equivalent default location was queued for rpc")
	}
}

func TestDeviceRemoteChangedDefaultLocationIsQueued(t *testing.T) {
	device := &DeviceRemote{}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
		Name:              "persisted",
	}
	device.lastKnownState.DefaultLocation.Set(newDeviceRemoteDefaultLocation(location))
	changed := cloneConnectLocation(location)
	changed.Name = "updated"

	device.SetDefaultLocation(changed)

	if !device.state.DefaultLocation.IsSet {
		t.Fatalf("changed default location was not queued for rpc")
	}
}

func TestDeviceRemoteConnectLocationFallsBackToLastKnownDestination(t *testing.T) {
	device := &DeviceRemote{}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
		Name:              "destination",
	}
	device.lastKnownState.Destination.Set(&DeviceRemoteDestination{
		Location: newDeviceRemoteConnectLocation(location),
	})

	got := device.GetConnectLocation()

	if !connectLocationValuesEqual(got, location) {
		t.Fatalf("connect location fallback = %+v, want %+v", got, location)
	}
}

func TestDeviceRemotePendingDestinationRemovalOverridesLastKnownLocation(t *testing.T) {
	device := &DeviceRemote{}
	device.lastKnownState.Location.Set(newDeviceRemoteConnectLocation(&ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	}))
	device.state.RemoveDestination.Set(true)

	if got := device.GetConnectLocation(); got != nil {
		t.Fatalf("pending removal returned stale location: %+v", got)
	}
}

func TestDeviceRemoteEquivalentConnectLocationIsNoOp(t *testing.T) {
	device := &DeviceRemote{}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
		Name:              "persisted",
	}
	pending := newDeviceRemoteConnectLocation(location)
	device.state.Location.Set(pending)

	device.SetConnectLocation(cloneConnectLocation(location))

	if !device.state.Location.IsSet {
		t.Fatalf("equivalent pending connect location was lost")
	}
	if device.state.Location.Value != pending {
		t.Fatalf("equivalent pending connect location was re-queued")
	}
	if got := device.state.Location.Value.toConnectLocation(); !connectLocationValuesEqual(got, location) {
		t.Fatalf("equivalent pending connect location changed: %+v", got)
	}
}

func TestDeviceRemoteConnectLocationDoesNotSuppressCustomDestinationChange(t *testing.T) {
	// the queued command also tells the provide mode the remote derives from
	// it, which reads the remote's settings
	device := &DeviceRemote{settings: defaultDeviceRpcSettings()}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	}
	device.lastKnownState.Destination.Set(&DeviceRemoteDestination{
		Location: newDeviceRemoteConnectLocation(location),
		Specs: []*ProviderSpec{{
			ClientId: NewId(),
		}},
	})

	device.SetConnectLocation(cloneConnectLocation(location))

	if !device.state.Location.IsSet {
		t.Fatalf("connect-location command was suppressed by custom destination metadata")
	}
	if device.state.Destination.IsSet {
		t.Fatalf("custom destination remained pending after connect-location command")
	}
}

func TestDeviceRemoteEquivalentDestinationRemovalIsNoOp(t *testing.T) {
	device := &DeviceRemote{}
	device.lastKnownState.RemoveDestination.Set(true)

	device.RemoveDestination()

	if device.state.RemoveDestination.IsSet {
		t.Fatalf("equivalent destination removal was queued for rpc")
	}
}

func TestDeviceRemoteDestinationOwnsQueuedProviderSpecs(t *testing.T) {
	device := &DeviceRemote{settings: defaultDeviceRpcSettings()}
	clientId := NewId()
	spec := &ProviderSpec{ClientId: clientId}
	specs := NewProviderSpecList()
	specs.Add(spec)

	device.SetDestination(&ConnectLocation{}, specs)
	replacementId := NewId()
	spec.ClientId = replacementId

	if !device.state.Destination.IsSet {
		t.Fatalf("destination was not queued")
	}
	queued := device.state.Destination.Value
	if len(queued.Specs) != 1 || queued.Specs[0] == nil || queued.Specs[0].ClientId == nil {
		t.Fatalf("queued provider specs missing: %+v", queued.Specs)
	}
	if queued.Specs[0].ClientId.Cmp(clientId) != 0 {
		t.Fatalf("queued provider spec followed caller mutation")
	}
}

func TestDeviceRemoteEquivalentKnownDestinationIsNoOp(t *testing.T) {
	device := &DeviceRemote{}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	}
	clientId := NewId()
	known := &DeviceRemoteDestination{
		Location: newDeviceRemoteConnectLocation(location),
		Specs:    []*ProviderSpec{{ClientId: cloneId(clientId)}},
	}
	device.lastKnownState.Destination.Set(known)
	specs := NewProviderSpecList()
	specs.Add(&ProviderSpec{ClientId: cloneId(clientId)})

	device.SetDestination(cloneConnectLocation(location), specs)

	if device.state.Destination.IsSet {
		t.Fatalf("equivalent known destination was queued for rpc")
	}
}

func TestDeviceRemoteKnownDestinationDoesNotSuppressPendingLocationOverride(t *testing.T) {
	device := &DeviceRemote{settings: defaultDeviceRpcSettings()}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	}
	clientId := NewId()
	device.lastKnownState.Destination.Set(&DeviceRemoteDestination{
		Location: newDeviceRemoteConnectLocation(location),
		Specs:    []*ProviderSpec{{ClientId: cloneId(clientId)}},
	})
	device.state.Location.Set(newDeviceRemoteConnectLocation(&ConnectLocation{
		ConnectLocationId: &ConnectLocationId{ClientId: NewId()},
	}))
	specs := NewProviderSpecList()
	specs.Add(&ProviderSpec{ClientId: cloneId(clientId)})

	device.SetDestination(cloneConnectLocation(location), specs)

	if !device.state.Destination.IsSet {
		t.Fatalf("destination did not override pending connect location")
	}
	if device.state.Location.IsSet {
		t.Fatalf("pending connect location survived destination override")
	}
}

func TestDeviceRemoteKnownRemovalDoesNotSuppressPendingLocationOverride(t *testing.T) {
	device := &DeviceRemote{settings: defaultDeviceRpcSettings()}
	device.lastKnownState.RemoveDestination.Set(true)
	device.state.Location.Set(newDeviceRemoteConnectLocation(&ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	}))

	device.RemoveDestination()

	if !device.state.RemoveDestination.IsSet {
		t.Fatalf("removal did not override pending connect location")
	}
	if device.state.Location.IsSet {
		t.Fatalf("pending connect location survived removal override")
	}
}

func TestDeviceRemoteCustomDestinationWithoutLocationIsConnectEnabled(t *testing.T) {
	device := &DeviceRemote{settings: defaultDeviceRpcSettings()}
	specs := NewProviderSpecList()
	specs.Add(&ProviderSpec{ClientId: NewId()})

	device.SetDestination(nil, specs)

	if !device.GetConnectEnabled() {
		t.Fatalf("spec-only custom destination reported disconnected")
	}
	if got := device.GetConnectLocation(); got != nil {
		t.Fatalf("spec-only custom destination invented a display location: %+v", got)
	}
}

func TestDeviceRemotePendingDefaultLocationOverridesLastKnownNoOp(t *testing.T) {
	device := &DeviceRemote{}
	location := &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
	}
	device.lastKnownState.DefaultLocation.Set(newDeviceRemoteDefaultLocation(location))
	pending := newDeviceRemoteDefaultLocation(nil)
	device.state.DefaultLocation.Set(pending)

	device.SetDefaultLocation(cloneConnectLocation(location))

	if device.state.DefaultLocation.Value == pending {
		t.Fatalf("last-known no-op suppressed pending default-location override")
	}
	if got := device.state.DefaultLocation.Value.toConnectLocation(); !connectLocationValuesEqual(got, location) {
		t.Fatalf("default-location override was not queued: %+v", got)
	}
}
