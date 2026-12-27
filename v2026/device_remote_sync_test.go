package sdk

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The sessions of a remote under test. Each dial is counted, and the first
// message of each forward stream, the remote's first sync request of the
// session, runs duringSync with the count before it goes out: the remote has
// taken its pending state, and the session is not published.
type testingSyncDialer struct {
	*WebsocketDeviceRpcDialer
	duringSync func(dialCount int)

	stateLock sync.Mutex
	dialCount int
	failCount int
	forward   *deviceRpcMuxConn
}

// The device's stream itself, so the remote reads when it was last heard.
type testingSyncConn struct {
	*deviceRpcMuxConn
	once       sync.Once
	duringSync func()
}

func (self *testingSyncConn) Write(b []byte) (int, error) {
	self.once.Do(self.duringSync)
	return self.deviceRpcMuxConn.Write(b)
}

func (self *testingSyncDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	forward, reverse, err := self.WebsocketDeviceRpcDialer.Dial(ctx)
	if dialCount, _ := self.last(); dialCount == 0 {
		// the device's listener starts on its own goroutine, and the first dial
		// waits for it rather than for the remote's next attempt
		for err != nil && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
			forward, reverse, err = self.WebsocketDeviceRpcDialer.Dial(ctx)
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err != nil {
		self.failCount += 1
		return nil, nil, err
	}
	self.dialCount += 1
	self.forward = forward.(*deviceRpcMuxConn)
	dialCount := self.dialCount
	return &testingSyncConn{
		deviceRpcMuxConn: self.forward,
		duringSync: func() {
			if self.duringSync != nil {
				self.duringSync(dialCount)
			}
		},
	}, reverse, nil
}

func (self *testingSyncDialer) last() (int, *deviceRpcMuxConn) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.dialCount, self.forward
}

func (self *testingSyncDialer) failed() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.failCount
}

// Carries the remote's connections to the device. stall makes the ones it
// carries dead without a sign: nothing passes either way and neither end is
// closed. The ones made after it pass.
type testingSyncRelay struct {
	listener net.Listener

	stateLock sync.Mutex
	stalled   chan struct{}
	conns     []net.Conn
}

func newTestingSyncRelay(t *testing.T, deviceHostPort string) *testingSyncRelay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	relay := &testingSyncRelay{
		listener: listener,
		stalled:  make(chan struct{}),
	}
	t.Cleanup(relay.close)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			deviceConn, err := net.Dial("tcp", deviceHostPort)
			if err != nil {
				conn.Close()
				continue
			}
			relay.stateLock.Lock()
			relay.conns = append(relay.conns, conn, deviceConn)
			stalled := relay.stalled
			relay.stateLock.Unlock()
			carry := func(to net.Conn, from net.Conn) {
				buffer := make([]byte, 32*1024)
				for {
					n, err := from.Read(buffer)
					select {
					case <-stalled:
						return
					default:
					}
					if 0 < n {
						if _, err := to.Write(buffer[:n]); err != nil {
							break
						}
					}
					if err != nil {
						break
					}
				}
				to.Close()
				from.Close()
			}
			go carry(conn, deviceConn)
			go carry(deviceConn, conn)
		}
	}()
	return relay
}

func (self *testingSyncRelay) hostPort() string {
	return self.listener.Addr().String()
}

func (self *testingSyncRelay) stall() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	close(self.stalled)
	self.stalled = make(chan struct{})
}

func (self *testingSyncRelay) close() {
	self.listener.Close()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, conn := range self.conns {
		conn.Close()
	}
}

// Counts the ends of the remote's sessions.
type testingSyncRemoteListener struct {
	endCount atomic.Int64
}

func (self *testingSyncRemoteListener) RemoteChanged(remoteConnected bool) {
	if !remoteConnected {
		self.endCount.Add(1)
	}
}

