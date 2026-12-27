package sdk

// client_limit_status_test.go -- the provide intent a device declares on its
// platform connection and the client limit status it reports
// (client_limit_status.go, device_local_client_limit.go).
//
// The device-level tests run a real device against an in-process platform
// that accepts WebSocket and h1+ upgrades, records the provide intent each
// connection declares, and on demand sends the platform's client limit close
// (connect/transport_client_limit.go) to every connection declaring an intent,
// as the platform does with a client over its limit. connect's own tests pin
// the hold's timing on a manual clock; these pin what the device declares and
// reports.

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"

	"github.com/urnetwork/connect"
)

// testingClientLimitPlatformConnection is one platform-side connection.
type testingClientLimitPlatformConnection struct {
	provideIntent string
	conn          connect.H1MessageConn
	// closed once the platform stops reading the connection: the device
	// closed it, or the platform did
	done chan struct{}
	// the latency probe the platform reader watches for (live)
	probe *atomic.Pointer[testingClientLimitProbe]
	// lets the platform reader start: at once, or, on a platform whose work a
	// test orders, when a probe asks (testingClientLimitPlatformOrder)
	startReader func()
}

// A platform latency probe: 16 bytes the client's transport sends straight
// back while it reads the connection (connect transport.go, the latency test
// echo), and the channel the platform reader closes when they come back.
type testingClientLimitProbe struct {
	message []byte
	echoed  chan struct{}
}

// live reports whether the client still reads the connection: it echoes a
// probe, where a socket the client let go of ends instead. That the platform
// has seen no end proves nothing, since the platform may not have read the
// socket since the client closed it.
func (self *testingClientLimitPlatformConnection) live(t *testing.T) bool {
	t.Helper()
	probe := &testingClientLimitProbe{message: make([]byte, 16), echoed: make(chan struct{})}
	if _, err := rand.Read(probe.message); err != nil {
		t.Fatal(err)
	}
	self.probe.Store(probe)
	self.startReader()
	// a socket the client closed may refuse the write; its reader then ends
	_ = self.conn.WriteMessage(websocket.BinaryMessage, probe.message)
	select {
	case <-probe.echoed:
		return true
	case <-self.done:
		return false
	case <-time.After(testingScaled(60 * time.Second)):
		t.Fatal("a platform connection neither echoed a probe nor ended")
		return false
	}
}

// closeForClientLimit sends the platform's client limit close: the close
// control, the WebSocket close code on WebSocket only, then the socket close,
// once the client has ended the connection, as it does when it reads the close
// control. A socket closed sooner fails the write a client is making, and the
// client lets go of the connection with the close control unread: an ordinary
// loss, with no hold.
func (self *testingClientLimitPlatformConnection) closeForClientLimit() {
	_ = self.conn.WriteMessage(
		websocket.BinaryMessage,
		[]byte{connect.TransportControlClose, 0, 0, 0, byte(connect.TransportCloseReasonClientLimitExceeded)},
	)
	if ws, ok := self.conn.(*websocket.Conn); ok {
		_ = ws.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(connect.ClientLimitCloseCode, connect.ClientLimitCloseText),
			time.Now().Add(time.Second),
		)
	}
	self.startReader()
	select {
	case <-self.done:
	case <-time.After(testingScaled(60 * time.Second)):
	}
	self.conn.Close()
}

// testingClientLimitPlatform is an in-process h1 platform on the v4 loopback.
//
// It closes for the client limit as the platform does, by connection and not
// by device: every open connection declaring the intent, and every one it
// accepts while it keeps closing (closeForClientLimit). The first connection
// it accepted is not always the one the device keeps. The device dials before
// it knows its provide mode, so a public mode that beats the first dial
// declares on the generation the public rebuild then replaces, and the
// platform may accept that connection first; an h1+ upgrade the device gave
// up on stays open here until the platform reads the device's close.
type testingClientLimitPlatform struct {
	url         string
	connections chan *testingClientLimitPlatformConnection
	// closed when the test ends, so a handler never waits on a full
	// connections queue that a failed test stopped reading
	closed chan struct{}

	stateLock sync.Mutex
	// the connections the platform reads and has not closed
	openConnections map[*testingClientLimitPlatformConnection]bool
	// while set, the platform closes the connections declaring
	// closingProvideIntent for the client limit
	closing              bool
	closingProvideIntent string
	order                *testingClientLimitPlatformOrder
}

// The work of a platform a test orders, as a loaded platform does it. The
// platform answers the first h1+ upgrade only once a WebSocket upgrade
// arrives: the client gave up waiting for the answer (its response timeout,
// connect http_upgrade.go) and connected over WebSocket instead. That
// abandoned socket is queued ahead of the WebSocket one, and its reader has
// not run yet, so the platform has seen no end of it.
type testingClientLimitPlatformOrder struct {
	firstFramed      atomic.Bool
	webSocketArrived chan struct{}
	webSocketOnce    sync.Once
	framedQueued     chan struct{}
	framedQueuedOnce sync.Once
	// set once the first h1+ upgrade was answered after a WebSocket one
	framedAnsweredLate atomic.Bool
}

// newTestingClientLimitPlatform serves the platform on the v4 loopback until
// the test ends.
func newTestingClientLimitPlatform(t *testing.T) *testingClientLimitPlatform {
	t.Helper()
	return newTestingClientLimitPlatformWithOrder(t, nil)
}

// A platform that answers the first h1+ upgrade after the client's WebSocket
// fallback (testingClientLimitPlatformOrder).
func newTestingClientLimitPlatformAnsweringH1PlusLate(t *testing.T) *testingClientLimitPlatform {
	t.Helper()
	return newTestingClientLimitPlatformWithOrder(t, &testingClientLimitPlatformOrder{
		webSocketArrived: make(chan struct{}),
		framedQueued:     make(chan struct{}),
	})
}

