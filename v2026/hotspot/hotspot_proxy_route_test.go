package hotspot

// The route wait (waitForRoute): a phone's window can lose every provider at
// once, as when a fleet-wide hold takes the exits of one large provider
// network, and a shared device reconnects at once. These tests hold the
// session's recovery to the window's refill: the reconnect's dial waits for
// the first provider and dials as it joins, where a dial opened into the empty
// window waited for the stack's SYN retransmits and could miss the refill
// within its budget.

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// What a dial into the test window did first.
const (
	// the proxy waited on the window for a provider
	testWindowWaitRoute = "route"
	// a dial was opened into the empty window
	testWindowWaitParked = "parked"
)

// A device tunnel whose window loses every provider and refills: the proxy's
// route (hotspotProxyRoute) and its dial. While the window holds no provider a
// dial is parked as the device's is: the empty window refused its first SYN
// and its DoH lookup and does not offer them again when a provider joins, so
// the dial waits for the stack's next retransmit, which this tunnel never
// sends, and ends with its context. With a provider, a dial reaches the origin
// at once. Losing the providers resets every connection they carried, as the
// window's teardown does.
type testWindowTunnel struct {
	target string

	stateLock      sync.Mutex
	connected      bool
	providerCount  int
	nextListenerId int
	listeners      map[int]sdk.WindowStatusChangeListener
	upstreams      []net.Conn

	// told, without blocking, how each dial into an empty window waited
	waits       chan string
	dialCount   atomic.Int64
	parkedCount atomic.Int64
}

func newTestWindowTunnel(target string) *testWindowTunnel {
	return &testWindowTunnel{
		target:        target,
		connected:     true,
		providerCount: 1,
		listeners:     map[int]sdk.WindowStatusChangeListener{},
		waits:         make(chan string, 16),
	}
}

func (self *testWindowTunnel) GetConnectEnabled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connected
}

func (self *testWindowTunnel) GetWindowStatus() *sdk.WindowStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &sdk.WindowStatus{
		TargetSize:         4,
		MinSatisfied:       4 <= self.providerCount,
		ProviderStateAdded: self.providerCount,
	}
}

func (self *testWindowTunnel) AddWindowStatusChangeListener(listener sdk.WindowStatusChangeListener) sdk.Sub {
	listenerId := func() int {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.nextListenerId += 1
		self.listeners[self.nextListenerId] = listener
		return self.nextListenerId
	}()
	self.told(testWindowWaitRoute)
	return &testWindowTunnelSub{
		close: func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			delete(self.listeners, listenerId)
		},
	}
}

func (self *testWindowTunnel) listenerCount() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.listeners)
}

func (self *testWindowTunnel) told(wait string) {
	select {
	case self.waits <- wait:
	default:
	}
}

// Sets the providers the window holds and tells the listeners, outside the
// lock as the device does. Losing them all resets the connections they
// carried.
func (self *testWindowTunnel) setProviderCount(providerCount int) {
	listeners, upstreams := func() ([]sdk.WindowStatusChangeListener, []net.Conn) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.providerCount = providerCount
		listeners := []sdk.WindowStatusChangeListener{}
		for _, listener := range self.listeners {
			listeners = append(listeners, listener)
		}
		var upstreams []net.Conn
		if providerCount == 0 {
			upstreams = self.upstreams
			self.upstreams = nil
		}
		return listeners, upstreams
	}()
	for _, upstream := range upstreams {
		upstream.Close()
	}
	windowStatus := self.GetWindowStatus()
	for _, listener := range listeners {
		listener.WindowStatusChanged(windowStatus)
	}
}

func (self *testWindowTunnel) setConnected(connected bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.connected = connected
}

func (self *testWindowTunnel) dial(ctx context.Context, network string, address string) (net.Conn, error) {
	self.dialCount.Add(1)
	connected, providerCount := func() (bool, int) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.connected, self.providerCount
	}()
	if !connected {
		return nil, sdk.ErrTunnelNotConnected
	}
	if providerCount == 0 {
		self.parkedCount.Add(1)
		self.told(testWindowWaitParked)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, network, self.target)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.upstreams = append(self.upstreams, conn)
	return conn, nil
}