type testingSyncRemote struct {
	device   *DeviceLocal
	remote   *DeviceRemote
	relay    *testingSyncRelay
	dialer   *testingSyncDialer
	listener *testingSyncRemoteListener
	// the device's rpc server
	keyMaterial    *DeviceRpcKeyMaterial
	deviceHostPort string
	// whether each wake of a live session replaced it
	judged chan bool
	// each judgement of a session SyncHeardTimeout after an ask
	heardJudged chan bool
}

// A remote synced to a device process over the production transport. duringSync
// runs while each sync is in flight, with the count of the sessions dialed so
// far; configure, if not nil, changes the remote's settings first.
func newTestingSyncRemote(
	t *testing.T,
	configure func(settings *deviceRpcSettings),
	duringSync func(remote *DeviceRemote, dialCount int),
) *testingSyncRemote {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	settings := testDeviceLocalSettingsRpc()
	settings.EnableRpc = false
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, settings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	hostPort := testing_freeHostPort()
	if err := device.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort); err != nil {
		t.Fatal(err)
	}

	pair := &testingSyncRemote{
		device:         device,
		relay:          newTestingSyncRelay(t, hostPort),
		listener:       &testingSyncRemoteListener{},
		keyMaterial:    keyMaterial,
		deviceHostPort: hostPort,
		judged:         make(chan bool, 64),
		heardJudged:    make(chan bool, 64),
	}
	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	rpcSettings.testingAfterResyncJudged = func(replaced bool) {
		pair.judged <- replaced
	}
	rpcSettings.testingAfterHeardJudged = func(replaced bool) {
		pair.heardJudged <- replaced
	}
	if configure != nil {
		configure(rpcSettings)
	}
	// the run loop dials as soon as the remote is made, which duringSync needs
	created := make(chan struct{})
	pair.dialer = &testingSyncDialer{
		WebsocketDeviceRpcDialer: NewWebsocketDeviceRpcDialer(
			requireRemoteAddress(pair.relay.hostPort()), keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), rpcSettings,
		),
		duringSync: func(dialCount int) {
			<-created
			if duringSync != nil {
				duringSync(pair.remote, dialCount)
			}
		},
	}
	remote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, pair.dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	pair.remote = remote
	remote.AddRemoteChangeListener(pair.listener)
	close(created)
	if !remote.waitForSync(15 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	return pair
}

// Asks for a sync and waits for the run loop's judgement of it.
func (self *testingSyncRemote) sync(t *testing.T) bool {
	t.Helper()
	self.remote.Sync()
	return self.waitJudged(t)
}

func (self *testingSyncRemote) waitJudged(t *testing.T) bool {
	t.Helper()
	select {
	case replaced := <-self.judged:
		return replaced
	case <-time.After(15 * time.Second):
		t.Fatal("the run loop never judged a wake of the session")
		return false
	}
}

// Whether the session was replaced as silent once its time to be heard after
// an ask passed.
func (self *testingSyncRemote) waitHeardJudged(t *testing.T) bool {
	t.Helper()
	select {
	case replaced := <-self.heardJudged:
		return replaced
	case <-time.After(15 * time.Second):
		t.Fatal("the run loop never judged whether the session was heard after an ask")
		return false
	}
}

// The first session is the one in use: none was dialed after it and it never
// ended.
func (self *testingSyncRemote) requireFirstSession(t *testing.T) {
	t.Helper()
	if dialCount, _ := self.dialer.last(); dialCount != 1 {
		t.Fatalf("%d sessions dialed, want 1", dialCount)
	}
	if endCount := self.listener.endCount.Load(); endCount != 0 {
		t.Fatalf("the session ended %d times", endCount)
	}
	if !self.remote.GetRemoteConnected() {
		t.Fatal("the remote is not connected")
	}
}

// Waits until the remote is connected over its second session.
func (self *testingSyncRemote) requireSecondSession(t *testing.T) {
	t.Helper()
	if !testing_waitFor(15*time.Second, func() bool {
		dialCount, _ := self.dialer.last()
		return 2 <= dialCount && self.remote.GetRemoteConnected()
	}) {
		t.Fatal("the session was not replaced")
	}
}