func newTestingClientLimitPlatformWithOrder(t *testing.T, order *testingClientLimitPlatformOrder) *testingClientLimitPlatform {
	t.Helper()
	platform := &testingClientLimitPlatform{
		connections:     make(chan *testingClientLimitPlatformConnection, 64),
		closed:          make(chan struct{}),
		openConnections: map[*testingClientLimitPlatformConnection]bool{},
		order:           order,
	}
	var handlers sync.WaitGroup
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		readerStart := make(chan struct{})
		var readerStartOnce sync.Once
		connection := &testingClientLimitPlatformConnection{
			provideIntent: r.Header.Get(connect.HeaderProvideIntent),
			done:          make(chan struct{}),
			probe:         &atomic.Pointer[testingClientLimitProbe]{},
			startReader: func() {
				readerStartOnce.Do(func() { close(readerStart) })
			},
		}
		framed := r.Header.Get("Upgrade") == connect.H1FramerProtocol
		late := false
		if order != nil {
			if framed && order.firstFramed.CompareAndSwap(false, true) {
				late = true
				// the queue's order holds whether or not this one is accepted
				defer order.framedQueuedOnce.Do(func() { close(order.framedQueued) })
				select {
				case <-order.webSocketArrived:
				case <-platform.closed:
					return
				}
			} else if !framed {
				order.webSocketOnce.Do(func() { close(order.webSocketArrived) })
				select {
				case <-order.framedQueued:
				case <-platform.closed:
					return
				}
			}
		}
		if framed {
			raw, err := connect.AcceptFramedUpgrade(w, r, connect.H1FramerProtocol, time.Second)
			if err != nil {
				return
			}
			framedConn, err := connect.NewFramedMessageConn(raw, connect.H1FramerProtocol, 65535, nil)
			if err != nil {
				raw.Close()
				return
			}
			connection.conn = framedConn
		} else {
			upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			connection.conn = ws
		}
		closeAtOnce := platform.listConnection(connection)
		defer func() {
			platform.unlistConnection(connection)
			connection.conn.Close()
			close(connection.done)
		}()
		if !late {
			connection.startReader()
		}
		select {
		case platform.connections <- connection:
		case <-platform.closed:
			return
		}
		if late {
			order.framedAnsweredLate.Store(true)
			order.framedQueuedOnce.Do(func() { close(order.framedQueued) })
		}
		if closeAtOnce {
			connection.closeForClientLimit()
			// the reader observes the end the close makes
			connection.startReader()
		}
		select {
		case <-readerStart:
		case <-platform.closed:
			return
		}
		for {
			_, message, err := connection.conn.ReadMessage()
			if err != nil {
				return
			}
			if probe := connection.probe.Load(); probe != nil && bytes.Equal(message, probe.message) &&
				connection.probe.CompareAndSwap(probe, nil) {
				close(probe.echoed)
			}
		}
	}))
	platform.url = "ws" + strings.TrimPrefix(server.URL, "http")
	t.Cleanup(func() {
		close(platform.closed)
		server.CloseClientConnections()
		server.Close()
		handlers.Wait()
	})
	return platform
}

// Lists a connection the platform has accepted. While the platform closes its
// provide intent the connection is not listed, and closeAtOnce asks its
// handler to close it.
func (self *testingClientLimitPlatform) listConnection(
	connection *testingClientLimitPlatformConnection,
) (closeAtOnce bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closing && self.closingProvideIntent == connection.provideIntent {
		return true
	}
	self.openConnections[connection] = true
	return false
}

// Drops a connection the platform stopped reading from the open list.
func (self *testingClientLimitPlatform) unlistConnection(connection *testingClientLimitPlatformConnection) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.openConnections, connection)
}

// Sends the client limit close to every open connection that declares
// provideIntent ("" for none), and to every one declaring it that the
// platform accepts until admit, so the close reaches the connection the
// device keeps whichever connections the platform accepted first.
func (self *testingClientLimitPlatform) closeForClientLimit(provideIntent string) {
	connections := func() []*testingClientLimitPlatformConnection {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closing = true
		self.closingProvideIntent = provideIntent
		connections := []*testingClientLimitPlatformConnection{}
		for connection := range self.openConnections {
			if connection.provideIntent == provideIntent {
				// unlisted, so each connection gets one close
				delete(self.openConnections, connection)
				connections = append(connections, connection)
			}
		}
		return connections
	}()
	for _, connection := range connections {
		connection.closeForClientLimit()
	}
}

// Ends closeForClientLimit: the platform keeps the connections it accepts from
// here on.
func (self *testingClientLimitPlatform) admit() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closing = false
}

// The next connection that declares provideIntent ("" for none) and that the
// client still reads (live). The queue keeps every socket the platform
// accepted, and one the client let go of, a dial it gave up on or a socket it
// replaced, can wait there with no end seen while the platform has not read
// it since: a client limit close of that one reaches no connection of the
// client.
func (self *testingClientLimitPlatform) nextConnectionDeclaring(
	t *testing.T,
	provideIntent string,
) *testingClientLimitPlatformConnection {
	t.Helper()
	deadline := time.After(testingScaled(60 * time.Second))
	for {
		select {
		case connection := <-self.connections:
			if connection.provideIntent != provideIntent || !connection.live(t) {
				continue
			}
			return connection
		case <-deadline:
			t.Fatalf("no platform connection declared provide intent %q", provideIntent)
			return nil
		}
	}
}

// The connection the device's provider keeps, declaring provideIntent: a mode
// change or a token refresh replaces the provider's transport while the one
// before it still reads its socket, so a connection picked before the provider
// settled can be the one that is let go.
func (self *testingClientLimitPlatform) nextSettledConnectionDeclaring(
	t *testing.T,
	device *DeviceLocal,
	provideIntent string,
) *testingClientLimitPlatformConnection {
	t.Helper()
	return self.nextConnectionDeclaringAfter(t, provideIntent, func() {
		waitProviderSettled(t, device)
	})
}

// The next connection declaring provideIntent that the client still reads once
// settle returned.
func (self *testingClientLimitPlatform) nextConnectionDeclaringAfter(
	t *testing.T,
	provideIntent string,
	settle func(),
) *testingClientLimitPlatformConnection {
	t.Helper()
	for {
		connection := self.nextConnectionDeclaring(t, provideIntent)
		settle()
		if connection.live(t) {
			return connection
		}
	}
}

// drain discards every connection accepted so far, so a later wait reads only
// connections made after this point.
func (self *testingClientLimitPlatform) drain() {
	for {
		select {
		case <-self.connections:
		default:
			return
		}
	}
}

// testingClientLimitListener records every status a listener receives.
type testingClientLimitListener struct {
	statuses chan *ClientLimitStatus
}

// newTestingClientLimitListener buffers enough statuses for any one test.
func newTestingClientLimitListener() *testingClientLimitListener {
	return &testingClientLimitListener{
		statuses: make(chan *ClientLimitStatus, 64),
	}
}

// ClientLimitStatusChanged records the status.
func (self *testingClientLimitListener) ClientLimitStatusChanged(status *ClientLimitStatus) {
	self.statuses <- status
}

// next waits for the next received status, or fails.
func (self *testingClientLimitListener) next(t *testing.T, message string) *ClientLimitStatus {
	t.Helper()
	select {
	case status := <-self.statuses:
		return status
	case <-time.After(testingScaled(60 * time.Second)):
		t.Fatal(message)
		return nil
	}
}

// A device whose provider dials the platform: a url-only space on the
// platform's ip literal, which derives no family urls, so the provider runs
// its single standby transport.
func newTestingClientLimitDevice(
	t *testing.T,
	platform *testingClientLimitPlatform,
	configure func(settings *DeviceLocalSettings),
) (*NetworkSpace, *DeviceLocal) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// the api and pump names resolve in the process; the platform is local
	strategySettings := testOfflineClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	strategySettings.EnableNormal = true
	strategySettings.EnableResilient = false
	networkSpace := NewNetworkSpaceWithUrls(ctx, "https://api.client-limit.example", platform.url, strategySettings)
	t.Cleanup(networkSpace.Close)
	if networkSpace.HasPlatformFamilyUrls() {
		t.Fatal("the ip literal space derived family urls")
	}

	settings := testExtenderStatusDeviceSettings()
	settings.AllowProvider = true
	settings.ProvideExtenderEnabled = false
	// the dns pump is never dialed while h1 holds, and must never leave the
	// machine if it is
	settings.DnsPumpHost = "pump.client-limit.example"
	if configure != nil {
		configure(settings)
	}
	device, err := newDeviceLocalWithOverrides(networkSpace, "", "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "device", device) })
	return networkSpace, device
}