type testWindowTunnelSub struct {
	close func()
}

func (self *testWindowTunnelSub) Close() {
	self.close()
}

// A listening proxy whose dials go through the window tunnel, which is also
// its route.
func newTestRoutedHotspotProxy(
	t *testing.T,
	tunnel *testWindowTunnel,
	adjust func(settings *hotspotProxySettings),
) (hotspotProxy *HotspotProxy, httpAddress string, socksAddress string, authorization string, status *sdk.HotspotProxyStatus) {
	t.Helper()
	recorder := &testListenRecorder{source: testHotspotSource}
	settings := defaultHotspotProxySettings()
	settings.listen = recorder.listen
	settings.httpProxySettings.StatsLogInterval = 0
	settings.socksProxySettings.StatsLogInterval = 0
	if adjust != nil {
		adjust(settings)
	}
	ctx, cancel := context.WithCancel(context.Background())
	hotspotProxy = newHotspotProxy(ctx, settings, tunnel.dial, tunnel, &memoryHotspotProxyStore{}, connect.NewNoopLogger())
	t.Cleanup(func() {
		hotspotProxy.Close()
		cancel()
	})
	hotspotProxy.SetInterfaces(testHotspotInterfaces())
	hotspotProxy.SetEnabled(true)
	status = hotspotProxy.GetStatus()
	httpAddress = recorder.actualAddress(t, "192.168.43.1:8080")
	socksAddress = recorder.actualAddress(t, "192.168.43.1:1080")
	authorization = basicProxyAuthorization(status.Username, status.Password)
	return
}

// Writes one CONNECT; its answer is read later with readHttpProxyConnect.
func writeHttpProxyConnect(t *testing.T, proxyAddress string, target string, authorization string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyAddress, testIoTimeout)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
	})
	conn.SetDeadline(time.Now().Add(testIoTimeout))
	request := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\nProxy-Authorization: " + authorization + "\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("write connect: %v", err)
	}
	return conn
}

func readHttpProxyConnect(t *testing.T, conn net.Conn) (int, *bufio.Reader) {
	t.Helper()
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("read connect response: %v", err)
	}
	return response.StatusCode, reader
}

// Greets, signs in and writes one CONNECT to an ipv4 address; its reply is
// read later with readSocksConnectReply.
func writeSocksConnect(t *testing.T, proxyAddress string, target string, status *sdk.HotspotProxyStatus) net.Conn {
	t.Helper()
	conn := dialSocks(t, proxyAddress)
	if method := socksSelectMethod(t, conn, 0x02); method != 0x02 {
		t.Fatalf("socks method %#x, want user/password", method)
	}
	if authStatus := socksAuthenticate(t, conn, status.Username, status.Password); authStatus != 0x00 {
		t.Fatalf("socks auth %#x", authStatus)
	}
	addrPort := netip.MustParseAddrPort(target)
	request := []byte{0x05, 0x01, 0x00, 0x01}
	ip := addrPort.Addr().As4()
	request = append(request, ip[:]...)
	request = binary.BigEndian.AppendUint16(request, addrPort.Port())
	if _, err := conn.Write(request); err != nil {
		t.Fatalf("write socks connect: %v", err)
	}
	return conn
}

func readSocksConnectReply(t *testing.T, conn net.Conn) byte {
	t.Helper()
	reply := make([]byte, 4)
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("read socks reply: %v", err)
	}
	var rest int
	switch reply[3] {
	case 0x01:
		rest = 4 + 2
	case 0x04:
		rest = 16 + 2
	default:
		t.Fatalf("socks reply address type %#x", reply[3])
	}
	if _, err := io.ReadFull(conn, make([]byte, rest)); err != nil {
		t.Fatalf("read socks reply address: %v", err)
	}
	return reply[1]
}