// An app asks for a sync every second or two while it waits for a tunnel to
// connect. With a live session each ask changes nothing: the session, its tls
// and every listener on it stay.
func TestDeviceRemoteSyncKeepsALiveSession(t *testing.T) {
	pair := newTestingSyncRemote(t, nil, nil)
	for range 20 {
		if pair.sync(t) {
			t.Fatal("a sync replaced a live session")
		}
	}
	pair.requireFirstSession(t)
	// and the session still carries a write
	pair.remote.SetCanRefer(true)
	testingDeviceRemoteWritesDelivered(t, pair.remote)
	if !pair.device.GetCanRefer() {
		t.Fatal("the session did not carry a write")
	}
	pair.requireFirstSession(t)
}

// An ask while the sync of the new session is in flight is answered by that
// session, which is not dropped for a second one as it comes up.
func TestDeviceRemoteSyncDuringASyncKeepsTheNewSession(t *testing.T) {
	pair := newTestingSyncRemote(t, nil, func(remote *DeviceRemote, dialCount int) {
		for range 5 {
			remote.Sync()
		}
	})
	if pair.waitJudged(t) {
		t.Fatal("a sync asked for while one was in flight replaced the new session")
	}
	pair.requireFirstSession(t)
}

// The apple app asks for a sync as it adopts a running tunnel with no live
// session (VPNManager.adoptRunningTunnel). The remote waits out its next attempt
// then, here for an hour, and the ask ends the wait.
func TestDeviceRemoteSyncDialsAtOnceWithoutASession(t *testing.T) {
	pair := newTestingSyncRemote(t, func(settings *deviceRpcSettings) {
		settings.RpcReconnectTimeout = time.Hour
		settings.RpcReconnectFailureMaxTimeout = time.Hour
	}, nil)
	// the session's own attempt started the first hour, and the device process
	// stops serving
	pair.device.CloseRpcServer()
	if !testing_waitFor(15*time.Second, func() bool { return 0 < pair.listener.endCount.Load() }) {
		t.Fatal("the session of a stopped server did not end")
	}
	pair.remote.Sync()
	if !testing_waitFor(15*time.Second, func() bool { return 0 < pair.dialer.failed() }) {
		t.Fatal("an ask with no session did not dial")
	}

	pair.serveAgain(t)
	// the failed attempt may still be ending, so the ask is made until it holds
	if !testing_waitFor(15*time.Second, func() bool {
		pair.remote.Sync()
		dialCount, _ := pair.dialer.last()
		return 2 <= dialCount && pair.remote.GetRemoteConnected()
	}) {
		t.Fatal("an ask with no session did not bring one")
	}
}

// Starts the device's rpc server with the material it had.
func (self *testingSyncRemote) serveAgain(t *testing.T) {
	t.Helper()
	if err := self.device.SetRpcServer(self.keyMaterial.GetServerPem(), self.keyMaterial.GetClientCertPem(), self.deviceHostPort); err != nil {
		t.Fatal(err)
	}
}

// The extension started its rpc server over, as a restarted tunnel does, and the
// app asks at once, while the old connection may still look live. Its close
// ends the session and the next one is dialed at once, whether or not the ask
// came before it.
func TestDeviceRemoteSyncAfterTheDeviceServesAgain(t *testing.T) {
	pair := newTestingSyncRemote(t, nil, nil)
	pair.device.CloseRpcServer()
	pair.serveAgain(t)
	pair.remote.Sync()
	pair.requireSecondSession(t)
}