// Waits until no migration is in flight and the provider's current transports
// are connected. Queued sockets still need their own retirement check.
func waitProviderSettled(t *testing.T, device *DeviceLocal) {
	t.Helper()
	provider := func() *deviceLocalProvider {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.provider
	}()
	if !waitProviderCondition(60*time.Second, func() bool {
		return !provider.migrating.Load() && provider.IsConnected()
	}) {
		t.Fatal("the provider never settled on a connected generation")
	}
}

// The app form of the hold: none without a hold, whatever the plan; exceeded
// with the retry time in unix milliseconds while one is in force, and the
// prompt of the plan: the upgrade when the server says UR Pro raises the
// network's limit, else a freed slot: a Pro network, whose plan is already the
// highest, an Embed allowance, which no plan lifts, and a jwt without the
// server's claim, which cannot tell.
func TestNewClientLimitStatusMapsTheHold(t *testing.T) {
	free := clientLimitPlan{upgrade: clientLimitUpgradeRaises}
	pro := clientLimitPlan{pro: true, upgrade: clientLimitUpgradeNone}
	embed := clientLimitPlan{upgrade: clientLimitUpgradeNone}
	unknown := clientLimitPlan{}
	connect.AssertEqual(t, newClientLimitStatus(connect.ClientLimitStatus{}, free), noneClientLimitStatus())
	connect.AssertEqual(t, newClientLimitStatus(connect.ClientLimitStatus{}, pro), noneClientLimitStatus())
	retryTime := time.Date(2026, 10, 6, 12, 15, 0, 0, time.UTC)
	held := connect.ClientLimitStatus{Exceeded: true, RetryTime: retryTime}
	connect.AssertEqual(
		t,
		newClientLimitStatus(held, free),
		&ClientLimitStatus{Status: ClientLimitStatusExceeded, RetryTime: retryTime.UnixMilli(), Prompt: ClientLimitPromptUpgrade},
	)
	for _, plan := range []clientLimitPlan{pro, embed, unknown, {pro: true}, {pro: true, upgrade: clientLimitUpgradeRaises}} {
		connect.AssertEqual(
			t,
			newClientLimitStatus(held, plan),
			&ClientLimitStatus{Status: ClientLimitStatusExceeded, RetryTime: retryTime.UnixMilli(), Prompt: ClientLimitPromptRemoveClient},
		)
	}
	connect.AssertEqual(t, noneClientLimitStatus().Status, ClientLimitStatusNone)
	connect.AssertEqual(t, noneClientLimitStatus().RetryTime, int64(0))
	connect.AssertEqual(t, noneClientLimitStatus().Prompt, ClientLimitPromptNone)
}

// A connection the client replaces while the provider settles is not the one
// a test closes: the next one is, though both were live when they were picked.
func TestClientLimitPlatformPicksTheConnectionKeptOnceSettled(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	// a client that echoes every message, as a transport echoes a probe
	dial := func() *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.DefaultDialer.Dial(platform.url, http.Header{
			connect.HeaderProvideIntent: []string{connect.ProvideIntentDeclared},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		go func() {
			for {
				messageType, message, err := conn.ReadMessage()
				if err != nil {
					return
				}
				if err := conn.WriteMessage(messageType, message); err != nil {
					return
				}
			}
		}()
		return conn
	}
	replaced := dial()
	var kept *websocket.Conn
	settleCount := 0
	connection := platform.nextConnectionDeclaringAfter(t, connect.ProvideIntentDeclared, func() {
		settleCount += 1
		if settleCount == 1 {
			kept = dial()
			replaced.Close()
		}
	})
	connect.AssertEqual(t, settleCount, 2)
	ws, ok := connection.conn.(*websocket.Conn)
	if !ok {
		t.Fatal("the platform did not accept a WebSocket")
	}
	connect.AssertEqual(t, ws.RemoteAddr().String(), kept.LocalAddr().String())
}

// The provider declares provide intent exactly while its mode includes public:
// every rebuilt generation, the generation it replaces, and a token refresh
// carry the declaration of the current mode, and every generation shares the
// provider's client limit hold.
func TestDeviceLocalProviderProvideIntentFollowsThePublicFlag(t *testing.T) {
	provider, _ := newTestProvideModeProvider(t, ProvideModeNetwork)
	provider.clientLimitBackoff = connect.NewClientLimitBackoff()
	current := newFakeMigratablePlatformTransport(provider.auth, true)
	provider.platformTransport = current

	type generation struct {
		auth     *connect.ClientAuth
		settings *connect.PlatformTransportSettings
	}
	generations := make(chan generation, 4)
	provider.newPlatformTransport = func(
		auth *connect.ClientAuth,
		targetMode connect.TransportMode,
		settings *connect.PlatformTransportSettings,
	) migratablePlatformTransport {
		generations <- generation{auth: auth, settings: settings}
		return newFakeMigratablePlatformTransport(auth, true)
	}
	nextGeneration := func(message string) generation {
		t.Helper()
		select {
		case built := <-generations:
			return built
		case <-time.After(testingScaled(15 * time.Second)):
			t.Fatal(message)
			return generation{}
		}
	}
	waitInstalled := func(previous migratablePlatformTransport) migratablePlatformTransport {
		t.Helper()
		var installed migratablePlatformTransport
		if !waitProviderCondition(15*time.Second, func() bool {
			provider.stateLock.Lock()
			defer provider.stateLock.Unlock()
			installed = provider.platformTransport
			return installed != previous && !provider.migrating.Load()
		}) {
			t.Fatal("the rebuilt generation was not installed")
		}
		return installed
	}
	currentAuth := func(transport migratablePlatformTransport) *connect.ClientAuth {
		fake := transport.(*fakeMigratablePlatformTransport)
		fake.mutex.Lock()
		defer fake.mutex.Unlock()
		return fake.auth
	}

	if provider.auth.ProvideIntent {
		t.Fatal("a network provider declared provide intent")
	}

	provider.setProvideMode(ProvideModePublic)
	public := nextGeneration("the flip to public did not rebuild the transports")
	if !public.auth.ProvideIntent {
		t.Fatal("the public generation does not declare provide intent")
	}
	if public.settings.ClientLimitBackoff != provider.clientLimitBackoff {
		t.Fatal("the public generation does not share the provider's client limit hold")
	}
	if !currentAuth(current).ProvideIntent {
		t.Fatal("the replaced generation did not take the declaration for its redials")
	}
	publicTransport := waitInstalled(current)

	// a token refresh keeps the declaration of the mode
	provider.SetByJwt("refreshed")
	if auth := currentAuth(publicTransport); auth.ByJwt != "refreshed" || !auth.ProvideIntent {
		t.Fatalf("auth after a token refresh = %+v, want the refreshed token declaring intent", auth)
	}

	// public to stream keeps the flag: nothing is rebuilt or redeclared
	provider.setProvideMode(ProvideModeStream)
	select {
	case <-generations:
		t.Fatal("a mode change that keeps the public flag rebuilt the transports")
	default:
	}

	provider.setProvideMode(ProvideModeNetwork)
	network := nextGeneration("the flip back did not rebuild the transports")
	if network.auth.ProvideIntent {
		t.Fatal("the network generation still declares provide intent")
	}
	if network.settings.ClientLimitBackoff != provider.clientLimitBackoff {
		t.Fatal("the network generation does not share the provider's client limit hold")
	}
	if currentAuth(publicTransport).ProvideIntent {
		t.Fatal("the replaced public generation kept declaring provide intent")
	}
	waitInstalled(publicTransport)
}

// The device declares provide intent by itself once it provides publicly. The
// platform's client limit close of its declared connection holds the device
// off and reports ClientLimitStatusExceeded with a retry time at least 15
// minutes out, to the getter, the listener and the transport status. Leaving
// public mode is a new declaration: the hold resets, the status returns to
// none, and the device reconnects declaring nothing.
func TestDeviceLocalClientLimitStatusFollowsTheProviderHold(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	connect.AssertEqual(t, device.GetClientLimitStatus(), noneClientLimitStatus())
	device.SetProvideMode(ProvideModePublic)
	platform.nextConnectionDeclaring(t, connect.ProvideIntentDeclared)
	waitProviderSettled(t, device)

	closeTime := time.Now()
	platform.closeForClientLimit(connect.ProvideIntentDeclared)
	status := listener.next(t, "the client limit close reached no listener")
	if status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}
	if earliest := closeTime.Add(connect.ClientLimitBackoffTimeout).UnixMilli(); status.RetryTime < earliest {
		t.Fatalf("retry time = %d, want at least %d (15 minutes after the close)", status.RetryTime, earliest)
	}
	connect.AssertEqual(t, device.GetClientLimitStatus(), status)
	if !waitProviderCondition(30*time.Second, func() bool {
		return device.GetProviderFamilyTransportStatus().StandbyState == connect.PlatformTransportStateClientLimit.String()
	}) {
		t.Fatalf("transport status = %+v, want the standby holding", device.GetProviderFamilyTransportStatus())
	}

	// held: the platform judges the next declaration afresh, and what it
	// accepted so far predates the reset
	platform.admit()
	platform.drain()
	device.SetProvideMode(ProvideModeNetwork)
	if status := listener.next(t, "the reset reached no listener"); status.Status != ClientLimitStatusNone || status.RetryTime != 0 {
		t.Fatalf("listener status after the reset = %+v, want none", status)
	}
	connect.AssertEqual(t, device.GetClientLimitStatus(), noneClientLimitStatus())
	platform.nextConnectionDeclaring(t, "")
}