// The session's connection was closed: the reset of its provider reached the
// shared device.
func expectSessionReset(t *testing.T, conn net.Conn, reader io.Reader) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(testIoTimeout))
	n, err := reader.Read(make([]byte, 1))
	if n != 0 || err == nil {
		t.Fatalf("read %d bytes, err %v; want the session closed when its provider left", n, err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatal("the session stayed open after its provider left")
	}
}

// How the reconnect's dial first waited, once it dialed.
func expectWindowWait(t *testing.T, tunnel *testWindowTunnel) string {
	t.Helper()
	select {
	case wait := <-tunnel.waits:
		return wait
	case <-time.After(testIoTimeout):
		t.Fatal("the reconnect never reached the tunnel")
		return ""
	}
}

// An http session whose window loses every provider: its CONNECT is reset,
// and the shared device's CONNECT, sent at once into the empty window, gets a
// tunnel as soon as a provider joins, with one dial and no stack connection
// parked in the empty window.
func TestHotspotProxyConnectRecoversWhenTheWindowRefillsAfterLosingEveryProvider(t *testing.T) {
	origin := newTestOrigin(t)
	tunnel := newTestWindowTunnel(origin.address)
	_, httpAddress, _, authorization, _ := newTestRoutedHotspotProxy(t, tunnel, func(settings *hotspotProxySettings) {
		// a parked dial fails here rather than at the 30 s default; the
		// recovery never comes near it
		settings.httpProxySettings.ProxyConnectBudget = 2 * time.Second
		settings.connectBudget = 2 * time.Second
	})

	response, conn, reader := httpProxyConnect(t, httpAddress, origin.address, authorization)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT = %d, want 200", response.StatusCode)
	}
	defer conn.Close()
	pingPong(t, conn, reader)

	tunnel.setProviderCount(0)
	expectSessionReset(t, conn, reader)

	reconnect := writeHttpProxyConnect(t, httpAddress, origin.address, authorization)
	wait := expectWindowWait(t, tunnel)
	tunnel.setProviderCount(1)
	statusCode, reconnectReader := readHttpProxyConnect(t, reconnect)
	if statusCode != http.StatusOK {
		t.Fatalf("the reconnect after the window refilled answered %d (first wait: %s), want 200", statusCode, wait)
	}
	pingPong(t, reconnect, reconnectReader)

	if wait != testWindowWaitRoute {
		t.Fatalf("the reconnect's dial first %s, want it to wait on the window (%s)", wait, testWindowWaitRoute)
	}
	if parkedCount := tunnel.parkedCount.Load(); parkedCount != 0 {
		t.Fatalf("%d dials were opened into the empty window, want none", parkedCount)
	}
	if dialCount := tunnel.dialCount.Load(); dialCount != 2 {
		t.Fatalf("the tunnel was dialed %d times, want once for the session and once for the reconnect", dialCount)
	}
	if listenerCount := tunnel.listenerCount(); listenerCount != 0 {
		t.Fatalf("%d window listeners left after the wait", listenerCount)
	}
}

// The same for a SOCKS session, whose CONNECT had no retry and no budget: its
// reconnect gets success as soon as a provider joins.
func TestHotspotProxySocksRecoversWhenTheWindowRefillsAfterLosingEveryProvider(t *testing.T) {
	origin := newTestOrigin(t)
	tunnel := newTestWindowTunnel(origin.address)
	_, _, socksAddress, _, status := newTestRoutedHotspotProxy(t, tunnel, func(settings *hotspotProxySettings) {
		settings.connectBudget = 2 * time.Second
	})

	conn := writeSocksConnect(t, socksAddress, origin.address, status)
	if reply := readSocksConnectReply(t, conn); reply != 0x00 {
		t.Fatalf("socks connect reply %#x, want success", reply)
	}
	pingPong(t, conn, conn)

	tunnel.setProviderCount(0)
	expectSessionReset(t, conn, conn)

	reconnect := writeSocksConnect(t, socksAddress, origin.address, status)
	wait := expectWindowWait(t, tunnel)
	tunnel.setProviderCount(1)
	if reply := readSocksConnectReply(t, reconnect); reply != 0x00 {
		t.Fatalf("the reconnect after the window refilled got reply %#x (first wait: %s), want success", reply, wait)
	}
	pingPong(t, reconnect, reconnect)

	if wait != testWindowWaitRoute {
		t.Fatalf("the reconnect's dial first %s, want it to wait on the window (%s)", wait, testWindowWaitRoute)
	}
	if parkedCount := tunnel.parkedCount.Load(); parkedCount != 0 {
		t.Fatalf("%d dials were opened into the empty window, want none", parkedCount)
	}
	if dialCount := tunnel.dialCount.Load(); dialCount != 2 {
		t.Fatalf("the tunnel was dialed %d times, want once for the session and once for the reconnect", dialCount)
	}
}