// The extension was handed another rpc session, with other keys, and the app
// hands its remote the same and asks at once.
func TestDeviceRemoteSyncAfterAnotherRpcSession(t *testing.T) {
	pair := newTestingSyncRemote(t, nil, nil)
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	if err := pair.device.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), pair.deviceHostPort); err != nil {
		t.Fatal(err)
	}
	if err := pair.remote.SetRpcServer(keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), pair.deviceHostPort); err != nil {
		t.Fatal(err)
	}
	pair.remote.Sync()
	if !testing_waitFor(15*time.Second, func() bool {
		return 0 < pair.listener.endCount.Load() && pair.remote.GetRemoteConnected()
	}) {
		t.Fatal("the other rpc session did not come up")
	}
	pair.remote.SetCanRefer(true)
	if !testing_waitFor(15*time.Second, pair.device.GetCanRefer) {
		t.Fatal("the other rpc session does not carry a write")
	}
}

// The app comes back to the front with a session from before, whose connection
// died unseen while it was suspended: nothing arrives on it, and nothing closed
// it. After minutes the keepalives missed say so, and the session is replaced
// at the ask.
func TestDeviceRemoteSyncReplacesASessionSilentForMinutes(t *testing.T) {
	pair := newTestingSyncRemote(t, nil, nil)
	_, forward := pair.dialer.last()
	silent := time.Now().Add(-3 * time.Minute)
	for {
		pair.relay.stall()
		forward.mux.heardUnixNano.Store(silent.UnixNano())
		if pair.sync(t) {
			break
		}
		// a message already on its way was heard in between
	}
	pair.requireSecondSession(t)
}

// After a suspension of five seconds the same dead connection was heard too
// recently to tell. The device process is not heard after the ask, and the
// session is replaced then.
func TestDeviceRemoteSyncReplacesASessionDeadForSeconds(t *testing.T) {
	pair := newTestingSyncRemote(t, func(settings *deviceRpcSettings) {
		// what a keepalive takes to come, short here since none can
		settings.SyncHeardTimeout = 200 * time.Millisecond
	}, nil)
	_, forward := pair.dialer.last()
	pair.relay.stall()
	forward.mux.heardUnixNano.Store(time.Now().Add(-5 * time.Second).UnixNano())
	for round := 0; ; round += 1 {
		if 5 <= round {
			t.Fatal("a dead session was heard after each ask")
		}
		if pair.sync(t) {
			t.Fatal("a session heard five seconds ago was replaced before its device process could be heard")
		}
		if pair.waitHeardJudged(t) {
			break
		}
		// a message on its way before the stall was heard after the ask; the
		// next ask has none
	}
	pair.requireSecondSession(t)
}

// A live device process is heard after an ask, if only by its keepalive, so the
// session stays past the time it has for that.
func TestDeviceRemoteSyncKeepsASessionHeardAfterTheAsk(t *testing.T) {
	pair := newTestingSyncRemote(t, func(settings *deviceRpcSettings) {
		// a read's answer, well within it
		settings.SyncHeardTimeout = time.Second
	}, nil)
	_, forward := pair.dialer.last()
	for range 3 {
		if pair.sync(t) {
			t.Fatal("a sync replaced a live session")
		}
		// the device process answers a read, and its time passes
		askTime := time.Now()
		for !askTime.Before(forward.heardTime()) {
			pair.remote.GetRouteLocal()
			time.Sleep(time.Millisecond)
		}
		if pair.waitHeardJudged(t) {
			t.Fatal("a session heard after the ask was replaced as silent")
		}
	}
	pair.requireFirstSession(t)
}

// A connection that closed ends its session with no ask.
func TestDeviceRemoteReplacesAClosedSession(t *testing.T) {
	pair := newTestingSyncRemote(t, nil, nil)
	_, forward := pair.dialer.last()
	forward.mux.close()
	pair.requireSecondSession(t)
}

// Counts the reports a listener added while a sync was in flight hears, and
// keeps the last value.
type testingInFlightListener struct {
	canReferCount   atomic.Int64
	canRefer        atomic.Bool
	routeLocalCount atomic.Int64
	routeLocal      atomic.Bool
}

func (self *testingInFlightListener) CanReferChanged(canRefer bool) {
	self.canRefer.Store(canRefer)
	self.canReferCount.Add(1)
}