// The first declared connection the platform accepted can be one the device
// has dropped: when the public mode beats the device's first dial, that dial
// declares on the generation the public rebuild replaces, and the platform
// may accept it first (tip-check at sidecar e733ce8a, where the test closed
// that connection and the device never heard the close). The client limit
// close of the connection the device keeps still holds it off. A migration of
// the public generation drops a declared connection the same way, on demand.
func TestDeviceLocalClientLimitCloseReachesTheConnectionTheDeviceKeeps(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	device.SetProvideMode(ProvideModePublic)
	first := platform.nextConnectionDeclaring(t, connect.ProvideIntentDeclared)
	waitProviderSettled(t, device)

	// replace the public generation make-before-break: the replacement
	// declares too, and the replaced generation's connection is dropped
	provider := func() *deviceLocalProvider {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.provider
	}()
	if !provider.requestPlatformTransportMigrationWith(deviceLocalProviderMigration{migrateTime: time.Now()}) {
		t.Fatal("the provider did not start the migration")
	}
	waitProviderSettled(t, device)
	// the state a close of the first declared connection fails in: that
	// connection predates the current generation, so the device dropped it
	select {
	case <-first.done:
	case <-time.After(testingScaled(60 * time.Second)):
		t.Fatal("the device kept the first declared connection after replacing its generation")
	}

	closeTime := time.Now()
	platform.closeForClientLimit(connect.ProvideIntentDeclared)
	status := listener.next(t, "the client limit close reached no listener")
	if status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}
	if earliest := closeTime.Add(connect.ClientLimitBackoffTimeout).UnixMilli(); status.RetryTime < earliest {
		t.Fatalf("retry time = %d, want at least %d (15 minutes after the close)", status.RetryTime, earliest)
	}
	connect.AssertEqual(t, device.GetClientLimitStatus(), status)
}

// The client limit close reaches a device that is writing when it comes: here it
// still has many latency probes to send back, one for each it reads, before it
// reads the close. In several rounds, since on a socket closed too soon the
// device's writes fail a moment later, and it may have read the close by then.
func TestClientLimitCloseReachesADeviceThatIsWriting(t *testing.T) {
	for round := range 8 {
		t.Run(fmt.Sprintf("round %d", round), testClientLimitCloseReachesADeviceThatIsWriting)
	}
}

func testClientLimitCloseReachesADeviceThatIsWriting(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	device.SetProvideMode(ProvideModePublic)
	declared := platform.nextSettledConnectionDeclaring(t, device, connect.ProvideIntentDeclared)
	probes := slices.Repeat([][]byte{make([]byte, 16)}, 4096)
	if framed, ok := declared.conn.(*connect.FramedMessageConn); ok {
		// a few socket writes, against one of the device for each probe
		if err := framed.WriteMessages(probes); err != nil {
			t.Fatal(err)
		}
	} else {
		for _, probe := range probes {
			if err := declared.conn.WriteMessage(websocket.BinaryMessage, probe); err != nil {
				t.Fatal(err)
			}
		}
	}
	declared.closeForClientLimit()
	if status := listener.next(t, "the client limit close reached no listener"); status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}
}

// A device dials before it knows its provide mode, so its first connection
// declares nothing, and on a network over its client limit the platform closes
// it. Providing publicly is a new declaration the platform has not judged: the
// hold lifts at once and the device connects declaring intent, instead of
// waiting out a hold that judged the undeclared connection.
func TestDeviceLocalDeclaringProvideIntentLiftsAnUndeclaredHold(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	platform.nextConnectionDeclaring(t, "")
	waitProviderSettled(t, device)
	platform.closeForClientLimit("")
	if status := listener.next(t, "the client limit close reached no listener"); status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}

	platform.admit()
	platform.drain()
	device.SetProvideMode(ProvideModePublic)
	if status := listener.next(t, "the new declaration did not lift the hold"); status.Status != ClientLimitStatusNone {
		t.Fatalf("listener status after the declaration = %+v, want none", status)
	}
	platform.nextConnectionDeclaring(t, connect.ProvideIntentDeclared)
	connect.AssertEqual(t, device.GetClientLimitStatus(), noneClientLimitStatus())
}