// A window that gets no provider within the budget: the CONNECT answers 504
// and the SOCKS CONNECT network unreachable, and neither opened a tunnel
// connection.
func TestHotspotProxyRouteWaitEndsWithItsBudget(t *testing.T) {
	origin := newTestOrigin(t)
	tunnel := newTestWindowTunnel(origin.address)
	tunnel.setProviderCount(0)
	_, httpAddress, socksAddress, authorization, status := newTestRoutedHotspotProxy(t, tunnel, func(settings *hotspotProxySettings) {
		settings.httpProxySettings.ProxyConnectBudget = time.Second
		settings.connectBudget = time.Second
	})

	response, _, _ := httpProxyConnect(t, httpAddress, origin.address, authorization)
	if response.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("CONNECT into a window that never refilled = %d, want 504", response.StatusCode)
	}
	conn := writeSocksConnect(t, socksAddress, origin.address, status)
	if reply := readSocksConnectReply(t, conn); reply != 0x03 {
		t.Fatalf("socks connect into a window that never refilled: reply %#x, want 0x03 (network unreachable)", reply)
	}
	if dialCount := tunnel.dialCount.Load(); dialCount != 0 {
		t.Fatalf("the tunnel was dialed %d times, want none while its window held no provider", dialCount)
	}
	if acceptedCount := origin.acceptedCount.Load(); acceptedCount != 0 {
		t.Fatalf("the origin accepted %d connections", acceptedCount)
	}
	if listenerCount := tunnel.listenerCount(); listenerCount != 0 {
		t.Fatalf("%d window listeners left after the waits", listenerCount)
	}
}

// A device with no remote route still refuses at once, without waiting on its
// empty window: 502 for a CONNECT and network unreachable for SOCKS.
func TestHotspotProxyRefusesAtOnceWhileNotConnected(t *testing.T) {
	origin := newTestOrigin(t)
	tunnel := newTestWindowTunnel(origin.address)
	tunnel.setConnected(false)
	tunnel.setProviderCount(0)
	_, httpAddress, socksAddress, authorization, status := newTestRoutedHotspotProxy(t, tunnel, nil)

	response, _, _ := httpProxyConnect(t, httpAddress, origin.address, authorization)
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("CONNECT while not connected = %d, want 502", response.StatusCode)
	}
	conn := writeSocksConnect(t, socksAddress, origin.address, status)
	if reply := readSocksConnectReply(t, conn); reply != 0x03 {
		t.Fatalf("socks connect while not connected: reply %#x, want 0x03 (network unreachable)", reply)
	}
	select {
	case wait := <-tunnel.waits:
		t.Fatalf("a dial waited (%s) while the device was not connected", wait)
	default:
	}
	if dialCount := tunnel.dialCount.Load(); dialCount != 2 {
		t.Fatalf("the tunnel was asked %d times, want once for each request", dialCount)
	}
}

// A provider discovery that answers nothing until its request ends: the
// device's window is built and expands, and never finds a provider, as a
// window that lost every provider waits for its refill.
type testHeldProviderDiscovery struct{}