func (self *testingInFlightListener) RouteLocalChanged(routeLocal bool) {
	self.routeLocal.Store(routeLocal)
	self.routeLocalCount.Add(1)
}

// What an app does at once as it starts: it registers its listeners and writes
// its settings, 20 and 5 of them here, and closes one listener again.
func testingStartApp(remote *DeviceRemote, listener *testingInFlightListener) {
	counter := &testingToldCounter{}
	for range 5 {
		remote.AddProviderIdentityChangeListener(counter)
		remote.AddNetworkPeersChangeListener(counter)
		remote.AddConnectedProviderLocationChangeListener(counter)
	}
	for range 3 {
		remote.AddRouteLocalChangeListener(listener)
	}
	remote.AddCanReferChangeListener(listener)
	remote.AddCanReferChangeListener(listener).Close()
	remote.SetAllowForeground(true)
	remote.SetCanShowRatingDialog(false)
	remote.SetProvideControlMode(ProvideControlModeNetwork)
	remote.SetProvidePaused(true)
	remote.SetOffline(true)
}

// An app registers its listeners and writes its settings while its first sync
// is in flight. The session of that sync has them as it comes up: one dial for
// the start, not one more for each batch that missed a sync. Each listener hears
// the device's value, which it could not read as it registered.
func TestDeviceRemoteStartDialsOnce(t *testing.T) {
	listener := &testingInFlightListener{}
	pair := newTestingSyncRemote(t, nil, func(remote *DeviceRemote, dialCount int) {
		if dialCount <= 3 {
			testingStartApp(remote, listener)
		}
	})
	// the wake the changes left is judged: the session has them
	if pair.sync(t) {
		t.Fatal("the changes made during the first sync replaced its session")
	}
	pair.requireFirstSession(t)

	if !pair.device.GetAllowForeground() || pair.device.GetCanShowRatingDialog() ||
		pair.device.GetProvideControlMode() != ProvideControlModeNetwork ||
		!pair.device.GetProvidePaused() || !pair.device.GetOffline() {
		t.Fatal("the device does not have the writes")
	}
	// the device reports its values to the listeners, and its changes after
	if !testing_waitFor(15*time.Second, func() bool {
		return listener.canRefer.Load() == pair.device.GetCanRefer() && 0 < listener.canReferCount.Load() &&
			listener.routeLocal.Load() == pair.device.GetRouteLocal() && 0 < listener.routeLocalCount.Load()
	}) {
		t.Fatal("a listener added during the first sync never heard the device's value")
	}
	pair.device.SetCanRefer(!pair.device.GetCanRefer())
	pair.device.SetRouteLocal(!pair.device.GetRouteLocal())
	if !testing_waitFor(15*time.Second, func() bool {
		return listener.canRefer.Load() == pair.device.GetCanRefer() &&
			listener.routeLocal.Load() == pair.device.GetRouteLocal()
	}) {
		t.Fatal("a listener added during the first sync never heard the device's change")
	}
	pair.requireFirstSession(t)
}

// A change that no follow-up took is never lost: the session that came up
// without it is replaced by one that carries it.
func TestDeviceRemoteReplacesASessionWithoutAChange(t *testing.T) {
	listener := &testingInFlightListener{}
	pair := newTestingSyncRemote(t, func(settings *deviceRpcSettings) {
		settings.SyncFollowUpMaxCount = 0
	}, func(remote *DeviceRemote, dialCount int) {
		if dialCount == 1 {
			testingStartApp(remote, listener)
		}
	})
	if !pair.waitJudged(t) {
		t.Fatal("the changes made during the first sync were left out")
	}
	pair.requireSecondSession(t)
	if !testing_waitFor(15*time.Second, func() bool {
		return pair.device.GetAllowForeground() && 0 < listener.canReferCount.Load()
	}) {
		t.Fatal("the second session does not carry the changes")
	}
}