// The status crosses the device rpc: a remote's listener and getter report
// what the device process reports, and the getter keeps the last value while
// the device process is gone.
func TestDeviceRemoteClientLimitStatus(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// the api and pump names resolve in the process; the platform is local
	strategySettings := testOfflineClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	strategySettings.EnableNormal = true
	strategySettings.EnableResilient = false
	networkSpace := NewNetworkSpaceWithUrls(ctx, "https://api.client-limit.example", platform.url, strategySettings)
	defer networkSpace.Close()
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		func(settings *DeviceLocalSettings) {
			settings.AllowProvider = true
			settings.ProvideExtenderEnabled = false
			settings.DnsPumpHost = "pump.client-limit.example"
		},
	)
	listener := newTestingClientLimitListener()
	sub := deviceRemote.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()
	connect.AssertEqual(t, deviceRemote.GetClientLimitStatus(), noneClientLimitStatus())

	deviceLocal.SetProvideMode(ProvideModePublic)
	platform.nextConnectionDeclaring(t, connect.ProvideIntentDeclared)
	waitProviderSettled(t, deviceLocal)
	platform.closeForClientLimit(connect.ProvideIntentDeclared)

	// the sync pushes the current status when the listener attaches, so skip
	// any none until the hold arrives
	var status *ClientLimitStatus
	for status == nil || status.Status == ClientLimitStatusNone {
		status = listener.next(t, "the client limit close reached no remote listener")
	}
	connect.AssertEqual(t, status, deviceLocal.GetClientLimitStatus())
	connect.AssertEqual(t, deviceRemote.GetClientLimitStatus(), status)

	testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	testWaitRemoteDisconnected(t, deviceRemote)
	connect.AssertEqual(t, deviceRemote.GetClientLimitStatus(), status)
}

// The prompt follows the plan of the device's client. A plan change with no
// hold in force emits nothing; a hold prompts for the plan the client has, and
// a plan change during the hold, as a refreshed client jwt brings, emits the
// same hold again with the new prompt.
func TestDeviceLocalClientLimitPromptFollowsThePlan(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	// a Pro client with no hold: nothing to emit, so the first status the
	// listener receives is the hold below
	device.clientLimitPlanValue.Set(clientLimitPlan{pro: true, upgrade: clientLimitUpgradeNone})
	connect.AssertEqual(t, device.GetClientLimitStatus(), noneClientLimitStatus())

	platform.nextConnectionDeclaring(t, "")
	waitProviderSettled(t, device)
	platform.closeForClientLimit("")
	held := listener.next(t, "the client limit close reached no listener")
	if held.Status != ClientLimitStatusExceeded || held.Prompt != ClientLimitPromptRemoveClient {
		t.Fatalf("the Pro client's hold = %+v, want exceeded prompting to free a slot", held)
	}
	connect.AssertEqual(t, device.GetClientLimitStatus(), held)

	// the plan is free now: the same hold offers the upgrade
	device.clientLimitPlanValue.Set(clientLimitPlan{upgrade: clientLimitUpgradeRaises})
	free := listener.next(t, "the plan change reached no listener")
	connect.AssertEqual(t, free, &ClientLimitStatus{
		Status:    ClientLimitStatusExceeded,
		RetryTime: held.RetryTime,
		Prompt:    ClientLimitPromptUpgrade,
	})
	connect.AssertEqual(t, device.GetClientLimitStatus(), free)

	// a free network whose limit is an Embed allowance: no plan lifts it,
	// and the server's claim says so. Before, the free pro claim alone
	// offered the upgrade.
	device.clientLimitPlanValue.Set(clientLimitPlan{upgrade: clientLimitUpgradeNone})
	embed := listener.next(t, "the Embed claim reached no listener")
	connect.AssertEqual(t, embed.Prompt, ClientLimitPromptRemoveClient)

	// a jwt without the server's claim: the client cannot tell, so no upgrade
	device.clientLimitPlanValue.Set(clientLimitPlan{upgrade: clientLimitUpgradeRaises})
	connect.AssertEqual(t, listener.next(t, "the free claim reached no listener").Prompt, ClientLimitPromptUpgrade)
	device.clientLimitPlanValue.Set(clientLimitPlan{})
	connect.AssertEqual(t, listener.next(t, "the missing claim reached no listener").Prompt, ClientLimitPromptRemoveClient)
}

// The plan the prompt follows is the client jwt's pro claim; a jwt without
// one, or one that does not parse, is free.
func TestClientLimitProClaim(t *testing.T) {
	signed := func(claims gojwt.MapClaims) string {
		token, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims).SignedString([]byte("synthetic-client-limit-key"))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	connect.AssertEqual(t, clientLimitProClaim(signed(gojwt.MapClaims{"network_id": "synthetic", "pro": true})), true)
	connect.AssertEqual(t, clientLimitProClaim(signed(gojwt.MapClaims{"network_id": "synthetic", "pro": false})), false)
	connect.AssertEqual(t, clientLimitProClaim(signed(gojwt.MapClaims{"network_id": "synthetic"})), false)
	connect.AssertEqual(t, clientLimitProClaim(""), false)
	connect.AssertEqual(t, clientLimitProClaim("not.a.jwt"), false)

	// the server's client_limit_upgrade claim, unknown without one
	connect.AssertEqual(
		t,
		clientLimitPlanClaims(signed(gojwt.MapClaims{"network_id": "synthetic", "client_limit_upgrade": true})),
		clientLimitPlan{upgrade: clientLimitUpgradeRaises},
	)
	connect.AssertEqual(
		t,
		clientLimitPlanClaims(signed(gojwt.MapClaims{"network_id": "synthetic", "pro": true, "client_limit_upgrade": false})),
		clientLimitPlan{pro: true, upgrade: clientLimitUpgradeNone},
	)
	connect.AssertEqual(
		t,
		clientLimitPlanClaims(signed(gojwt.MapClaims{"network_id": "synthetic", "pro": false})),
		clientLimitPlan{},
	)
	connect.AssertEqual(t, clientLimitPlanClaims("not.a.jwt"), clientLimitPlan{})
}

// RetryClientLimit ends a hold at once and the device dials again, never with
// no hold in force, and at most once per ClientLimitRetryMinInterval. Before,
// a user who upgraded or freed a slot waited out the rest of the 15 to 20
// minute hold, with no way for the app to reconnect sooner.
func TestDeviceLocalRetryClientLimitEndsTheHoldOncePerInterval(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, func(settings *DeviceLocalSettings) {
		// longer than the test, so the second retry is inside it
		settings.ClientLimitRetryMinInterval = time.Hour
	})
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	if device.RetryClientLimit() {
		t.Fatal("a retry with no hold in force ended one")
	}

	platform.nextConnectionDeclaring(t, "")
	waitProviderSettled(t, device)
	platform.closeForClientLimit("")
	if status := listener.next(t, "the client limit close reached no listener"); status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}

	// held: what the platform accepted so far predates the retry
	platform.admit()
	platform.drain()
	if !device.RetryClientLimit() {
		t.Fatal("the retry did not end the hold")
	}
	if status := listener.next(t, "the retry reached no listener"); status.Status != ClientLimitStatusNone {
		t.Fatalf("listener status after the retry = %+v, want none", status)
	}
	// the device dials again at once, not at the hold's retry time
	platform.nextConnectionDeclaring(t, "")
	waitProviderSettled(t, device)

	// the platform refuses again: a new hold, and a retry inside the interval
	// ends nothing
	platform.closeForClientLimit("")
	if status := listener.next(t, "the second close reached no listener"); status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}
	if device.RetryClientLimit() {
		t.Fatal("a second retry inside the interval ended the hold")
	}
	connect.AssertEqual(t, device.GetClientLimitStatus().Status, ClientLimitStatusExceeded)
}