func (*testHeldProviderDiscovery) FindProviders2(ctx context.Context, _ string, _ *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// The proxy on its device (newDeviceHotspotProxy), as the apps run it: the
// device's own window is the route a dial waits on, and its tunnel the dial.
// Before it connects, the device has no remote route and refuses at once: 502
// and network unreachable. Connected to a window that holds no provider, a
// SOCKS CONNECT waits for the window's first provider within its budget and
// answers network unreachable when none joined, and an http CONNECT answers
// 504. Before the route wait the SOCKS CONNECT was dialed into the empty
// window and had no answer until the tun's 30 s dial timeout; a proxy built
// without its device as the route dials the same way.
func TestHotspotProxyOnItsDeviceWaitsOutAnEmptyWindowWithinItsBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	networkSpace := sdk.NewNetworkSpaceWithUrls(
		ctx,
		"https://api.hotspot.example",
		"wss://platform.hotspot.example",
		strategySettings,
	)
	defer networkSpace.Close()
	deviceSettings := sdk.DefaultDeviceLocalSettings()
	deviceSettings.AllowProvider = false
	deviceSettings.DisableLogging = true
	deviceSettings.ProviderDiscovery = &testHeldProviderDiscovery{}
	device, err := sdk.NewDeviceLocal(networkSpace, testClientJwt(t), "test", "test", "test", sdk.NewId(), deviceSettings)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	// no resolver mux: a SOCKS CONNECT to an address resolves nothing
	upgradeMuxSettings := connect.DefaultUpgradeMuxSettings()
	upgradeMuxSettings.Dns = nil
	device.SetUpgradeMuxSettings(upgradeMuxSettings)

	recorder := &testListenRecorder{source: testHotspotSource}
	settings := defaultHotspotProxySettings()
	settings.listen = recorder.listen
	settings.httpProxySettings.StatsLogInterval = 0
	settings.socksProxySettings.StatsLogInterval = 0
	// the window never refills here, so each wait ends with its budget
	settings.httpProxySettings.ProxyConnectBudget = time.Second
	settings.connectBudget = time.Second
	hotspotProxy := newDeviceHotspotProxy(device, settings)
	defer hotspotProxy.Close()
	hotspotProxy.SetInterfaces(testHotspotInterfaces())
	hotspotProxy.SetEnabled(true)
	status := hotspotProxy.GetStatus()
	httpAddress := recorder.actualAddress(t, "192.168.43.1:8080")
	socksAddress := recorder.actualAddress(t, "192.168.43.1:1080")
	authorization := basicProxyAuthorization(status.Username, status.Password)
	// a documentation address that nothing here reaches
	target := "203.0.113.10:443"

	if device.GetConnectEnabled() {
		t.Fatal("the device has a remote route before it connected")
	}
	if response, _, _ := httpProxyConnect(t, httpAddress, target, authorization); response.StatusCode != http.StatusBadGateway {
		t.Fatalf("CONNECT on a device that is not connected = %d, want 502", response.StatusCode)
	}
	if reply := readSocksConnectReply(t, writeSocksConnect(t, socksAddress, target, status)); reply != 0x03 {
		t.Fatalf("socks connect on a device that is not connected: reply %#x, want 0x03 (network unreachable)", reply)
	}

	device.SetConnectLocation(&sdk.ConnectLocation{
		ConnectLocationId: &sdk.ConnectLocationId{BestAvailable: true},
	})
	if !device.GetConnectEnabled() {
		t.Fatal("the device has no remote route after it connected")
	}
	if windowStatus := device.GetWindowStatus(); windowStatus.MinSatisfied || windowStatus.ProviderStateAdded != 0 {
		t.Fatalf("the window holds a provider (%+v), want none", windowStatus)
	}
	if reply := readSocksConnectReply(t, writeSocksConnect(t, socksAddress, target, status)); reply != 0x03 {
		t.Fatalf("socks connect into a window with no provider: reply %#x, want 0x03 (network unreachable) at the end of its budget", reply)
	}
	if response, _, _ := httpProxyConnect(t, httpAddress, target, authorization); response.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("CONNECT into a window with no provider = %d, want 504", response.StatusCode)
	}
}