// A remote device's retry crosses the device rpc to the device process, and
// the prompt crosses with the status. With no device process a retry ends
// nothing.
func TestDeviceRemoteRetryClientLimit(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// the api and pump names resolve in the process; the platform is local
	strategySettings := testOfflineClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	strategySettings.EnableNormal = true
	strategySettings.EnableResilient = false
	networkSpace := NewNetworkSpaceWithUrls(ctx, "https://api.client-limit.example", platform.url, strategySettings)
	defer networkSpace.Close()
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		func(settings *DeviceLocalSettings) {
			settings.AllowProvider = true
			settings.ProvideExtenderEnabled = false
			settings.DnsPumpHost = "pump.client-limit.example"
		},
	)
	listener := newTestingClientLimitListener()
	sub := deviceRemote.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	// a free network the server says UR Pro lifts
	deviceLocal.clientLimitPlanValue.Set(clientLimitPlan{upgrade: clientLimitUpgradeRaises})
	platform.nextConnectionDeclaring(t, "")
	waitProviderSettled(t, deviceLocal)
	platform.closeForClientLimit("")
	// the sync pushes the current status when the listener attaches, so skip
	// any none until the hold arrives
	var status *ClientLimitStatus
	for status == nil || status.Status == ClientLimitStatusNone {
		status = listener.next(t, "the client limit close reached no remote listener")
	}
	connect.AssertEqual(t, status.Prompt, ClientLimitPromptUpgrade)
	connect.AssertEqual(t, deviceRemote.GetClientLimitStatus(), deviceLocal.GetClientLimitStatus())

	platform.admit()
	platform.drain()
	if !deviceRemote.RetryClientLimit() {
		t.Fatal("the remote's retry did not end the hold")
	}
	for status.Status != ClientLimitStatusNone {
		status = listener.next(t, "the retry reached no remote listener")
	}
	connect.AssertEqual(t, deviceLocal.GetClientLimitStatus(), noneClientLimitStatus())
	platform.nextConnectionDeclaring(t, "")
	if deviceRemote.RetryClientLimit() {
		t.Fatal("a remote retry with no hold in force ended one")
	}

	// refused again inside the floor: the ordinary retry ends nothing, and the
	// retry after a change (a removal, a purchase) crosses the rpc and does
	waitProviderSettled(t, deviceLocal)
	platform.closeForClientLimit("")
	for status.Status != ClientLimitStatusExceeded {
		status = listener.next(t, "the second close reached no remote listener")
	}
	platform.admit()
	platform.drain()
	if deviceRemote.RetryClientLimit() {
		t.Fatal("a remote retry inside the floor ended the hold")
	}
	if !deviceRemote.RetryClientLimitAfterChange() {
		t.Fatal("the remote's retry after a change did not end the hold")
	}
	platform.nextConnectionDeclaring(t, "")

	deviceLocal.Close()
	testWaitRemoteDisconnected(t, deviceRemote)
	if deviceRemote.RetryClientLimit() {
		t.Fatal("a remote retry with no device process ended a hold")
	}
	if deviceRemote.RetryClientLimitAfterChange() {
		t.Fatal("a remote retry after a change with no device process ended a hold")
	}
}

// A connection can retire after its upgrade was queued while a replacement
// connects. A connected provider does not make that older socket current.
func TestDeviceRemoteClientLimitSkipsRetiredPlatformConnection(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	strategySettings := testOfflineClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	strategySettings.EnableNormal = true
	strategySettings.EnableResilient = false
	networkSpace := NewNetworkSpaceWithUrls(ctx, "https://api.client-limit.example", platform.url, strategySettings)
	defer networkSpace.Close()
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(
		t,
		networkSpace,
		func(settings *DeviceLocalSettings) {
			settings.AllowProvider = true
			settings.ProvideExtenderEnabled = false
			settings.DnsPumpHost = "pump.client-limit.example"
		},
	)
	listener := newTestingClientLimitListener()
	sub := deviceRemote.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	first := platform.nextSettledConnectionDeclaring(t, deviceLocal, "")
	// Keep the accepted socket queued, as when the test has not selected it yet.
	platform.connections <- first
	transport := func() *connect.FamilyPlatformTransportGroup {
		deviceLocal.stateLock.Lock()
		provider := deviceLocal.provider
		deviceLocal.stateLock.Unlock()
		provider.stateLock.Lock()
		defer provider.stateLock.Unlock()
		return provider.platformTransport.(*connect.FamilyPlatformTransportGroup)
	}().StandbyTransport()
	transport.Kick()
	select {
	case <-first.done:
	case <-time.After(testingScaled(60 * time.Second)):
		t.Fatal("the kicked platform connection did not retire")
	}

	current := platform.nextSettledConnectionDeclaring(t, deviceLocal, "")
	if current.conn == first.conn {
		t.Fatal("the platform selected a retired connection for the client limit close")
	}
	current.closeForClientLimit()
	var status *ClientLimitStatus
	for status == nil || status.Status != ClientLimitStatusExceeded {
		status = listener.next(t, "the current connection's close reached no remote listener")
	}
	connect.AssertEqual(t, deviceRemote.GetClientLimitStatus(), deviceLocal.GetClientLimitStatus())
}

// A platform too loaded to answer the device's h1+ upgrade before the device
// gives up waiting (its response timeout) answers it at last, once the device
// has connected over WebSocket instead, and queues that abandoned socket
// ahead of the WebSocket one with its reader not yet run, so it has seen no
// end of it. The client limit close reaches the connection the device kept,
// and the hold follows. Before, the fixture took the first queued socket with
// no end seen, the abandoned one, and the close reached no connection of the
// device: the nightly's TestDeviceRemoteRetryClientLimit under load
// (2026-12-08, "the second close reached no remote listener").
func TestClientLimitCloseReachesTheConnectionTheDeviceKept(t *testing.T) {
	platform := newTestingClientLimitPlatformAnsweringH1PlusLate(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	kept := platform.nextSettledConnectionDeclaring(t, device, "")
	if !platform.order.framedAnsweredLate.Load() {
		t.Fatal("the platform answered no h1+ upgrade after the device's WebSocket fallback")
	}
	if _, ok := kept.conn.(*websocket.Conn); !ok {
		t.Fatal("the fixture selected the h1+ socket the device gave up on")
	}
	kept.closeForClientLimit()
	if status := listener.next(t, "the client limit close reached no listener"); status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}
}

// The notice of a hold, the same on every platform: it shows only while a
// connection is requested, alerts once per request, shows again quietly when
// the platform refuses the device again at its retry time, replaces itself in
// place when the prompt changes, and goes when the hold ends, when the request
// ends, and at a sign out.
func TestClientLimitNoticeTrackerAlertsOncePerConnectionRequest(t *testing.T) {
	upgrade := &ClientLimitStatus{Status: ClientLimitStatusExceeded, RetryTime: 1, Prompt: ClientLimitPromptUpgrade}
	removeClient := &ClientLimitStatus{Status: ClientLimitStatusExceeded, RetryTime: 1, Prompt: ClientLimitPromptRemoveClient}
	none := noneClientLimitStatus()

	tracker := NewClientLimitNoticeTracker()
	steps := []struct {
		status           *ClientLimitStatus
		connectRequested bool
		action           string
	}{
		// held with no connection requested: no notice
		{status: upgrade, connectRequested: false, action: ClientLimitNoticeNone},
		// the user connects: the notice alerts once
		{status: upgrade, connectRequested: true, action: ClientLimitNoticePost},
		{status: upgrade, connectRequested: true, action: ClientLimitNoticeNone},
		// the refreshed plan is Pro: replaced in place
		{status: removeClient, connectRequested: true, action: ClientLimitNoticeUpdate},
		// the hold ends and the device dials again
		{status: none, connectRequested: true, action: ClientLimitNoticeRemove},
		{status: none, connectRequested: true, action: ClientLimitNoticeNone},
		// refused again in the same request: shown without alerting
		{status: removeClient, connectRequested: true, action: ClientLimitNoticeUpdate},
		// the user disconnects
		{status: removeClient, connectRequested: false, action: ClientLimitNoticeRemove},
		// a new request alerts again
		{status: upgrade, connectRequested: true, action: ClientLimitNoticePost},
		// a status the app could not read is no hold
		{status: nil, connectRequested: true, action: ClientLimitNoticeRemove},
		// an older device process sends no prompt: still a hold to tell
		{status: &ClientLimitStatus{Status: ClientLimitStatusExceeded, RetryTime: 1}, connectRequested: true, action: ClientLimitNoticeUpdate},
	}
	for i, step := range steps {
		if action := tracker.Update(step.status, step.connectRequested); action != step.action {
			t.Fatalf("step %d (%+v, requested %t): action = %q, want %q", i, step.status, step.connectRequested, action, step.action)
		}
	}

	// a sign out withdraws the notice, and the next account's request alerts
	connect.AssertEqual(t, tracker.Reset(), ClientLimitNoticeRemove)
	connect.AssertEqual(t, tracker.Reset(), ClientLimitNoticeNone)
	connect.AssertEqual(t, tracker.Update(upgrade, true), ClientLimitNoticePost)
}

// The retry floor doubles with each retry in a row, up to the platform's
// shortest hold, and starts over after a quiet spell. Before, it stayed at
// ClientLimitRetryMinInterval: an app that looped on the retry redialed the
// limit every 30 s for as long as the hold came back.
func TestClientLimitRetryAdmitBacksOffRetriesInARow(t *testing.T) {
	const minInterval = 30 * time.Second
	const maxInterval = 15 * time.Minute
	start := time.Unix(1_800_000_000, 0)

	last := time.Time{}
	count := 0
	retry := func(at time.Duration) bool {
		admit, nextCount := clientLimitRetryAdmit(last, count, start.Add(at), minInterval, maxInterval)
		if admit {
			last = start.Add(at)
			count = nextCount
		}
		return admit
	}

	connect.AssertEqual(t, retry(0), true)
	connect.AssertEqual(t, retry(10*time.Second), false)
	connect.AssertEqual(t, retry(30*time.Second), true)
	// the second refused redial: the floor is a minute now
	connect.AssertEqual(t, retry(89*time.Second), false)
	connect.AssertEqual(t, retry(90*time.Second), true)
	connect.AssertEqual(t, retry(90*time.Second+119*time.Second), false)
	connect.AssertEqual(t, retry(90*time.Second+120*time.Second), true)

	// the floor stops at the shortest hold
	connect.AssertEqual(t, clientLimitRetryFloor(1, minInterval, maxInterval), 30*time.Second)
	connect.AssertEqual(t, clientLimitRetryFloor(2, minInterval, maxInterval), time.Minute)
	connect.AssertEqual(t, clientLimitRetryFloor(5, minInterval, maxInterval), 8*time.Minute)
	connect.AssertEqual(t, clientLimitRetryFloor(6, minInterval, maxInterval), maxInterval)
	connect.AssertEqual(t, clientLimitRetryFloor(40, minInterval, maxInterval), maxInterval)
	// a max under the min does not back off
	connect.AssertEqual(t, clientLimitRetryFloor(4, time.Hour, maxInterval), time.Hour)

	// a loop that retries as soon as each floor passes keeps to the hold's rate
	at := 90*time.Second + 120*time.Second
	for range 10 {
		at += clientLimitRetryFloor(count, minInterval, maxInterval)
		connect.AssertEqual(t, retry(at), true)
	}
	connect.AssertEqual(t, retry(at+maxInterval-time.Second), false)
	connect.AssertEqual(t, retry(at+maxInterval), true)

	// quiet for more than twice the shortest hold: a new row at the least floor
	at += maxInterval
	connect.AssertEqual(t, retry(at+2*maxInterval+time.Second), true)
	connect.AssertEqual(t, count, 1)
	connect.AssertEqual(t, retry(at+2*maxInterval+time.Second+minInterval), true)

	// no floor at all
	admit, _ := clientLimitRetryAdmit(start, 9, start, 0, maxInterval)
	connect.AssertEqual(t, admit, true)
}

// With no device process a remote answers its last readout, but never a hold
// whose retry time has passed: the device has ended that hold by itself since.
// Before, the cached hold stayed exceeded after its retry time, and a caller
// such as the apple health audit could keep off a tunnel that was no longer
// held.
func TestDeviceRemoteCachedClientLimitStatusDropsAnExpiredHold(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	held := &ClientLimitStatus{
		Status:    ClientLimitStatusExceeded,
		RetryTime: now.Add(time.Minute).UnixMilli(),
		Prompt:    ClientLimitPromptUpgrade,
	}
	connect.AssertEqual(t, cachedClientLimitStatus(nil, now), noneClientLimitStatus())
	connect.AssertEqual(t, cachedClientLimitStatus(held, now), held)
	connect.AssertEqual(t, cachedClientLimitStatus(held, now.Add(time.Minute)), noneClientLimitStatus())
	connect.AssertEqual(t, cachedClientLimitStatus(held, now.Add(time.Hour)), noneClientLimitStatus())
	connect.AssertEqual(t, cachedClientLimitStatus(noneClientLimitStatus(), now), noneClientLimitStatus())

	// the remote itself, with no service
	expired := &DeviceRemote{lastClientLimitStatus: &ClientLimitStatus{
		Status:    ClientLimitStatusExceeded,
		RetryTime: time.Now().Add(-time.Second).UnixMilli(),
		Prompt:    ClientLimitPromptRemoveClient,
	}}
	connect.AssertEqual(t, expired.GetClientLimitStatus(), noneClientLimitStatus())
	current := &DeviceRemote{lastClientLimitStatus: &ClientLimitStatus{
		Status:    ClientLimitStatusExceeded,
		RetryTime: time.Now().Add(time.Hour).UnixMilli(),
		Prompt:    ClientLimitPromptRemoveClient,
	}}
	connect.AssertEqual(t, current.GetClientLimitStatus().Status, ClientLimitStatusExceeded)
}

// A removal from the device list, or the plan turning Pro after a purchase,
// ends the hold at once however many retries the platform refused before:
// the change retry starts the floor over. Before, both went through the
// ordinary retry, whose floor after five refused retries in a row (8 minutes,
// then 15) outlasted the device list's retries and the app's one retry on the
// purchase, so the device waited out its hold with a slot free or a plan
// paid. The change retries are still bounded on their own.
func TestDeviceLocalRetryClientLimitAfterChangeStartsTheFloorOver(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	listener := newTestingClientLimitListener()
	sub := device.AddClientLimitStatusChangeListener(listener)
	defer sub.Close()

	if device.RetryClientLimitAfterChange() {
		t.Fatal("a change retry with no hold in force ended one")
	}

	platform.nextConnectionDeclaring(t, "")
	waitProviderSettled(t, device)
	platform.closeForClientLimit("")
	if status := listener.next(t, "the client limit close reached no listener"); status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}

	// five retries in a row were refused just now: the floor is 15 minutes
	provider := func() *deviceLocalProvider {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.provider
	}()
	func() {
		provider.stateLock.Lock()
		defer provider.stateLock.Unlock()
		provider.clientLimitRetryTime = time.Now().Add(-10 * time.Second)
		provider.clientLimitRetryCount = 6
	}()
	if device.RetryClientLimit() {
		t.Fatal("the ordinary retry passed a 15 minute floor")
	}

	// the removal or the purchase: the hold ends at once, and the device
	// dials now
	platform.admit()
	platform.drain()
	if !device.RetryClientLimitAfterChange() {
		t.Fatal("the change retry did not end the hold")
	}
	if status := listener.next(t, "the change retry reached no listener"); status.Status != ClientLimitStatusNone {
		t.Fatalf("listener status after the change retry = %+v, want none", status)
	}
	platform.nextConnectionDeclaring(t, "")
	waitProviderSettled(t, device)
	// the change began a new row: the next ordinary floor is the least one
	func() {
		provider.stateLock.Lock()
		defer provider.stateLock.Unlock()
		connect.AssertEqual(t, provider.clientLimitRetryCount, 1)
	}()

	// refused again at once: a second change retry inside the interval, and
	// an ordinary retry inside the least floor, end nothing
	platform.closeForClientLimit("")
	if status := listener.next(t, "the second close reached no listener"); status.Status != ClientLimitStatusExceeded {
		t.Fatalf("listener status = %+v, want %s", status, ClientLimitStatusExceeded)
	}
	if device.RetryClientLimitAfterChange() {
		t.Fatal("a second change retry inside the interval ended the hold")
	}
	if device.RetryClientLimit() {
		t.Fatal("an ordinary retry inside the least floor ended the hold")
	}
	connect.AssertEqual(t, device.GetClientLimitStatus().Status, ClientLimitStatusExceeded)

	// the change interval on its own terms
	start := time.Unix(1_800_000_000, 0)
	connect.AssertEqual(t, clientLimitChangeRetryAdmit(time.Time{}, start, 30*time.Second), true)
	connect.AssertEqual(t, clientLimitChangeRetryAdmit(start, start.Add(29*time.Second), 30*time.Second), false)
	connect.AssertEqual(t, clientLimitChangeRetryAdmit(start, start.Add(30*time.Second), 30*time.Second), true)
	connect.AssertEqual(t, clientLimitChangeRetryAdmit(start, start, 0), true)
}

// A host that calls both retries in a loop gets the change retries' bound plus
// the ordinary retries' own backoff: a change starts the ordinary row over at
// most once per twice the longest floor. Before, every change retry started
// it over, so ten minutes of rounds every 30 s, each calling both, ended 42
// holds where the change retry alone ends 21 and the ordinary retry alone 5
// (delta review 2, R-K2). Each round here calls both at a synthetic time, and
// a real refused redial re-arms the hold after each retry that ended one.
func TestClientLimitRetriesInALoopKeepTheBackoff(t *testing.T) {
	platform := newTestingClientLimitPlatform(t)
	_, device := newTestingClientLimitDevice(t, platform, nil)
	provider := func() *deviceLocalProvider {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.provider
	}()
	row := func() (time.Time, int) {
		provider.stateLock.Lock()
		defer provider.stateLock.Unlock()
		return provider.clientLimitRetryTime, provider.clientLimitRetryCount
	}
	// A redial can replace the socket that answered the probe. Refuse
	// every matching connection until the provider records the hold.
	rearm := func() {
		t.Helper()
		platform.nextConnectionDeclaring(t, "")
		waitProviderSettled(t, device)
		platform.closeForClientLimit("")
		deadline := time.After(testingWaitGuard(t, 30*time.Second))
		for {
			status, changed := provider.clientLimitStatus()
			if status.Exceeded {
				platform.admit()
				return
			}
			select {
			case <-changed:
			case <-deadline:
				t.Fatal("the refused redial did not hold the device")
			}
		}
	}
	rearm()

	const minInterval = 30 * time.Second
	const maxInterval = connect.ClientLimitBackoffTimeout
	start := time.Now()
	ordinary, change := 0, 0
	for round := 0; round <= 20; round += 1 {
		now := start.Add(time.Duration(round) * minInterval)
		platform.drain()
		if provider.retryClientLimit(now, minInterval, maxInterval) {
			ordinary += 1
			rearm()
		}
		platform.drain()
		if provider.retryClientLimitAfterChange(now, minInterval, maxInterval) {
			change += 1
			rearm()
		}
	}
	// every change retry, and the ordinary retries at their own backoff (0,
	// 30, 90, 210 and 450 s): the first change started the row over, the rest
	// left it
	connect.AssertEqual(t, change, 21)
	connect.AssertEqual(t, ordinary, 5)
	last, count := row()
	connect.AssertEqual(t, last, start.Add(450*time.Second))
	connect.AssertEqual(t, count, 5)

	// past twice the longest floor since the first, a change starts the row
	// over again
	now := start.Add(2*maxInterval + minInterval)
	platform.drain()
	if !provider.retryClientLimitAfterChange(now, minInterval, maxInterval) {
		t.Fatal("a change retry past the reset window did not end the hold")
	}
	rearm()
	last, count = row()
	connect.AssertEqual(t, last, now)
	connect.AssertEqual(t, count, 1)
}

func TestClientLimitChangeResetAdmit(t *testing.T) {
	start := time.Now()
	const minInterval = 30 * time.Second
	const maxInterval = 15 * time.Minute
	connect.AssertEqual(t, clientLimitChangeResetAdmit(time.Time{}, start, minInterval, maxInterval), true)
	connect.AssertEqual(t, clientLimitChangeResetAdmit(start, start.Add(minInterval), minInterval, maxInterval), false)
	connect.AssertEqual(t, clientLimitChangeResetAdmit(start, start.Add(2*maxInterval), minInterval, maxInterval), false)
	connect.AssertEqual(t, clientLimitChangeResetAdmit(start, start.Add(2*maxInterval+time.Second), minInterval, maxInterval), true)
	// the larger interval sets the window
	connect.AssertEqual(t, clientLimitChangeResetAdmit(start, start.Add(2*time.Minute), 2*time.Minute, time.Minute), false)
	connect.AssertEqual(t, clientLimitChangeResetAdmit(start, start.Add(4*time.Minute+time.Second), 2*time.Minute, time.Minute), true)
}
